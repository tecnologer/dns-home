package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/auth"
	"github.com/tecnologer/dns-home/internal/cert"
	"github.com/tecnologer/dns-home/internal/discover"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/resolver"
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
	updateRetryEvery  = 10 * time.Minute // after a failed check, e.g. the network not up yet at boot
	genericLoginError = "Invalid password or authenticator code."
	totpIssuer        = "dns-home"
	titleSignIn       = "Sign in"
	triggerPerm       = 0o600
)

// errBadLogin is shown to the user as genericLoginError, whichever credential was wrong.
const errBadLogin = i18n.MessageError("invalid password or authenticator code")

type Web struct {
	languageMu sync.RWMutex
	store      *store.Store
	arp        *arp.NeighbourTable
	hash       *auth.Hasher
	sess       *auth.Sessions
	lim        *auth.Limiter
	tmpl       *template.Template
	version    string
	iconDir    string       // uploaded device icons
	latest     atomic.Value // newest release tag seen, string
	// latestRelease asks GitHub for the newest release tag, as this version.
	latestRelease func(ctx context.Context, version string) (string, error)
	// tlsProxy is whether HTTPS services open without a port, through the TLS proxy.
	tlsProxy bool
	dnsStats func() resolver.Stats // nil: no DNS health card
	// measure times lookups to DNS providers for Test speed; speed limits how often it runs.
	measure func(ctx context.Context, addrs []string) map[string][]time.Duration
	speed   speedTest
	// lanIP is this machine's address on the router's network (cert.LANIP).
	lanIP func(ctx context.Context) string
	// updateTrigger returns the file that starts `dns-home update` when created; "" means it can't.
	updateTrigger func() string
	// discover lists unregistered devices on the LAN; nil hides the Discovered section.
	discover *discover.Discoverer
}

// New returns the web UI. version is shown on the settings page; iconDir holds uploaded device
// icons; tlsProxy is whether the TLS proxy runs, so HTTPS links need no port; dnsStats feeds
// the DNS health card, which is hidden when it's nil; updateTrigger returns the path to create to start an update
// (see service.UpdateTrigger), and "" hides the Update button; disc feeds the Discovered
// section, which is hidden when it's nil.
func New(
	states *store.Store, neigh *arp.NeighbourTable, version, iconDir string, tlsProxy bool, dnsStats func() resolver.Stats,
	updateTrigger func() string, disc *discover.Discoverer,
) *Web {
	return &Web{
		discover:      disc,
		updateTrigger: updateTrigger,
		lanIP:         cert.LANIP,
		latestRelease: update.LatestRelease,
		dnsStats:      dnsStats,
		measure:       resolver.Measure,
		store:         states,
		version:       version,
		iconDir:       iconDir,
		tlsProxy:      tlsProxy,
		arp:           neigh,
		hash:          &auth.Hasher{},
		sess:          auth.NewSessions(),
		lim:           auth.NewLimiter(),
		tmpl: template.Must(template.New("pages").Funcs(template.FuncMap{
			"tr":        i18n.T,
			"translate": i18n.Translate,
		}).ParseFS(assets, "templates/*.html")),
	}
}

func (web *Web) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(assets))

	mux.HandleFunc("POST /setup/language", web.languagePost)
	mux.HandleFunc("POST /settings/language", web.auth(web.languagePost))
	mux.HandleFunc("GET /setup", web.setupGet)
	mux.HandleFunc("POST /setup", web.setupPost)
	mux.HandleFunc("GET /login", web.loginGet)
	mux.HandleFunc("POST /login", web.loginPost)
	mux.HandleFunc("POST /logout", web.logout)
	mux.HandleFunc("GET /session", web.sessionPing)
	mux.HandleFunc("GET /setup/mode", web.auth(web.wizard(web.setupModeGet)))
	mux.HandleFunc("GET /setup/skip", web.auth(web.wizard(web.setupSkipGet)))
	mux.HandleFunc("POST /setup/express", web.auth(web.wizard(web.setupExpress)))
	mux.HandleFunc("GET /setup/device", web.auth(web.wizard(web.setupDeviceGet)))
	mux.HandleFunc("GET /setup/domain", web.auth(web.wizard(web.setupDomainGet)))
	mux.HandleFunc("POST /setup/domain", web.auth(web.wizard(web.setupDomainPost)))
	mux.HandleFunc("GET /setup/upstreams", web.auth(web.wizard(web.setupUpstreamsGet)))
	mux.HandleFunc("POST /setup/upstreams", web.auth(web.wizard(web.setupUpstreamsPost)))
	mux.HandleFunc("POST /setup/upstreams/test", web.auth(web.wizard(web.setupSpeedTest)))
	mux.HandleFunc("GET /setup/review", web.auth(web.wizard(web.setupReviewGet)))
	mux.HandleFunc("POST /setup/review", web.auth(web.wizard(web.setupReviewPost)))
	mux.HandleFunc("POST /setup/finish", web.auth(web.setupFinish))

	mux.HandleFunc("GET /{$}", web.auth(web.devicesGet))
	mux.HandleFunc("GET "+addPage, web.auth(web.addGet))
	mux.HandleFunc("GET /discovered", web.auth(web.discoveredScan))
	mux.HandleFunc("GET /icons/{file}", web.auth(web.serveIcon))
	mux.HandleFunc("POST /devices", web.auth(web.deviceAdd))
	mux.HandleFunc("POST /devices/{name}", web.auth(web.deviceEdit))
	mux.HandleFunc("POST /devices/{name}/delete", web.auth(web.deviceDelete))
	mux.HandleFunc("POST /devices/{name}/refresh", web.auth(web.deviceRefresh))
	mux.HandleFunc("POST /discovered/{mac}/forget", web.auth(web.discoveredForget))
	mux.HandleFunc("POST /discovered/{mac}/ignore", web.auth(web.discoveredIgnore))
	mux.HandleFunc("POST /discovered/{mac}/unignore", web.auth(web.discoveredUnignore))
	mux.HandleFunc("GET /settings", web.auth(web.settingsGet))
	mux.HandleFunc("POST /settings", web.auth(web.settingsPost))
	mux.HandleFunc("POST /settings/password", web.auth(web.passwordPost))
	mux.HandleFunc("POST /settings/update", web.auth(web.updatePost))
	mux.HandleFunc("POST /settings/check-update", web.auth(web.checkUpdatePost))

	return secureHeaders(http.NewCrossOriginProtection().Handler(mux))
}

// CheckUpdates refreshes the latest release tag once a day for the settings page, and
// sooner after a failed check.
func (web *Web) CheckUpdates(ctx context.Context) {
	for {
		wait := updateRetryEvery

		tag, err := web.latestRelease(ctx, web.version)
		if err == nil {
			web.latest.Store(tag)

			wait = updateCheckEvery
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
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

		hostOnly, _, err := net.SplitHostPort(req.Host)
		if err == nil {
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

		if !web.signedIn(req) {
			web.signIn(writer, req)
			return
		}

		next(writer, req)
	}
}

func (web *Web) signedIn(req *http.Request) bool {
	cookie, err := req.Cookie(auth.SessionCookie)

	return err == nil && web.sess.Valid(cookie.Value, time.Now())
}

func (web *Web) render(writer http.ResponseWriter, status int, name string, data map[string]any) {
	web.languageMu.RLock()

	data["Language"] = i18n.Language()
	data["Languages"] = i18n.Languages()
	data["Messages"] = browserMessages()

	writer.Header().Set("Content-Language", i18n.Language())

	data["Idle"] = int(auth.SessionIdleMax / time.Second) // app.js warns before the session times out

	var buf bytes.Buffer

	err := web.tmpl.ExecuteTemplate(&buf, name, data)
	web.languageMu.RUnlock()

	if err != nil {
		slog.Error(i18n.T("web: render failed"), "template", name, "error", err)
		http.Error(writer, i18n.T("internal error"), http.StatusInternalServerError)

		return
	}

	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.WriteHeader(status)
	_, _ = buf.WriteTo(writer)
}

func (web *Web) startSession(writer http.ResponseWriter, req *http.Request, sessionID string) {
	old, err := req.Cookie(auth.SessionCookie)
	if err == nil {
		web.sess.Delete(old.Value) // rotate: never reuse a pre-login session id
	}

	http.SetCookie(writer, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    sessionID,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// --- login ---

func (web *Web) loginGet(writer http.ResponseWriter, req *http.Request) {
	if !web.store.HasAdmin() {
		http.Redirect(writer, req, "/setup", http.StatusSeeOther)
		return
	}

	web.renderLogin(writer, req, http.StatusOK, "", req.URL.Query().Get("next"), "")
}

func (web *Web) loginPost(writer http.ResponseWriter, req *http.Request) {
	client := clientIP(req).String()
	epoch := web.sess.Epoch() // before the credentials are read, so a password change in between wins

	err := web.verifyCredentials(client, req.PostFormValue("password"), req.PostFormValue("code"))
	if err != nil {
		web.renderLogin(writer, req, loginErrorStatus(err), loginErrorMessage(err), req.PostFormValue("next"), req.PostFormValue("form"))
		return
	}

	sessionID, created := web.sess.CreateSince(time.Now(), epoch)
	if !created {
		slog.Warn(i18n.T("web: login raced a password change"), "client", client)
		web.renderLogin(writer, req, loginErrorStatus(errBadLogin), loginErrorMessage(errBadLogin), req.PostFormValue("next"), req.PostFormValue("form"))

		return
	}

	slog.Info(i18n.T("web: login"), "client", client)
	web.startSession(writer, req, sessionID)

	if web.store.Snapshot().SetupPending {
		http.Redirect(writer, req, "/setup/mode?resumed=1", http.StatusSeeOther)
		return
	}

	web.resumeAfterLogin(writer, req)
}

// verifyCredentials checks password + TOTP under the rate limiter and records the used TOTP step.
// It returns errBadLogin for wrong credentials, or a lockout error.
func (web *Web) verifyCredentials(client, password, code string) error {
	now := time.Now()

	// Counted before the slow check, so a burst of parallel attempts can't exceed the limits.
	// An address that signed in before is spared the global lockout, so other clients
	// can't keep the admin out; it still has its own per-IP limit.
	limits := map[string]int{client: ipFailThreshold}
	if !web.lim.Trusted(client, now) {
		limits[globalLimiterKey] = globalFailLimit
	}

	if wait := web.lim.Attempt(limits, now); wait > 0 {
		return fmt.Errorf(i18n.T("too many failed attempts, try again in %s"), wait.Round(time.Second))
	}

	fail := func() error {
		slog.Warn(i18n.T("web: failed login"), "client", client)
		return errBadLogin // already counted by Attempt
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
		return fmt.Errorf(i18n.T("saving login: %w"), err)
	}

	web.lim.Reset(client)
	web.lim.Reset(globalLimiterKey)
	web.lim.Trust(client, now)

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
	cookie, err := req.Cookie(auth.SessionCookie)
	if err == nil {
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
	IsSelf                                    bool         // whether it's this server, which shows Self for a status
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
// Private warns that Target is a private MAC that may change, when prefilled from a
// discovered device.
type deviceInput struct {
	OldName, Name, Target, Icon string
	Rows                        []appRow
	Private                     bool
}

func (web *Web) devicesGet(writer http.ResponseWriter, req *http.Request) {
	hasDevices := len(web.store.Snapshot().Devices) > 0
	msg := setupMessage(req.URL.Query().Get("setup"), hasDevices)

	web.renderDevices(req.Context(), writer, http.StatusOK, "", msg, deviceInput{})
}

func (web *Web) renderDevices(
	ctx context.Context, writer http.ResponseWriter, status int, errMsg, msg string, submitted deviceInput,
) {
	state := web.store.Snapshot()
	self, _ := routerAddr(web.lanIP(ctx)) // the zero Addr when not found, which no device has

	rows := make([]deviceRow, 0, len(state.Devices))
	for _, dev := range state.Devices {
		rows = append(rows, web.listedDevice(dev, state.Domain, self, submitted))
	}

	probeServices(ctx, rows)

	data := map[string]any{
		"Title": "Devices", "Nav": true, "Error": errMsg, "Msg": msg, "Domain": state.Domain, "Devices": rows,
	}
	web.addDiscovered(data, state)

	web.render(writer, status, "devices.html", data)
}

// listedDevice is dev as the device list shows it: where it is now, its services, and the
// submitted values when it's the device whose edit failed. self is this server's address.
func (web *Web) listedDevice(dev store.Device, domain string, self netip.Addr, submitted deviceInput) deviceRow {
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
		row.IsSelf = addr == self
	}

	for _, svc := range dev.Services {
		app := appRow{
			Name: svc.Name, Port: strconv.Itoa(int(svc.Port)), Protocol: svc.Protocol,
			Host: dev.ServiceHost(svc) + "." + domain, tlsProxy: web.tlsProxy,
		}
		if online {
			app.Resolved = netip.AddrPortFrom(addr, svc.Port).String()
		}

		row.Apps = append(row.Apps, app)
	}

	row.Rows = row.Apps
	if row.Failed {
		row.Rows = submitted.Rows
	}

	return row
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

	fmt.Fprintf(&text, i18n.T("Name: %s (%s.%s)\n%s\n"), row.Path, row.Path, domain, row.addrLine())

	if len(row.Apps) > 0 {
		text.WriteString(i18n.T("Services") + ":\n")
	}

	for _, app := range row.Apps {
		where := app.URL()
		if where == "" {
			where = net.JoinHostPort(app.Host, app.Port)
		}

		fmt.Fprintf(&text, "   - %s >> %s:%s (%s)\n", i18n.T(app.Protocol.Label()), app.Name, app.Port, where)
	}

	return text.String()
}

// FormRows is what the services editor shows: Rows plus a blank row, so one can be added without JS.
func (row deviceRow) FormRows() []appRow {
	return append(slices.Clone(row.Rows), appRow{})
}

// addrLine is Text's address line: a MAC device's current IP too while it's online.
func (row deviceRow) addrLine() string {
	switch {
	case !row.IsMAC:
		return "IP: " + row.SavedTarget
	case row.Resolved == "":
		return "MAC: " + row.SavedTarget + i18n.T(" (offline)")
	default:
		return "MAC/IP: " + row.SavedTarget + " / " + row.Resolved
	}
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
	_ = req.ParseMultipartForm(maxBodyBytes) // as PostFormValue does; a urlencoded form still fills PostForm
	submitted := deviceInputFrom(req.PostForm, oldName)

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

	switch {
	case err != nil && oldName == "":
		web.renderAdd(writer, http.StatusBadRequest, err.Error(), "", submitted)
	case err != nil:
		web.renderDevices(req.Context(), writer, http.StatusBadRequest, err.Error(), "", submitted)
	default:
		http.Redirect(writer, req, "/", http.StatusSeeOther)
	}
}

// deviceInputFrom reads a submitted device form; oldName is the device it edits, or "" to add one.
func deviceInputFrom(form url.Values, oldName string) deviceInput {
	return deviceInput{
		OldName: oldName,
		Name:    form.Get("name"),
		Target:  form.Get("target"),
		Icon:    form.Get("icon"),
		Rows:    submittedRows(form),
	}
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
			return "", fmt.Errorf(i18n.T("the service on port %s needs a name"), row.Port)
		case row.Port == "":
			return "", fmt.Errorf(i18n.T("service %q needs a port"), row.Name)
		case strings.ContainsAny(row.Name+row.Port, " \t:\r\n"):
			return "", fmt.Errorf(i18n.T("service name %q must be letters, digits or hyphens"), row.Name)
		case strings.ContainsAny(string(row.Protocol), " \t:\r\n"):
			return "", fmt.Errorf(i18n.T("service %q has an invalid protocol"), row.Name)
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
		return fmt.Errorf(i18n.T("device %q no longer exists"), oldName)
	case existing >= 0 && existing != old:
		return fmt.Errorf(i18n.T("a device called %q already exists"), dev.Name)
	}

	err := checkServiceNames(state, dev, old)
	if err != nil {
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
				return fmt.Errorf(i18n.T("service %q has the same name as the device %q"), svc.Name, other.Name)
			}
		}

		for _, svc := range other.Services {
			if other.ServiceHost(svc) == dev.Name {
				return fmt.Errorf(i18n.T("%q is already a service of %q"), dev.Name, other.Name)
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
		web.renderDevices(req.Context(), writer, http.StatusInternalServerError, err.Error(), "", deviceInput{})
		return
	}

	http.Redirect(writer, req, "/", http.StatusSeeOther)
}

// --- settings ---

func (web *Web) settingsGet(writer http.ResponseWriter, req *http.Request) {
	web.renderSettings(writer, http.StatusOK, "", req.URL.Query().Get("saved"), nil)
}

// renderSettings shows the settings page. submitted is a DNS settings form to show again, or nil
// for the saved settings.
func (web *Web) renderSettings(writer http.ResponseWriter, status int, errMsg, saved string, submitted url.Values) {
	state := web.store.Snapshot()
	shown := shownDNS(state, submitted)

	latest, _ := web.latest.Load().(string)
	if !update.Newer(latest, web.version) {
		latest = ""
	}

	msg := ""

	var warnings []string

	switch saved {
	case "settings":
		msg = "Settings saved."
		warnings = dnsWarnings(state.Domain, state.Upstreams)
	case "password":
		msg = "Password changed. Other sessions were signed out."
	case "checked":
		if latest == "" {
			msg = "You're on the newest version."
		}
	case "update":
		msg = "Update started. dns-home restarts in about a minute, and then you'll need to sign in again."
	}

	var card *health
	if web.dnsStats != nil {
		card = healthFor(web.dnsStats(), time.Now())
	}

	web.render(writer, status, "settings.html", map[string]any{
		"Title": "Settings", "Nav": true, "Error": errMsg, "Msg": msg, "Warnings": warnings,
		"Domain": shown.Domain, "Upstreams": shown.Upstreams,
		"Version": web.version, "Latest": latest, "Health": card, "CanUpdate": latest != "" && web.updateTrigger() != "",
	})
}

// updatePost asks systemd to run `dns-home update`, which checks the release's signature and
// rolls back if the new version doesn't start.
func (web *Web) updatePost(writer http.ResponseWriter, req *http.Request) {
	trigger := web.updateTrigger()
	if trigger == "" {
		http.NotFound(writer, req)
		return
	}

	err := os.WriteFile(trigger, nil, triggerPerm)
	if err != nil {
		web.renderSettings(writer, http.StatusInternalServerError, fmt.Sprintf(i18n.T("starting the update: %v"), err), "", nil)
		return
	}

	http.Redirect(writer, req, "/settings?saved=update", http.StatusSeeOther)
}

// checkUpdatePost asks GitHub for the newest release now, instead of waiting for the daily check.
func (web *Web) checkUpdatePost(writer http.ResponseWriter, req *http.Request) {
	tag, err := web.latestRelease(req.Context(), web.version)
	if err != nil {
		web.renderSettings(writer, http.StatusBadGateway, fmt.Sprintf(i18n.T("Couldn't check for updates: %v"), err), "", nil)
		return
	}

	web.latest.Store(tag)
	http.Redirect(writer, req, "/settings?saved=checked", http.StatusSeeOther)
}

func (web *Web) settingsPost(writer http.ResponseWriter, req *http.Request) {
	domain, upstreams, err := parseDNS(req.PostFormValue("domain"), req.PostFormValue("upstreams"))
	if err == nil {
		err = web.saveDNS(domain, upstreams)
	}

	if err != nil {
		web.renderSettings(writer, http.StatusBadRequest, err.Error(), "", req.PostForm)
		return
	}

	http.Redirect(writer, req, "/settings?saved=settings", http.StatusSeeOther)
}

// dnsForm is what the DNS settings form shows.
type dnsForm struct{ Domain, Upstreams string }

// shownDNS is the submitted DNS settings form, or the saved settings when submitted is nil.
func shownDNS(state store.State, submitted url.Values) dnsForm {
	if submitted == nil {
		return dnsForm{Domain: state.Domain, Upstreams: strings.Join(state.Upstreams, ", ")}
	}

	return dnsForm{Domain: submitted.Get("domain"), Upstreams: submitted.Get("upstreams")}
}

// parseDNS validates the DNS settings as Settings and the setup wizard both take them.
func parseDNS(domainRaw, upstreamsRaw string) (string, []string, error) {
	domain, err := store.NormalizeDomain(domainRaw)
	if err != nil {
		return "", nil, fmt.Errorf("%w", err) // the message already names the field
	}

	upstreams, err := store.NormalizeUpstreams(upstreamsRaw)
	if err != nil {
		return "", nil, fmt.Errorf("%w", err)
	}

	return domain, upstreams, nil
}

func (web *Web) saveDNS(domain string, upstreams []string) error {
	err := web.store.Update(func(state *store.State) error {
		state.Domain = domain
		state.Upstreams = upstreams

		return nil
	})
	if err != nil {
		return fmt.Errorf(i18n.T("saving DNS settings: %w"), err)
	}

	return nil
}

func (web *Web) passwordPost(writer http.ResponseWriter, req *http.Request) {
	password := req.PostFormValue("password")

	err := checkNewPassword(password, req.PostFormValue("confirm"))
	if err != nil {
		web.renderSettings(writer, http.StatusBadRequest, sentence(err), "", nil)
		return
	}

	err = web.verifyCredentials(clientIP(req).String(), req.PostFormValue("current"), req.PostFormValue("code"))
	if err != nil {
		web.renderSettings(writer, loginErrorStatus(err), loginErrorMessage(err), "", nil)
		return
	}

	hash := web.hash.Hash(password)

	err = web.store.Update(func(state *store.State) error {
		state.Admin.PasswordHash = hash
		return nil
	})
	if err != nil {
		web.renderSettings(writer, http.StatusInternalServerError, err.Error(), "", nil)
		return
	}

	slog.Info(i18n.T("web: password changed"), "client", clientIP(req))
	web.sess.Clear()
	web.startSession(writer, req, web.sess.Create(time.Now()))
	http.Redirect(writer, req, "/settings?saved=password", http.StatusSeeOther)
}

func clientIP(req *http.Request) netip.Addr {
	addrPort, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}

	return addrPort.Addr().Unmap()
}
