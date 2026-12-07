package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	state := web.ui.store.Snapshot()
	assert.Equal(t, "lan", state.Domain)
	assert.Equal(t, []string{"9.9.9.9:53", "1.1.1.1:53"}, state.Upstreams)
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
			wantError:  "password must be at least 12 characters",
		},
		{
			name:       "confirm_mismatch",
			current:    testPassword,
			password:   newPassword,
			confirm:    newPassword + "!",
			wantStatus: http.StatusBadRequest,
			wantError:  "passwords don&#39;t match",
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
