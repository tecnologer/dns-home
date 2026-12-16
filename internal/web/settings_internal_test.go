package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/resolver"
	"github.com/tecnologer/dns-home/internal/store"
)

const newPassword = "another long password"

func TestWebSettings(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, body := web.post("/settings", url.Values{"domain": {"lan"}, "upstreams": {"9.9.9.9, 1.1.1.1:53"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/settings", resp.Request.URL.Path)
	assert.Contains(t, body, "Settings saved.")
	assert.Contains(t, body, `name="domain" value="lan"`)
	assert.Contains(t, body, "Use two addresses of one provider", "upstream help text")
	assert.Contains(t, body, "<code>9.9.9.9, 149.112.112.112</code> (Quad9, blocks malicious sites)")
	assert.Contains(t, body, "<code>8.8.8.8, 8.8.4.4</code> (Google, unfiltered)")
	assert.Contains(t, body, "Avoid your router")

	state := web.ui.store.Snapshot()
	assert.Equal(t, "lan", state.Domain)
	assert.Equal(t, []string{"9.9.9.9:53", "1.1.1.1:53"}, state.Upstreams)
}

func TestWebSettingsDNSHealth(t *testing.T) {
	t.Parallel()

	stats := resolver.Stats{
		Since:    time.Now().Add(-3*time.Hour - time.Minute),
		External: 200,
		Slow:     2,
		FromPi:   50,
		Hedged:   4,
		Lookups:  150,
		Upstreams: []resolver.UpstreamStats{
			{Addr: "9.9.9.9:53", Answered: 140, Typical: 43 * time.Millisecond},
			{Addr: "149.112.112.112:53", Answered: 10, Failed: 12, FailingInARow: 12, Typical: 50 * time.Millisecond},
			{Addr: "192.0.2.7:5353"},
		},
	}

	web := startWebWith(t, false, func() resolver.Stats { return stats }, "")
	web.setupAdmin()

	_, body := web.get("/settings")
	for _, want := range []string{
		"DNS health",
		"since the last restart, 3 h ago",
		"<td>9.9.9.9</td><td>43 ms</td><td>140</td><td>0</td><td></td>",
		"<td>149.112.112.112</td><td>50 ms</td><td>10</td><td>12</td><td><span class=\"pill off\">Not responding</span></td>",
		"<td>192.0.2.7:5353</td><td>—</td><td>0</td><td>0</td><td></td>",
		"<dt>External lookups</dt><dd>200</dd>",
		"<dt>Over 1 second</dt><dd>2</dd>",
		"<dt>Answered from cache</dt><dd>25%</dd>",
		"<dt>Asked a second server</dt><dd>3%</dd>",
	} {
		assert.Contains(t, body, want)
	}
}

func TestWebSettingsDNSHealthHidden(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	_, body := web.get("/settings")
	assert.NotContains(t, body, "DNS health", "no stats source, no card")
}

func TestAgo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		since time.Duration
		want  string
	}{
		{
			name:  "seconds",
			since: 40 * time.Second,
			want:  "less than a minute ago",
		},
		{
			name:  "minutes",
			since: 59 * time.Minute,
			want:  "59 min ago",
		},
		{
			name:  "hours",
			since: 47 * time.Hour,
			want:  "47 h ago",
		},
		{
			name:  "days",
			since: 49 * time.Hour,
			want:  "2 days ago",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, ago(test.since))
		})
	}
}

func TestPercent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		part  uint64
		whole uint64
		want  string
	}{
		{
			name: "nothing_yet",
			want: "—",
		},
		{
			name:  "rounds",
			part:  4,
			whole: 150,
			want:  "3%",
		},
		{
			name:  "all",
			part:  7,
			whole: 7,
			want:  "100%",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, percent(test.part, test.whole))
		})
	}
}

func TestWebSettingsUpstreamWarnings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		upstreams string
		want      string // "" = no warning
	}{
		{
			name:      "filtered_and_unfiltered",
			upstreams: "8.8.8.8, 9.9.9.9",
			want:      "Heads up: Google and Quad9 filter differently",
		},
		{
			name:      "google_pair",
			upstreams: "8.8.8.8, 8.8.4.4",
		},
		{
			name:      "quad9_pair",
			upstreams: "9.9.9.9, 149.112.112.112",
		},
		{
			name:      "two_unfiltered_providers",
			upstreams: "8.8.8.8, 1.1.1.1",
		},
		{
			name:      "router",
			upstreams: "192.168.0.1",
			want:      "Heads up: 192.168.0.1 looks like a router",
		},
		{
			name:      "unknown_public_server",
			upstreams: "203.0.113.5, 9.9.9.9",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()

			resp, body := web.post("/settings", url.Values{"domain": {"lan"}, "upstreams": {test.upstreams}})
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Contains(t, body, "Settings saved.", "a warning never blocks saving")

			if test.want == "" {
				assert.NotContains(t, body, "Heads up")
			} else {
				assert.Contains(t, body, test.want)
			}

			_, body = web.get("/settings")
			assert.NotContains(t, body, "Heads up", "only shown right after saving")
		})
	}
}

func TestWebSettingsDomainWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		domain string
		warns  bool
	}{
		{
			name:   "local",
			domain: "local",
			warns:  true,
		},
		{
			name:   "example_com",
			domain: "example.com",
			warns:  true,
		},
		{
			name:   "home_arpa",
			domain: "home.arpa",
		},
		{
			name:   "lan",
			domain: "lan",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()

			_, body := web.post("/settings", url.Values{"domain": {test.domain}, "upstreams": {"9.9.9.9"}})
			assert.Contains(t, body, "Settings saved.")
			assert.Equal(t, test.warns, strings.Contains(body, "Heads up"))
			assert.Equal(t, test.domain, web.ui.store.Snapshot().Domain, "saved anyway")
		})
	}
}

func TestWebSettingsRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		domain    string
		upstreams string
		wantError string
	}{
		{
			name:      "empty_domain",
			upstreams: "1.1.1.1",
			wantError: "domain is required",
		},
		{
			name:      "upstream_not_an_ip",
			domain:    "lan",
			upstreams: "dns.google",
			wantError: "must be an IP address with optional :port",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()
			before := web.ui.store.Snapshot()

			resp, body := web.post("/settings", url.Values{"domain": {test.domain}, "upstreams": {test.upstreams}})
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantError)

			after := web.ui.store.Snapshot()
			assert.Equal(t, before.Domain, after.Domain, "a rejected form must change nothing")
			assert.Equal(t, before.Upstreams, after.Upstreams, "a rejected form must change nothing")
		})
	}
}

func TestWebSettingsShowsUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		latest     string
		wantNotice bool
	}{
		{
			name:       "newer_release",
			latest:     "v9.0.0",
			wantNotice: true,
		},
		{
			name:   "invalid_tag",
			latest: "garbage",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()
			web.ui.latest.Store(test.latest)

			_, body := web.get("/settings")
			assert.Equal(t, test.wantNotice, strings.Contains(body, "Version <code>"+test.latest+"</code> is available"))
			assert.Equal(t, !test.wantNotice, strings.Contains(body, "Up to date"))
		})
	}
}

func TestWebSettingsCheckUpdate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		release    string // the tag GitHub answers with
		failure    error
		wantStatus int
		wantPath   string
		wantBody   string
	}{
		{
			name:       "newer_release",
			release:    "v9.0.0",
			wantStatus: http.StatusOK,
			wantPath:   "/settings",
			wantBody:   "Version <code>v9.0.0</code> is available",
		},
		{
			name:       "up_to_date",
			release:    "dev",
			wantStatus: http.StatusOK,
			wantPath:   "/settings",
			wantBody:   "You&#39;re on the newest version.",
		},
		{
			name:       "github_unreachable",
			failure:    errors.New("network is unreachable"),
			wantStatus: http.StatusBadGateway,
			wantPath:   "/settings/check-update", // the error is shown in place, like every settings error
			wantBody:   "Couldn&#39;t check for updates: network is unreachable",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()

			var asked string

			web.ui.latestRelease = func(_ context.Context, version string) (string, error) {
				asked = version
				return test.release, test.failure
			}

			_, body := web.get("/settings")
			require.Contains(t, body, `action="/settings/check-update"`)

			resp, body := web.post("/settings/check-update", nil)
			require.Equal(t, test.wantStatus, resp.StatusCode, body)
			assert.Equal(t, test.wantPath, resp.Request.URL.Path)
			assert.Contains(t, body, test.wantBody)
			assert.Equal(t, "dev", asked, "GitHub is asked as this version")
			assert.Equal(t, test.release == "dev", strings.Contains(body, "newest version"), "only when there's no update")
		})
	}
}

func TestWebSettingsUpdateButton(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		installed  bool
		latest     string
		wantButton bool
	}{
		{
			name:       "installed_with_newer_release",
			installed:  true,
			latest:     "v9.0.0",
			wantButton: true,
		},
		{
			name:      "installed_and_up_to_date",
			installed: true,
			latest:    "garbage",
		},
		{
			name:   "not_installed",
			latest: "v9.0.0",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			trigger := ""
			if test.installed {
				trigger = filepath.Join(t.TempDir(), "update-requested")
			}

			web := startWebWith(t, false, nil, trigger)
			web.setupAdmin()
			web.ui.latest.Store(test.latest)

			_, body := web.get("/settings")
			assert.Equal(t, test.wantButton, strings.Contains(body, `action="/settings/update"`))
			assert.Equal(t, test.wantButton, strings.Contains(body, "Update to v9.0.0</button>"))
			assert.Equal(t, test.latest != "v9.0.0", strings.Contains(body, "Check for updates"), "the update replaces the check")
			assert.Equal(t, test.latest == "v9.0.0" && !test.installed, strings.Contains(body, "sudo dns-home update"))
		})
	}
}

func TestWebSettingsUpdateStarts(t *testing.T) {
	t.Parallel()

	trigger := filepath.Join(t.TempDir(), "update-requested")
	web := startWebWith(t, false, nil, trigger)
	web.setupAdmin()

	resp, body := web.post("/settings/update", nil)
	assert.Equal(t, "/settings", resp.Request.URL.Path)
	assert.Contains(t, body, "Update started.")
	assert.FileExists(t, trigger)
}

func TestWebSettingsUpdateNotInstalled(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, _ := web.post("/settings/update", nil)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWebPasswordChange(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	secret := web.setupAdmin()

	resp, body := web.post("/settings/password", url.Values{
		"current":  {testPassword},
		"code":     {mustCode(t, secret, time.Now().Add(totpStep))},
		"password": {newPassword},
		"confirm":  {newPassword},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/settings", resp.Request.URL.Path, "this session stays signed in")
	assert.Contains(t, body, "Password changed. Other sessions were signed out.")

	hash := web.ui.store.Snapshot().Admin.PasswordHash
	assert.True(t, web.ui.hash.Verify(newPassword, hash), "the new password must be stored")
	assert.False(t, web.ui.hash.Verify(testPassword, hash), "the old password must stop working")
}

func TestWebPasswordChangeSignsOutOtherSessions(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	secret := web.setupAdmin()
	other := web.withSession(web.ui.sess.Create(time.Now()))

	resp, _ := other.get("/")
	require.Equal(t, "/", resp.Request.URL.Path, "the other session starts signed in")

	web.post("/settings/password", url.Values{
		"current":  {testPassword},
		"code":     {mustCode(t, secret, time.Now().Add(totpStep))},
		"password": {newPassword},
		"confirm":  {newPassword},
	})

	resp, _ = other.get("/")
	assert.Equal(t, "/login", resp.Request.URL.Path)
}

// A login with the old password that races a password change must not get a session that
// outlives the change.
func TestWebPasswordChangeRacingLogin(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	secret := web.setupAdmin()
	attacker := web.withSession("none")

	// The change uses step, the login step+1: both stay valid if the clock crosses a step.
	step := time.Now().Unix() / int64(totpStep/time.Second)

	require.NoError(t, web.ui.store.Update(func(state *store.State) error {
		state.Admin.LastTOTPStep = step - 1
		return nil
	}))

	form := url.Values{
		"current":  {testPassword},
		"code":     {mustCode(t, secret, time.Unix(step*int64(totpStep/time.Second), 0))},
		"password": {newPassword},
		"confirm":  {newPassword},
	}.Encode()
	changed := make(chan error, 1)

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, web.base+"/settings/password", strings.NewReader(form))
		if err != nil {
			changed <- err
			return
		}

		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := web.client.Do(req)
		if err == nil {
			err = resp.Body.Close()
		}

		changed <- err
	}()

	// Once the change has used its code it is hashing the new password: log in now.
	require.Eventually(t, func() bool {
		return web.ui.store.Snapshot().Admin.LastTOTPStep == step
	}, 5*time.Second, time.Millisecond)

	attacker.post("/login", url.Values{
		"password": {testPassword},
		"code":     {mustCode(t, secret, time.Unix((step+1)*int64(totpStep/time.Second), 0))},
	})
	require.NoError(t, <-changed)
	require.False(t, web.ui.hash.Verify(testPassword, web.ui.store.Snapshot().Admin.PasswordHash), "the change must have happened")

	resp, _ := attacker.get("/session")
	assert.NotEqual(t, http.StatusNoContent, resp.StatusCode, "a session from the old password must not survive the change")
}

func TestWebPasswordChangeRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		current    string
		password   string
		confirm    string
		wantStatus int
		wantError  string
	}{
		{
			name:       "too_short",
			current:    testPassword,
			password:   "short",
			confirm:    "short",
			wantStatus: http.StatusBadRequest,
			wantError:  "Use at least 12 characters for the password.",
		},
		{
			name:       "confirm_mismatch",
			current:    testPassword,
			password:   newPassword,
			confirm:    newPassword + "!",
			wantStatus: http.StatusBadRequest,
			wantError:  "The two passwords don&#39;t match.",
		},
		{
			name:       "wrong_current_password",
			current:    "wrong password!!",
			password:   newPassword,
			confirm:    newPassword,
			wantStatus: http.StatusUnauthorized,
			wantError:  genericLoginError,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			secret := web.setupAdmin()
			hash := web.ui.store.Snapshot().Admin.PasswordHash

			code := mustCode(t, secret, time.Now().Add(totpStep))
			resp, body := web.post("/settings/password", url.Values{
				"current": {test.current}, "code": {code}, "password": {test.password}, "confirm": {test.confirm},
			})
			require.Equal(t, test.wantStatus, resp.StatusCode)
			assert.Contains(t, body, test.wantError)
			assert.Equal(t, hash, web.ui.store.Snapshot().Admin.PasswordHash, "the password must not change")
		})
	}
}

func TestWebSettingsManualUpdate(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()
	web.ui.version = "v0.0.8"
	web.ui.latestRelease = func(context.Context, string) (string, error) {
		return "v0.0.9", nil
	}

	trigger := filepath.Join(t.TempDir(), "update-requested")
	installed := false
	web.ui.updateTrigger = func() string {
		if installed {
			return trigger
		}

		return ""
	}

	_, body := web.get("/settings")
	require.Contains(t, body, "Check for updates")
	require.Contains(t, body, "/settings/password")
	assert.Greater(t, strings.Index(body, "Check for updates"), strings.Index(body, "/settings/password"))

	installed = true
	resp, body := web.post("/settings/check-update", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "Update to v0.0.9")
	require.Contains(t, body, "/settings/password")
	assert.Greater(t, strings.Index(body, "Update to v0.0.9"), strings.Index(body, "/settings/password"))
	assert.NoFileExists(t, trigger)

	resp, body = web.post("/settings/update", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "Update started.")
	assert.FileExists(t, trigger)

	installed = false
	resp, _ = web.post("/settings/update", nil)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}
