package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"image/png"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/auth"
	"github.com/tecnologer/dns-home/internal/store"
	"github.com/tecnologer/dns-home/internal/update"
)

//go:embed templates static
var assets embed.FS

const (
	probeTimeout      = time.Second
	minPasswordLen    = 12
	maxPasswordLen    = 1024
	maxBodyBytes      = 64 << 10
	qrSize            = 220
	ipFailThreshold   = 5
	globalFailLimit   = 20
	globalLimiterKey  = "*"
	updateCheckEvery  = 24 * time.Hour
	genericLoginError = "Invalid password or authenticator code."
	totpIssuer        = "dns-home"
)

// errBadLogin is shown to the user as genericLoginError, whichever credential was wrong.
var errBadLogin = errors.New("invalid password or authenticator code")

type Web struct {
	store   *store.Store
	arp     *arp.NeighbourTable
	hash    *auth.Hasher
	sess    *auth.Sessions
	lim     *auth.Limiter
	tmpl    *template.Template
	version string
	iconDir string       // uploaded device icons
	latest  atomic.Value // newest release tag seen, string
	// tlsProxy is whether HTTPS services open without a port, through the TLS proxy.
	tlsProxy bool
}

// New returns the web UI. version is shown on the settings page; iconDir holds uploaded device
// icons; tlsProxy is whether the TLS proxy runs, so HTTPS links need no port.
func New(db *store.Store, neigh *arp.NeighbourTable, version, iconDir string, tlsProxy bool) *Web {
	return &Web{
		store:    db,
		version:  version,
		iconDir:  iconDir,
		tlsProxy: tlsProxy,
		arp:      neigh,
		hash:     &auth.Hasher{},
		sess:     auth.NewSessions(),
		lim:      auth.NewLimiter(),
		tmpl:     template.Must(template.ParseFS(assets, "templates/*.html")),
	}
}

func (web *Web) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(assets))

	mux.HandleFunc("GET /setup", web.setupGet)
	mux.HandleFunc("POST /setup", web.setupPost)
	mux.HandleFunc("GET /login", web.loginGet)
	mux.HandleFunc("POST /login", web.loginPost)
	mux.HandleFunc("POST /logout", web.logout)

	mux.HandleFunc("GET /{$}", web.auth(web.devicesGet))
	mux.HandleFunc("GET /icons/{file}", web.auth(web.serveIcon))
	mux.HandleFunc("POST /devices", web.auth(web.deviceAdd))
	mux.HandleFunc("POST /devices/{name}", web.auth(web.deviceEdit))
	mux.HandleFunc("POST /devices/{name}/delete", web.auth(web.deviceDelete))
	mux.HandleFunc("POST /devices/{name}/refresh", web.auth(web.deviceRefresh))
	mux.HandleFunc("GET /settings", web.auth(web.settingsGet))
	mux.HandleFunc("POST /settings", web.auth(web.settingsPost))
	mux.HandleFunc("POST /settings/password", web.auth(web.passwordPost))

	return secureHeaders(http.NewCrossOriginProtection().Handler(mux))
}

// secureHeaders sets defensive headers and caps request bodies.
// No HSTS: browsers ignore it on self-signed certificates and IP hosts.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		hdr := writer.Header()
		hdr.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		hdr.Set("X-Frame-Options", "DENY")
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("Referrer-Policy", "no-referrer")
		hdr.Set("Cache-Control", "no-store")

		limit := int64(maxBodyBytes)
		if strings.HasPrefix(req.URL.Path, "/devices") {
			limit = maxUploadBytes + maxBodyBytes // icon upload plus the other fields
		}

		req.Body = http.MaxBytesReader(writer, req.Body, limit)
		next.ServeHTTP(writer, req)
	})
}

// RedirectToHTTPS redirects every request to the same path on the HTTPS port of httpsAddr.
func RedirectToHTTPS(httpsAddr string) http.Handler {
	_, port, _ := net.SplitHostPort(httpsAddr)

	return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		host := req.Host
		if hostOnly, _, err := net.SplitHostPort(req.Host); err == nil {
			host = hostOnly
		}

		target := url.URL{Scheme: "https", Host: net.JoinHostPort(host, port), Path: req.URL.Path}
		http.Redirect(writer, req, target.String(), http.StatusMovedPermanently)
	})
}

func (web *Web) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, req *http.Request) {
		if !web.store.HasAdmin() {
			http.Redirect(writer, req, "/setup", http.StatusSeeOther)
			return
		}

		cookie, err := req.Cookie(auth.SessionCookie)
		if err != nil || !web.sess.Valid(cookie.Value, time.Now()) {
			http.Redirect(writer, req, "/login", http.StatusSeeOther)
			return
		}

		next(writer, req)
	}
}

func (web *Web) render(writer http.ResponseWriter, status int, name string, data map[string]any) {
	var buf bytes.Buffer
	if err := web.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("web: render failed", "template", name, "error", err)
		http.Error(writer, "internal error", http.StatusInternalServerError)

		return
	}

	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.WriteHeader(status)
	_, _ = buf.WriteTo(writer)
}

func (web *Web) startSession(writer http.ResponseWriter, req *http.Request) {
	if old, err := req.Cookie(auth.SessionCookie); err == nil {
		web.sess.Delete(old.Value) // rotate: never reuse a pre-login session id
	}

	http.SetCookie(writer, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    web.sess.Create(time.Now()),
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// --- first-run setup ---

func (web *Web) setupAllowed(writer http.ResponseWriter, req *http.Request) bool {
	if web.store.HasAdmin() {
		http.NotFound(writer, req)
		return false
	}

	if addr := clientIP(req); !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() {
		http.Error(writer, "setup is only available from the local network", http.StatusForbidden)
		return false
	}

	return true
}

func (web *Web) setupGet(writer http.ResponseWriter, req *http.Request) {
	if !web.setupAllowed(writer, req) {
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: "admin"})
	if err != nil {
		http.Error(writer, "internal error", http.StatusInternalServerError)
		return
	}

	web.renderSetup(writer, http.StatusOK, key.Secret(), "")
}

func (web *Web) renderSetup(writer http.ResponseWriter, status int, secret, errMsg string) {
	data := map[string]any{"Title": "Setup", "Secret": secret, "Error": errMsg}

	if qr := totpQR(secret); qr != "" {
		// Safe: a data URI built here from a PNG we just encoded, no user input.
		data["QR"] = template.URL(qr) //nolint:gosec // see above
	}

	web.render(writer, status, "setup.html", data)
}

// totpQR returns a PNG data URI of the otpauth QR code, or "" if it can't be built.
func totpQR(secret string) string {
	key, err := otp.NewKeyFromURL(fmt.Sprintf("otpauth://totp/dns-home:admin?secret=%s&issuer=dns-home", url.QueryEscape(secret)))
	if err != nil {
		return ""
	}

	img, err := key.Image(qrSize, qrSize)
	if err != nil {
		return ""
	}

	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return ""
	}

	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (web *Web) setupPost(writer http.ResponseWriter, req *http.Request) {
	if !web.setupAllowed(writer, req) {
		return
	}

	secret := req.PostFormValue("secret")
	password := req.PostFormValue("password")

	if err := checkNewPassword(password, req.PostFormValue("confirm")); err != nil {
		web.renderSetup(writer, http.StatusBadRequest, secret, err.Error())
		return
	}

	step, valid := auth.CheckTOTP(secret, req.PostFormValue("code"), time.Now(), 0)
	if !valid {
		web.renderSetup(writer, http.StatusBadRequest, secret, "The authenticator code is wrong. Check the time on your phone and try again.")
		return
	}

	hash := web.hash.Hash(password)

	err := web.store.Update(func(state *store.State) error {
		if state.Admin != nil {
			return errors.New("already configured")
		}

		state.Admin = &store.Admin{PasswordHash: hash, TOTPSecret: secret, LastTOTPStep: step}

		return nil
	})
	if err != nil {
		http.Error(writer, err.Error(), http.StatusConflict)
		return
	}

	slog.Info("web: admin account created", "client", clientIP(req))
	web.startSession(writer, req)
	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

func checkNewPassword(password, confirm string) error {
	switch {
	case len(password) < minPasswordLen:
		return fmt.Errorf("password must be at least %d characters", minPasswordLen)
	case len(password) > maxPasswordLen:
		return fmt.Errorf("password must be at most %d characters", maxPasswordLen)
	case password != confirm:
		return errors.New("passwords don't match")
	}

	return nil
}

// --- login ---

func (web *Web) loginGet(writer http.ResponseWriter, req *http.Request) {
	if !web.store.HasAdmin() {
		http.Redirect(writer, req, "/setup", http.StatusSeeOther)
		return
	}

	web.render(writer, http.StatusOK, "login.html", map[string]any{"Title": "Sign in"})
}

func (web *Web) loginPost(writer http.ResponseWriter, req *http.Request) {
	client := clientIP(req).String()

	if err := web.verifyCredentials(client, req.PostFormValue("password"), req.PostFormValue("code")); err != nil {
		web.render(writer, loginErrorStatus(err), "login.html", map[string]any{"Title": "Sign in", "Error": loginErrorMessage(err)})
		return
	}

	slog.Info("web: login", "client", client)
	web.startSession(writer, req)
	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

// verifyCredentials checks password + TOTP under the rate limiter and records the used TOTP step.
// It returns errBadLogin for wrong credentials, or a lockout error.
func (web *Web) verifyCredentials(client, password, code string) error {
	now := time.Now()

	if wait := max(web.lim.Wait(client, now), web.lim.Wait(globalLimiterKey, now)); wait > 0 {
		return fmt.Errorf("too many failed attempts, try again in %s", wait.Round(time.Second))
	}

	fail := func() error {
		web.lim.Fail(client, ipFailThreshold, now)
		web.lim.Fail(globalLimiterKey, globalFailLimit, now)
		slog.Warn("web: failed login", "client", client)

		return errBadLogin
	}

	// Verify outside the store lock: argon2 takes ~0.5s on a Pi and DNS reads must not wait.
	admin := web.store.Snapshot().Admin
	if admin == nil || len(password) > maxPasswordLen || !web.hash.Verify(password, admin.PasswordHash) {
		return fail()
	}

	err := web.store.Update(func(state *store.State) error {
		step, valid := auth.CheckTOTP(state.Admin.TOTPSecret, code, now, state.Admin.LastTOTPStep)
		if !valid {
			return errBadLogin
		}

		state.Admin.LastTOTPStep = step

		return nil
	})
	if errors.Is(err, errBadLogin) {
		return fail()
	}

	if err != nil {
		return fmt.Errorf("saving login: %w", err)
	}

	web.lim.Reset(client)
	web.lim.Reset(globalLimiterKey)

	return nil
}

func loginErrorStatus(err error) int {
	if errors.Is(err, errBadLogin) {
		return http.StatusUnauthorized
	}

	return http.StatusTooManyRequests
}

func loginErrorMessage(err error) string {
	if errors.Is(err, errBadLogin) {
		return genericLoginError
	}

	return err.Error()
}

func (web *Web) logout(writer http.ResponseWriter, req *http.Request) {
	if cookie, err := req.Cookie(auth.SessionCookie); err == nil {
		web.sess.Delete(cookie.Value)
	}

	http.SetCookie(writer, &http.Cookie{
		Name:     auth.SessionCookie,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	http.Redirect(writer, req, "/login", http.StatusSeeOther)
}

// --- devices ---

// deviceRow is one device on the page. Path is its saved name, for form actions and the
// read-only view; Name, Target, Rows and Icon are what its inputs show, which may
// be unsaved values after an error, in which case Failed is set and its editor starts open.
type deviceRow struct {
	Path, Name, Target, Icon, Resolved string
	Apps                               []appRow // saved services, for the header
	Rows                               []appRow // service rows the form shows
	// IconKind is SavedIcon's, for the header; IconLabel and PickKind name Icon, the picker's choice.
	SavedTarget, SavedIcon, IconKind, Initial string
	IconLabel, PickKind                       string
	Hue                                       int
	IsMAC, Failed                             bool
	TLSProxy                                  bool         // whether HTTPS services open without a port
	Icons                                     []iconOption // picker choices
}

// appRow is one service row of a device form. Protocol is as submitted, checked only by
// store.NewDevice. Host, Resolved and Up are only set for a saved
// service: Host is its name without the domain, Resolved is the device's address and the
// service's port, "" while the device is offline, and Up is whether that port accepts connections.
type appRow struct {
	Name, Port, Host, Resolved string
	Protocol                   store.Protocol
	Up                         bool
	tlsProxy                   bool // whether an HTTPS service opens without a port
}

// protocolOption is one choice of a service row's type select.
type protocolOption struct {
	Value, Label string
	Selected     bool
}

// Protocols returns the type select's choices, with app's protocol selected.
func (app appRow) Protocols() []protocolOption {
	opts := make([]protocolOption, 0, len(store.Protocols()))
	for _, proto := range store.Protocols() {
		opts = append(opts, protocolOption{Value: string(proto), Label: proto.Label(), Selected: proto == app.Protocol})
	}

	return opts
}

// URL is the link that opens a saved service in a browser, or "" when a browser can't.
func (app appRow) URL() string {
	if app.Protocol == store.ProtoHTTP {
		return "http://" + app.Host
	}

	if app.Protocol == store.ProtoHTTPS && app.tlsProxy {
		return "https://" + app.Host
	}

	if app.Protocol == store.ProtoHTTPS {
		return "https://" + net.JoinHostPort(app.Host, app.Port)
	}

	return ""
}

// deviceInput is a submitted device form, shown again after an error.
// OldName is the device being edited, or "" for the add form.
type deviceInput struct {
	OldName, Name, Target, Icon string
	Rows                        []appRow
}

func (web *Web) devicesGet(writer http.ResponseWriter, req *http.Request) {
	web.renderDevices(req.Context(), writer, http.StatusOK, "", deviceInput{})
}

func (web *Web) renderDevices(ctx context.Context, writer http.ResponseWriter, status int, errMsg string, submitted deviceInput) {
	state := web.store.Snapshot()

	rows := make([]deviceRow, 0, len(state.Devices))
	for _, dev := range state.Devices {
		row := newDeviceRow(dev)
		row.TLSProxy = web.tlsProxy

		if submitted.OldName == dev.Name {
			row.Name, row.Target, row.Icon = submitted.Name, submitted.Target, submitted.Icon
			row.Failed = true
			row.IconLabel, row.PickKind = iconLabel(row.Icon), iconKind(row.Icon)
		}

		addr, online := dev.Addr(web.arp.Lookup)
		if online {
			row.Resolved = addr.String()
		}

		for _, svc := range dev.Services {
			app := appRow{
				Name: svc.Name, Port: strconv.Itoa(int(svc.Port)), Protocol: svc.Protocol,
				Host: dev.ServiceHost(svc) + "." + state.Domain, tlsProxy: web.tlsProxy,
			}
			if online {
				app.Resolved = netip.AddrPortFrom(addr, svc.Port).String()
			}

			row.Apps = append(row.Apps, app)
		}

		if !row.Failed {
			row.Rows = row.Apps
		} else {
			row.Rows = submitted.Rows
		}

		rows = append(rows, row)
	}

	probeServices(ctx, rows)

	web.render(writer, status, "devices.html", map[string]any{
		"Title": "Devices", "Nav": true, "Error": errMsg, "Domain": state.Domain, "Devices": rows,
		"New": newDeviceInput(submitted, web.tlsProxy), "AddOpen": len(rows) == 0 || (errMsg != "" && submitted.OldName == ""),
	})
}

// newDeviceRow returns the saved view of dev.
func newDeviceRow(dev store.Device) deviceRow {
	row := deviceRow{
		Path: dev.Name, Name: dev.Name, Target: dev.Target(), SavedTarget: dev.Target(),
		Icon: dev.Icon, SavedIcon: dev.Icon, IconKind: iconKind(dev.Icon),
		Initial: initial(dev.Name), Hue: hue(dev.Name), IsMAC: dev.MAC != "", Icons: builtinIcons(),
		IconLabel: iconLabel(dev.Icon), PickKind: iconKind(dev.Icon),
	}

	return row
}

// probeServices sets Up on each saved service whose port accepts a TCP connection. A TCP
// connect works whatever the protocol (HTTP, SFTP, MQTT…), though it can't see UDP-only
// services. Probes run in parallel, so the page waits at most probeTimeout.
func probeServices(ctx context.Context, rows []deviceRow) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	var (
		wait   sync.WaitGroup
		dialer net.Dialer
	)

	for rowIdx := range rows {
		for appIdx := range rows[rowIdx].Apps {
			app := &rows[rowIdx].Apps[appIdx]
			if app.Resolved == "" {
				continue
			}

			wait.Go(func() {
				conn, err := dialer.DialContext(ctx, "tcp", app.Resolved)
				if err == nil {
					app.Up = true
					_ = conn.Close()
				}
			})
		}
	}

	wait.Wait()
}

// Text describes the saved device as plain text, for copying.
func (row deviceRow) Text(domain string) string {
	var text strings.Builder

	fmt.Fprintf(&text, "Name: %s (%s.%s)\n%s\n", row.Path, row.Path, domain, row.addrLine())

	if len(row.Apps) > 0 {
		text.WriteString("Services:\n")
	}

	for _, app := range row.Apps {
		where := app.URL()
		if where == "" {
			where = net.JoinHostPort(app.Host, app.Port)
		}

		fmt.Fprintf(&text, "   - %s >> %s:%s (%s)\n", app.Protocol.Label(), app.Name, app.Port, where)
	}

	return text.String()
}

// addrLine is Text's address line: a MAC device's current IP too while it's online.
func (row deviceRow) addrLine() string {
	switch {
	case !row.IsMAC:
		return "IP: " + row.SavedTarget
	case row.Resolved == "":
		return "MAC: " + row.SavedTarget + " (offline)"
	default:
		return "MAC/IP: " + row.SavedTarget + " / " + row.Resolved
	}
}

// FormRows is what the services editor shows: Rows plus a blank row, so one can be added without JS.
func (row deviceRow) FormRows() []appRow {
	return append(slices.Clone(row.Rows), appRow{})
}

// newDeviceInput returns what the add form shows: the submitted values if it was the add form that failed.
// tlsProxy picks the services help text.
func newDeviceInput(submitted deviceInput, tlsProxy bool) deviceRow {
	row := deviceRow{Icons: builtinIcons(), TLSProxy: tlsProxy}
	if submitted.OldName == "" {
		row.Name, row.Target, row.Rows, row.Icon = submitted.Name, submitted.Target, submitted.Rows, submitted.Icon
	}

	row.Initial, row.Hue = initial(row.Name), hue(row.Name)
	row.IconLabel, row.PickKind = iconLabel(row.Icon), iconKind(row.Icon)

	return row
}

func (web *Web) deviceAdd(writer http.ResponseWriter, req *http.Request) {
	web.saveDevice(writer, req, "")
}

func (web *Web) deviceEdit(writer http.ResponseWriter, req *http.Request) {
	web.saveDevice(writer, req, req.PathValue("name"))
}

// saveDevice adds a device (oldName == "") or replaces the device called oldName.
func (web *Web) saveDevice(writer http.ResponseWriter, req *http.Request, oldName string) {
	submitted := deviceInput{
		OldName: oldName,
		Name:    req.PostFormValue("name"),
		Target:  req.PostFormValue("target"),
		Icon:    req.PostFormValue("icon"),
		Rows:    submittedRows(req.PostForm),
	}

	defer web.pruneIcons()

	services, err := servicesText(req.PostFormValue("services"), submitted.Rows)

	var dev store.Device
	if err == nil {
		dev, err = store.NewDevice(submitted.Name, submitted.Target, services)
	}

	if err == nil {
		dev.Icon, err = web.submittedIcon(req)
	}

	if err == nil {
		err = web.store.Update(func(state *store.State) error { return putDevice(state, dev, oldName) })
	}

	if err != nil {
		web.renderDevices(req.Context(), writer, http.StatusBadRequest, err.Error(), submitted)

		return
	}

	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

// submittedRows returns the form's service rows (svc_name, svc_port and svc_kind), skipping
// blank ones. svc_kind is optional, for API clients that predate it.
func submittedRows(form url.Values) []appRow {
	names, ports, kinds := form["svc_name"], form["svc_port"], form["svc_kind"]

	var rows []appRow

	for idx := range min(len(names), len(ports)) {
		row := appRow{
			Name: strings.TrimSpace(names[idx]),
			Port: strings.TrimSpace(ports[idx]),
		}
		if idx < len(kinds) {
			row.Protocol = store.Protocol(kinds[idx])
		}

		if row.Name != "" || row.Port != "" {
			rows = append(rows, row)
		}
	}

	return rows
}

// servicesText adapts the service rows to store.NewDevice's "NAME PORT [PROTOCOL]" lines, after any
// lines sent in the services field, which API clients may still use.
func servicesText(legacy string, rows []appRow) (string, error) {
	lines := []string{legacy}

	for _, row := range rows {
		switch {
		case row.Name == "":
			return "", fmt.Errorf("the service on port %s needs a name", row.Port)
		case row.Port == "":
			return "", fmt.Errorf("service %q needs a port", row.Name)
		case strings.ContainsAny(row.Name+row.Port, " \t:\r\n"):
			return "", fmt.Errorf("service name %q must be letters, digits or hyphens", row.Name)
		case strings.ContainsAny(string(row.Protocol), " \t:\r\n"):
			return "", fmt.Errorf("service %q has an invalid protocol", row.Name)
		}

		line := row.Name + " " + row.Port
		if row.Protocol != store.ProtoHTTP {
			line += " " + string(row.Protocol)
		}

		lines = append(lines, line)
	}

	return strings.Join(lines, "\n"), nil
}

// putDevice adds dev (oldName == "") or replaces the device called oldName, keeping names unique and sorted.
func putDevice(state *store.State, dev store.Device, oldName string) error {
	_, existing := state.FindDevice(dev.Name)
	_, old := state.FindDevice(oldName)

	switch {
	case oldName != "" && old < 0:
		return fmt.Errorf("device %q no longer exists", oldName)
	case existing >= 0 && existing != old:
		return fmt.Errorf("a device called %q already exists", dev.Name)
	}

	if err := checkServiceNames(state, dev, old); err != nil {
		return err
	}

	switch {
	case old >= 0:
		state.Devices[old] = dev
	default:
		state.Devices = append(state.Devices, dev)
	}

	slices.SortFunc(state.Devices, func(left, right store.Device) int { return strings.Compare(left.Name, right.Name) })

	return nil
}

// checkServiceNames rejects dev if one of its services has another device's name, or if its
// own name is a service of another device. The device at index skip is the one dev replaces.
func checkServiceNames(state *store.State, dev store.Device, skip int) error {
	for idx, other := range state.Devices {
		if idx == skip {
			continue
		}

		for _, svc := range dev.Services {
			if dev.ServiceHost(svc) == other.Name {
				return fmt.Errorf("service %q has the same name as the device %q", svc.Name, other.Name)
			}
		}

		for _, svc := range other.Services {
			if other.ServiceHost(svc) == dev.Name {
				return fmt.Errorf("%q is already a service of %q", dev.Name, other.Name)
			}
		}
	}

	return nil
}

// deviceRefresh rescans the network for a MAC device, to find its current IP, then sends the
// browser back to the devices page, which probes the services again as it renders.
func (web *Web) deviceRefresh(writer http.ResponseWriter, req *http.Request) {
	dev, idx := web.store.Snapshot().FindDevice(req.PathValue("name"))
	if idx < 0 {
		http.NotFound(writer, req)
		return
	}

	if dev.MAC != "" {
		web.arp.Rescan(req.Context())
	}

	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

func (web *Web) deviceDelete(writer http.ResponseWriter, req *http.Request) {
	name := req.PathValue("name")

	defer web.pruneIcons()

	err := web.store.Update(func(state *store.State) error {
		state.Devices = slices.DeleteFunc(state.Devices, func(dev store.Device) bool { return dev.Name == name })
		return nil
	})
	if err != nil {
		web.renderDevices(req.Context(), writer, http.StatusInternalServerError, err.Error(), deviceInput{})
		return
	}

	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

// --- settings ---

func (web *Web) settingsGet(writer http.ResponseWriter, req *http.Request) {
	web.renderSettings(writer, http.StatusOK, "", req.URL.Query().Get("saved"))
}

func (web *Web) renderSettings(writer http.ResponseWriter, status int, errMsg, saved string) {
	state := web.store.Snapshot()

	latest, _ := web.latest.Load().(string)
	if !update.Newer(latest, web.version) {
		latest = ""
	}

	msg := ""

	switch saved {
	case "settings":
		msg = "Settings saved."
	case "password":
		msg = "Password changed. Other sessions were signed out."
	}

	web.render(writer, status, "settings.html", map[string]any{
		"Title": "Settings", "Nav": true, "Error": errMsg, "Msg": msg,
		"Domain": state.Domain, "Upstreams": strings.Join(state.Upstreams, ", "),
		"Version": web.version, "Latest": latest,
	})
}

func (web *Web) settingsPost(writer http.ResponseWriter, req *http.Request) {
	domain, err := store.NormalizeDomain(req.PostFormValue("domain"))

	var upstreams []string
	if err == nil {
		upstreams, err = store.NormalizeUpstreams(req.PostFormValue("upstreams"))
	}

	if err == nil {
		err = web.store.Update(func(state *store.State) error {
			state.Domain = domain
			state.Upstreams = upstreams

			return nil
		})
	}

	if err != nil {
		web.renderSettings(writer, http.StatusBadRequest, err.Error(), "")
		return
	}

	http.Redirect(writer, req, "/settings?saved=settings", http.StatusSeeOther)
}

func (web *Web) passwordPost(writer http.ResponseWriter, req *http.Request) {
	password := req.PostFormValue("password")

	if err := checkNewPassword(password, req.PostFormValue("confirm")); err != nil {
		web.renderSettings(writer, http.StatusBadRequest, err.Error(), "")
		return
	}

	if err := web.verifyCredentials(clientIP(req).String(), req.PostFormValue("current"), req.PostFormValue("code")); err != nil {
		web.renderSettings(writer, loginErrorStatus(err), loginErrorMessage(err), "")
		return
	}

	hash := web.hash.Hash(password)

	err := web.store.Update(func(state *store.State) error {
		state.Admin.PasswordHash = hash
		return nil
	})
	if err != nil {
		web.renderSettings(writer, http.StatusInternalServerError, err.Error(), "")
		return
	}

	slog.Info("web: password changed", "client", clientIP(req))
	web.sess.Clear()
	web.startSession(writer, req)
	http.Redirect(writer, req, "/settings?saved=password", http.StatusSeeOther)
}

// CheckUpdates refreshes the latest release tag once a day for the settings page.
func (web *Web) CheckUpdates(ctx context.Context) {
	for {
		if tag, err := update.LatestRelease(ctx, web.version); err == nil {
			web.latest.Store(tag)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(updateCheckEvery):
		}
	}
}

func clientIP(req *http.Request) netip.Addr {
	addrPort, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}

	return addrPort.Addr().Unmap()
}
