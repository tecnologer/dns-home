package web

import (
	"bytes"
	"context"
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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/tecnologer/dns-home/internal/auth"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	resultComplete = "complete"
	resultSkipped  = "skipped"
	focusPassword  = "password"
	focusCode      = "code"
	// prefillServer asks Devices to open the add form with this server filled in.
	prefillServer    = "server"
	serverDeviceName = "dns-home"
)

const errAlreadySetUp = i18n.MessageError("already configured")

// --- step 1: the admin account ---

// localClient is whether req comes from this network: setup is never offered to the internet.
func localClient(req *http.Request) bool {
	addr := clientIP(req)

	return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast()
}

func (web *Web) setupGet(writer http.ResponseWriter, req *http.Request) {
	if web.store.HasAdmin() {
		web.setupDone(writer, req)
		return
	}

	if !localClient(req) {
		http.Error(writer, i18n.T("setup is only available from the local network"), http.StatusForbidden)
		return
	}

	if !i18n.Supported(web.store.Snapshot().Language) || req.URL.Query().Has("language") {
		web.render(writer, http.StatusOK, "language.html", map[string]any{"Title": "Language"})
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: "admin"})
	if err != nil {
		http.Error(writer, i18n.T("internal error"), http.StatusInternalServerError)
		return
	}

	web.renderSetup(writer, http.StatusOK, key.Secret(), "", focusPassword)
}

// renderSetup shows step 1. focus names the field to fix, when errMsg says what's wrong.
func (web *Web) renderSetup(writer http.ResponseWriter, status int, secret, errMsg, focus string) {
	data := map[string]any{"Title": "Setup · Account", "Secret": secret, "Error": errMsg, "Focus": focus}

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
	switch {
	case web.store.HasAdmin():
		web.renderAlreadySetUp(writer)
		return
	case !localClient(req):
		http.Error(writer, i18n.T("setup is only available from the local network"), http.StatusForbidden)
		return
	}

	if !i18n.Supported(web.store.Snapshot().Language) {
		http.Redirect(writer, req, "/setup", http.StatusSeeOther)
		return
	}

	secret := req.PostFormValue("secret")
	password := req.PostFormValue("password")

	err := checkNewPassword(password, req.PostFormValue("confirm"))
	if err != nil {
		web.renderSetup(writer, http.StatusBadRequest, secret, sentence(err), focusPassword)
		return
	}

	step, valid := auth.CheckTOTP(secret, req.PostFormValue("code"), time.Now(), 0)
	if !valid {
		web.renderSetup(writer, http.StatusBadRequest, secret, "That code didn't work. Make sure you scanned the QR code "+
			"on this page (not an older one) and that your phone sets its time automatically, then enter the current code.", focusCode)

		return
	}

	hash := web.hash.Hash(password)

	err = web.store.Update(func(state *store.State) error {
		if state.Admin != nil {
			return errAlreadySetUp
		}

		state.Admin = &store.Admin{PasswordHash: hash, TOTPSecret: secret, LastTOTPStep: step}
		state.SetupPending = true

		return nil
	})
	if err != nil {
		web.renderAlreadySetUp(writer)
		return
	}

	slog.Info(i18n.T("web: admin account created"), "client", clientIP(req))
	web.startSession(writer, req, web.sess.Create(time.Now()))
	http.Redirect(writer, req, "/setup/mode?created=1", http.StatusSeeOther)
}

// renderAlreadySetUp answers a second browser that finished step 1 after the first one.
func (web *Web) renderAlreadySetUp(writer http.ResponseWriter) {
	web.render(writer, http.StatusConflict, "login.html", map[string]any{
		"Title": titleSignIn, "Msg": "Setup was already completed from another browser. Sign in to continue.",
	})
}

func checkNewPassword(password, confirm string) error {
	switch {
	case len(password) < minPasswordLen:
		return fmt.Errorf(i18n.T("use at least %d characters for the password"), minPasswordLen)
	case len(password) > maxPasswordLen:
		return fmt.Errorf(i18n.T("use at most %d characters for the password"), maxPasswordLen)
	case password != confirm:
		return errors.New(i18n.T("the two passwords don't match"))
	}

	return nil
}

// sentence turns an error into text for a person: capitalized, with a final period.
func sentence(err error) string {
	text := err.Error()
	if text == "" {
		return text
	}

	_, size := utf8.DecodeRuneInString(text)

	return strings.ToUpper(text[:size]) + strings.TrimSuffix(text[size:], ".") + "."
}

// --- the wizard after step 1 ---

// wizard lets next run only while setup is pending, and only for this network.
func (web *Web) wizard(next http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, req *http.Request) {
		if !localClient(req) {
			http.Error(writer, i18n.T("setup is only available from the local network"), http.StatusForbidden)
			return
		}

		if !web.store.Snapshot().SetupPending {
			http.Redirect(writer, req, "/", http.StatusSeeOther)
			return
		}

		next(writer, req)
	}
}

func (web *Web) setupModeGet(writer http.ResponseWriter, req *http.Request) {
	state := web.store.Snapshot()

	msg := ""

	switch {
	case req.URL.Query().Get("created") == "1":
		msg = "Admin account created. Each authenticator code works only once: if you sign in again right away, " +
			"wait for the app to show a new code."
	case req.URL.Query().Get("resumed") == "1":
		msg = "Welcome back. Setup isn't finished yet. Pick how to continue: Express applies the default settings, " +
			"Custom starts from what you've already saved."
	}

	web.render(writer, http.StatusOK, "setup-mode.html", map[string]any{
		"Title": "Setup · Setup type", "Msg": msg, "Steps": setupSteps(phaseMode, ""),
		"Keep":   state.Domain != store.DefaultDomain || !slices.Equal(state.Upstreams, store.DefaultUpstreams()),
		"Domain": state.Domain, "Provider": providerText(state.Upstreams),
	})
}

// setupDone answers /setup once the admin exists: back to the wizard if it's still running,
// otherwise a page that says setup is over and where to go instead.
func (web *Web) setupDone(writer http.ResponseWriter, req *http.Request) {
	signedIn := web.signedIn(req)
	if signedIn && web.store.Snapshot().SetupPending {
		http.Redirect(writer, req, "/setup/mode", http.StatusSeeOther)
		return
	}

	web.render(writer, http.StatusOK, "setup-done.html", map[string]any{
		"Title": "Setup", "Nav": signedIn, "SignedIn": signedIn,
	})
}

func (web *Web) setupSkipGet(writer http.ResponseWriter, _ *http.Request) {
	state := web.store.Snapshot()

	web.render(writer, http.StatusOK, "setup-skip.html", map[string]any{
		"Title": "Setup · Skip", "Domain": state.Domain, "Provider": providerText(state.Upstreams),
	})
}

// setupFinish ends the wizard. It needs no wizard guard: finishing twice changes nothing.
func (web *Web) setupFinish(writer http.ResponseWriter, req *http.Request) {
	if !web.store.Snapshot().SetupPending {
		http.Redirect(writer, req, "/", http.StatusSeeOther)
		return
	}

	result := resultComplete
	if req.PostFormValue("result") == resultSkipped {
		result = resultSkipped
	}

	err := web.store.Update(func(state *store.State) error {
		state.SetupPending = false

		return nil
	})
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}

	next := "/?setup=" + result
	if result == resultComplete && req.PostFormValue("prefill") == prefillServer {
		next = addPage + "?setup=" + result + "&prefill=" + prefillServer
	}

	http.Redirect(writer, req, next, http.StatusSeeOther)
}

// serverDevice is this server as a device, to prefill the first one: the add form is open
// with it, and nothing is saved until the user presses Add. ok is false without a LAN address.
func (web *Web) serverDevice(ctx context.Context) (deviceInput, bool) {
	addr, found := routerAddr(web.lanIP(ctx))
	if !found {
		return deviceInput{}, false
	}

	return deviceInput{Name: serverDeviceName, Target: addr.String()}, true
}

func (web *Web) setupExpress(writer http.ResponseWriter, req *http.Request) {
	err := web.saveDNS(store.DefaultDomain, store.DefaultUpstreams())
	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}

	http.Redirect(writer, req, "/setup/device?saved=express", http.StatusSeeOther)
}

func (web *Web) setupDeviceGet(writer http.ResponseWriter, req *http.Request) {
	state := web.store.Snapshot()

	msg, note := "", "Kept"

	switch req.URL.Query().Get("saved") {
	case "express":
		msg = fmt.Sprintf(i18n.T("Settings saved: devices are named NAME.%s and other lookups go to %s."),
			state.Domain, providerName(state.Upstreams))
		note = "Default"
	case "custom":
		msg, note = "Settings saved.", ""
	}

	data := map[string]any{
		"Title": "Setup · First device", "Msg": msg, "Domain": state.Domain, "HasDevices": len(state.Devices) > 0,
		"Steps": setupSteps(phaseDevice, note),
	}
	if server, found := web.serverDevice(req.Context()); found {
		data["PiAddr"], data["ServerName"] = server.Target, server.Name
	}

	web.render(writer, http.StatusOK, "setup-device.html", data)
}

// routerAddr returns host (an address, with or without a port) when it's one to give a
// router: a private IPv4 address. Names, loopback and IPv6 aren't.
func routerAddr(host string) (netip.Addr, bool) {
	name, _, err := net.SplitHostPort(host)
	if err == nil {
		host = name
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}

	addr = addr.Unmap()

	return addr, addr.Is4() && addr.IsPrivate()
}

const (
	phaseMode   = 1 // phases count from 0: Account
	phaseDNS    = 2
	phaseDevice = 3
)

// stepRow is one phase in the setup progress list.
type stepRow struct {
	Name, Note    string
	Done, Current bool
}

// setupSteps lists the wizard's phases with current marked. dnsNote labels a finished DNS
// phase: Default after Express, Kept when the saved settings were kept.
func setupSteps(current int, dnsNote string) []stepRow {
	names := []string{"Account", "Setup type", "DNS settings", "First device"}
	rows := make([]stepRow, len(names))

	for index, name := range names {
		rows[index] = stepRow{Name: name, Done: index < current, Current: index == current}
	}

	if current > phaseDNS {
		rows[phaseDNS].Note = dnsNote
	}

	return rows
}

// setupMessage is what Devices says right after the wizard ends with result.
func setupMessage(result string, hasDevices bool) string {
	switch {
	case result == resultSkipped:
		return "Setup skipped. Change the domain or DNS provider anytime in Settings."
	case result == resultComplete && hasDevices:
		return "Setup complete."
	case result == resultComplete:
		return "Setup complete. Add devices here whenever you're ready."
	default:
		return ""
	}
}

// providerName names a known provider, or lists the addresses.
func providerName(upstreams []string) string {
	if preset, found := presetFor(upstreams); found {
		return preset.Name
	}

	return hosts(upstreams)
}

// providerText names where upstreams send lookups: "Quad9 (9.9.9.9, 149.112.112.112)", or
// just the addresses when they're no known provider's pair.
func providerText(upstreams []string) string {
	if preset, found := presetFor(upstreams); found {
		return preset.Name + " (" + hosts(upstreams) + ")"
	}

	return hosts(upstreams)
}

// presetFor returns the preset whose list is exactly upstreams.
func presetFor(upstreams []string) (store.UpstreamPreset, bool) {
	for _, preset := range store.UpstreamPresets() {
		if slices.Equal(preset.Upstreams, upstreams) {
			return preset, true
		}
	}

	return store.UpstreamPreset{}, false
}

// hosts lists upstreams for people: comma separated, without the usual port 53.
func hosts(upstreams []string) string {
	names := make([]string, 0, len(upstreams))
	for _, upstream := range upstreams {
		names = append(names, strings.TrimSuffix(upstream, ":53"))
	}

	return strings.Join(names, ", ")
}
