package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestWebSetupStartsWizard(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	resp, body := web.createAdmin()

	assert.Equal(t, "/setup/mode", resp.Request.URL.Path)
	assert.Contains(t, body, "Admin account created.")
	assert.Contains(t, body, "Step 2 of 4: Setup type")
	assert.True(t, web.ui.store.Snapshot().SetupPending)
}

func TestWebWizardCrossOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
	}{
		{
			name: "express",
			path: "/setup/express",
		},
		{
			name: "speed_test",
			path: "/setup/upstreams/test",
		},
		{
			name: "review",
			path: "/setup/review",
		},
		{
			name: "finish",
			path: "/setup/finish",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, web.base+test.path, nil)
			require.NoError(t, err)
			req.Header.Set("Origin", "https://evil.example")
			req.Header.Set("Sec-Fetch-Site", "cross-site")

			resp, body := web.do(req)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, body)
			assert.True(t, web.ui.store.Snapshot().SetupPending, "the wizard is untouched")
		})
	}
}

func TestWebSetupSecretNotLeaked(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	for _, path := range []string{
		"/setup/mode", "/setup/domain", "/setup/upstreams",
		"/setup/review?domain=lan&provider=quad9", "/setup/device", "/setup/skip",
	} {
		resp, body := web.get(path)
		require.Equal(t, http.StatusOK, resp.StatusCode, path)
		assert.NotContains(t, body, web.secret, path)
	}
}

func TestWebSetupSkip(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	_, body := web.createAdmin()
	assert.Contains(t, body, `href="/setup/skip"`)

	_, body = web.get("/setup/skip")
	assert.Contains(t, body, "devices named NAME.home.arpa, lookups sent to Quad9 (9.9.9.9, 149.112.112.112)")

	resp, body := web.post("/setup/finish", url.Values{"result": {"skipped"}})
	assert.Equal(t, "/", resp.Request.URL.Path)
	assert.Contains(t, body, "Setup skipped. Change the domain or DNS provider anytime in Settings.")

	state := web.ui.store.Snapshot()
	assert.False(t, state.SetupPending)
	assert.Equal(t, store.DefaultDomain, state.Domain)
	assert.Equal(t, store.DefaultUpstreams(), state.Upstreams)
}

func TestWebSetupResume(t *testing.T) {
	t.Parallel()

	t.Run("pending", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.createAdmin()
		web.post("/logout", nil)

		resp, body := web.login()
		assert.Equal(t, "/setup/mode", resp.Request.URL.Path)
		assert.Equal(t, "1", resp.Request.URL.Query().Get("resumed"))
		assert.Contains(t, body, "Welcome back. Setup isn&#39;t finished yet.")
	})

	t.Run("finished", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.setupAdmin()
		web.post("/logout", nil)

		resp, _ := web.login()
		assert.Equal(t, "/", resp.Request.URL.Path, "a finished wizard is not resumed")
	})
}

func TestWebSetupKeepSavedSettings(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	_, body := web.createAdmin()
	assert.NotContains(t, body, "Keep my saved settings", "nothing to keep on a new install")

	require.NoError(t, web.ui.store.Update(func(state *store.State) error {
		state.Domain = "lan"
		state.Upstreams = []string{"8.8.8.8:53", "8.8.4.4:53"}

		return nil
	}))

	_, body = web.get("/setup/mode")
	assert.Contains(t, body, `href="/setup/device"`)
	assert.Contains(t, body, "Keep my saved settings and go to the last step")
	assert.Contains(t, body, "Devices are named NAME.lan and lookups go to Google (8.8.8.8, 8.8.4.4).")
}

func TestWebWizardGuards(t *testing.T) {
	t.Parallel()

	routes := []string{"/setup/mode", "/setup/skip"}

	t.Run("no_session", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.createAdmin()
		web.post("/logout", nil)

		for _, route := range routes {
			resp, _ := web.get(route)
			assert.Equal(t, "/login", resp.Request.URL.Path, route)
		}
	})

	t.Run("finished", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.setupAdmin()

		for _, route := range routes {
			resp, _ := web.get(route)
			assert.Equal(t, "/", resp.Request.URL.Path, route)
		}

		resp, _ := web.post("/setup/finish", url.Values{"result": {"skipped"}})
		assert.Equal(t, "/", resp.Request.URL.Path)
		assert.Empty(t, resp.Request.URL.Query().Get("setup"), "finishing twice does nothing")
	})

	t.Run("setup_page_with_admin", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.createAdmin()

		resp, _ := web.get("/setup")
		assert.Equal(t, "/setup/mode", resp.Request.URL.Path, "signed in and pending: back to the wizard")

		web.post("/logout", nil)

		resp, body := web.get("/setup")
		assert.Equal(t, http.StatusOK, resp.StatusCode, "nobody signed in")
		assert.Contains(t, body, "Setup is complete")
	})
}

func TestWebSetupAlreadyDone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		signedIn bool
		want     []string
		wantNone []string
	}{
		{
			name:     "signed_in",
			signedIn: true,
			want:     []string{"Setup is complete", `href="/settings"`, `href="/"`},
			wantNone: []string{`href="/login"`},
		},
		{
			name:     "signed_out",
			want:     []string{"Setup is complete", `href="/login"`},
			wantNone: []string{`href="/settings"`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()

			if !test.signedIn {
				web.post("/logout", nil)
			}

			resp, body := web.get("/setup")
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assertBody(t, body, test.want, append(test.wantNone, `name="password"`, web.secret))
		})
	}
}

func TestWebWizardPublicAddress(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/setup/mode", nil)
	req.RemoteAddr = "203.0.113.9:4000"
	req.AddCookie(web.sessionCookie())

	rec := httptest.NewRecorder()
	web.ui.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestWebSetupFirstAdminWins(t *testing.T) {
	t.Parallel()

	first := startWeb(t)
	second := first.withSession("")

	_, body := second.post("/setup/language", url.Values{"language": {"en"}})
	secret := setupSecret(t, body)

	first.createAdmin()

	resp, body := second.post("/setup", url.Values{
		"password": {testPassword},
		"confirm":  {testPassword},
		"secret":   {secret},
		"code":     {mustCode(t, secret, time.Now())},
	})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	assert.Contains(t, body, "Setup was already completed from another browser. Sign in to continue.")
}

func TestWebSetupExpress(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()
	require.NoError(t, web.ui.store.Update(func(state *store.State) error {
		state.Domain, state.Upstreams = "lan", []string{"8.8.8.8:53"} // as after recovering the admin

		return nil
	}))

	resp, body := web.post("/setup/express", nil)
	assert.Equal(t, "/setup/device", resp.Request.URL.Path)
	assert.Contains(t, body, "Settings saved: devices are named NAME.home.arpa and other lookups go to Quad9.")
	assert.Contains(t, body, "Step 4 of 4: First device")

	state := web.ui.store.Snapshot()
	assert.Equal(t, store.DefaultDomain, state.Domain)
	assert.Equal(t, store.DefaultUpstreams(), state.Upstreams)
	assert.True(t, state.SetupPending, "saving doesn't end the wizard")

	resp, body = web.post("/setup/finish", url.Values{"result": {"complete"}})
	assert.Equal(t, "/", resp.Request.URL.Path)
	assert.Contains(t, body, "Setup complete. Add devices here whenever you&#39;re ready.")
	assert.False(t, web.ui.store.Snapshot().SetupPending)
}

func TestWebSetupDevice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		devices []store.Device
		want    []string
		notWant []string
	}{
		{
			name:    "no_devices",
			want:    []string{"Add my first device", "Skip for now", "Then add your first device"},
			notWant: []string{"Go to devices"},
		},
		{
			name:    "with_devices",
			devices: []store.Device{{Name: "nas", IP: "192.168.1.10"}},
			want:    []string{"Go to devices"},
			notWant: []string{"Skip for now", "Then add your first device"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()
			require.NoError(t, web.ui.store.Update(func(state *store.State) error {
				state.Devices = test.devices

				return nil
			}))

			_, body := web.get("/setup/device")
			for _, want := range test.want {
				assert.Contains(t, body, want)
			}

			for _, notWant := range test.notWant {
				assert.NotContains(t, body, notWant)
			}

			assert.Equal(t, strings.Count(body, `action="/setup/finish"`), strings.Count(body, `name="result" value="complete"`),
				"every way out of this page completes setup")
			assert.NotContains(t, body, `href="/setup/skip"`, "Skip for now already ends setup")
			assert.Contains(t, body, "the one in the setup link that install printed", "127.0.0.1 is never offered for the router")
		})
	}
}

func TestWebSetupDeviceShowsPiAddress(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()
	web.ui.lanIP = func(context.Context) string { return "192.168.0.84" }

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/setup/device", nil)
	req.Host = "172.18.0.1:8443" // a Docker bridge: private, but the router can't reach it
	req.RemoteAddr = "172.18.0.1:4000"
	req.AddCookie(web.sessionCookie())

	rec := httptest.NewRecorder()
	web.ui.Handler().ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), "<code>192.168.0.84</code>", "the address on the router's network")
	assert.NotContains(t, rec.Body.String(), "172.18.0.1")
}

func TestWebSetupFirstDevicePrefill(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		lanIP      string
		form       url.Values
		wantPath   string
		wantName   string
		wantTarget string
	}{
		{
			name:       "add_my_first_device",
			lanIP:      "192.168.0.84",
			form:       url.Values{"result": {"complete"}, "prefill": {"server"}},
			wantPath:   addPage,
			wantName:   "dns-home",
			wantTarget: "192.168.0.84",
		},
		{
			name:     "skip_for_now",
			lanIP:    "192.168.0.84",
			form:     url.Values{"result": {"complete"}},
			wantPath: "/",
		},
		{
			name:     "no_lan_address",
			lanIP:    "localhost",
			form:     url.Values{"result": {"complete"}, "prefill": {"server"}},
			wantPath: addPage,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.ui.lanIP = func(context.Context) string { return test.lanIP }
			web.createAdmin()

			resp, body := web.post("/setup/finish", test.form)
			assert.Equal(t, test.wantPath, resp.Request.URL.Path)

			if test.wantPath == addPage {
				assert.Contains(t, body, `name="name" value="`+test.wantName+`"`)
				assert.Contains(t, body, `name="target" value="`+test.wantTarget+`"`)
			}

			assert.Empty(t, web.ui.store.Snapshot().Devices, "prefilled, not saved")
		})
	}
}

func TestWebSetupDeviceOffersServer(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.ui.lanIP = func(context.Context) string { return "192.168.0.84" }
	web.createAdmin()

	_, body := web.get("/setup/device")
	assert.Contains(t, body, `name="prefill" value="server"`)
	assert.Equal(t, 1, strings.Count(body, `name="prefill"`), "only Add my first device prefills")
	assert.Contains(t, body, "dns-home.home.arpa")
}

func TestRouterAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		host string
		want string // "" = not shown
	}{
		{
			name: "private_ipv4",
			host: "192.168.1.2",
			want: "192.168.1.2",
		},
		{
			name: "private_ipv4_with_port",
			host: "10.0.0.5:8443",
			want: "10.0.0.5",
		},
		{
			name: "hostname",
			host: "raspberrypi.local:8443",
		},
		{
			name: "localhost",
			host: "localhost:8443",
		},
		{
			name: "loopback",
			host: "127.0.0.1:8443",
		},
		{
			name: "ipv6",
			host: "[fd00::2]:8443",
		},
		{
			name: "public_ipv4",
			host: "203.0.113.4",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			addr, found := routerAddr(test.host)
			assert.Equal(t, test.want != "", found)

			if found {
				assert.Equal(t, test.want, addr.String())
			}
		})
	}
}

func TestWebSetupProgress(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		want string // the progress list, done phases carry (done)
	}{
		{
			name: "mode",
			path: "/setup/mode",
			want: `<li class="done">Account<span class="sr"> (done)</span></li><li aria-current="step">Setup type</li>` +
				`<li>DNS settings</li><li>First device</li>`,
		},
		{
			name: "domain",
			path: "/setup/domain",
			want: `<li aria-current="step">DNS settings</li>`,
		},
		{
			name: "device_after_express",
			path: "/setup/device?saved=express",
			want: `<li class="done">DNS settings <small>Default</small><span class="sr"> (done)</span></li><li aria-current="step">First device</li>`,
		},
		{
			name: "device_after_keep",
			path: "/setup/device",
			want: `<li class="done">DNS settings <small>Kept</small>`,
		},
		{
			name: "device_after_custom",
			path: "/setup/device?saved=custom",
			want: `<li class="done">DNS settings<span class="sr"> (done)</span></li>`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			_, body := web.get(test.path)
			assert.Contains(t, body, `<ol class="progress" aria-label="Setup progress">`)
			assert.Contains(t, body, test.want)
		})
	}
}

func TestSetupMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		result     string
		hasDevices bool
		want       string
	}{
		{
			name:   "complete",
			result: "complete",
			want:   "Setup complete. Add devices here whenever you're ready.",
		},
		{
			name:       "complete_with_devices",
			result:     "complete",
			hasDevices: true,
			want:       "Setup complete.",
		},
		{
			name:   "skipped",
			result: "skipped",
			want:   "Setup skipped. Change the domain or DNS provider anytime in Settings.",
		},
		{
			name:   "unknown_is_empty",
			result: "evil",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, setupMessage(test.result, test.hasDevices))
		})
	}
}

// createAdmin creates the admin account through /setup and returns where it lands: the
// wizard, still pending.
func (web *webClient) createAdmin() (*http.Response, string) {
	web.t.Helper()

	_, body := web.post("/setup/language", url.Values{"language": {"en"}})
	secret := setupSecret(web.t, body)
	web.secret, web.setupAt = secret, time.Now()

	resp, body := web.post("/setup", url.Values{
		"password": {testPassword},
		"confirm":  {testPassword},
		"secret":   {secret},
		"code":     {mustCode(web.t, secret, web.setupAt)},
	})
	require.Equal(web.t, http.StatusOK, resp.StatusCode)

	return resp, body
}

// login signs in with the code of the time step after the one that created the admin.
func (web *webClient) login() (*http.Response, string) {
	web.t.Helper()

	return web.post("/login", url.Values{"password": {testPassword}, "code": {mustCode(web.t, web.secret, web.setupAt.Add(totpStep))}})
}

func (web *webClient) sessionCookie() *http.Cookie {
	web.t.Helper()

	base, err := url.Parse(web.base)
	require.NoError(web.t, err)

	for _, cookie := range web.client.Jar.Cookies(base) {
		if strings.HasPrefix(cookie.Name, "__Host-") {
			return cookie
		}
	}

	require.FailNow(web.t, "not signed in")

	return nil
}
