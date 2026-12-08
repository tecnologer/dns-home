package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/store"
	"golang.org/x/net/html"
)

func TestWebResumeForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		form     url.Values
		wantBody []string // the unsaved form, shown again
		notBody  []string
	}{
		{
			name:     "add_device",
			path:     "/devices",
			form:     url.Values{"name": {"nas"}, "target": {"192.168.1.9"}, "svc_name": {"files"}, "svc_port": {"8080"}},
			wantBody: []string{`value="nas"`, `value="192.168.1.9"`, `value="files"`, `<details class="add" open>`},
		},
		{
			name:     "edit_device",
			path:     "/devices/printer",
			form:     url.Values{"name": {"printer2"}, "target": {"192.168.1.30"}},
			wantBody: []string{`value="printer2"`, `value="192.168.1.30"`},
			notBody:  []string{`<details class="add" open>`}, // in printer's editor, not the add form
		},
		{
			name:     "dns_settings",
			path:     "/settings",
			form:     url.Values{"domain": {"lan.test"}, "upstreams": {"9.9.9.9"}},
			wantBody: []string{`value="lan.test"`, `value="9.9.9.9"`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWithPrinter(t)
			before := savedForms(web)

			_, resp, body := web.expireAndSignIn(test.path, test.form)
			require.Equal(t, http.StatusOK, resp.StatusCode, body)
			assert.Equal(t, "/login", resp.Request.URL.Path, "the form is the login's answer, not a redirect")
			assert.Contains(t, body, resumeNotice)

			for _, want := range test.wantBody {
				assert.Contains(t, body, want)
			}

			for _, notWant := range test.notBody {
				assert.NotContains(t, body, notWant)
			}

			assert.Equal(t, before, savedForms(web), "nothing is saved until the admin saves again")
		})
	}
}

func TestWebResumeAction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		form     url.Values
		wantPath string
	}{
		{
			name:     "delete_device",
			path:     "/devices/printer/delete",
			wantPath: "/",
		},
		{
			name:     "change_password",
			path:     "/settings/password",
			form:     url.Values{"current": {"old secret pass"}, "password": {"new secret pass"}, "confirm": {"new secret pass"}},
			wantPath: "/settings",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWithPrinter(t)
			before := savedForms(web)

			loginPage, resp, body := web.expireAndSignIn(test.path, test.form)
			assert.NotContains(t, loginPage, "secret", "the login page carries no password")

			require.Equal(t, http.StatusOK, resp.StatusCode, body)
			assert.Equal(t, test.wantPath, resp.Request.URL.Path, "the admin lands on the page and clicks again")
			assert.Equal(t, before, savedForms(web), "the action isn't replayed")
		})
	}
}

func TestWebLoginReturnsToPage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		next     string
		wantPath string
	}{
		{
			name:     "settings",
			next:     "/settings",
			wantPath: "/settings",
		},
		{
			name:     "devices",
			next:     "/",
			wantPath: "/",
		},
		{
			name:     "other_host",
			next:     "//evil.example/settings",
			wantPath: "/",
		},
		{
			name:     "absolute_url",
			next:     "https://evil.example/",
			wantPath: "/",
		},
		{
			name:     "icon",
			next:     "/icons/abc.png",
			wantPath: "/",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()
			web.ui.sess.Clear()

			resp, body := web.get("/login?next=" + url.QueryEscape(test.next))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			resp, body = web.post("/login", withLogin(web, hiddenFields(t, body)))
			require.Equal(t, http.StatusOK, resp.StatusCode, body)
			assert.Equal(t, test.wantPath, resp.Request.URL.Path)
		})
	}
}

func TestWebExpiredPageRedirect(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()
	web.ui.sess.Clear()

	resp, body := web.get("/settings")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/login", resp.Request.URL.Path)
	assert.Equal(t, "/settings", resp.Request.URL.Query().Get("next"))
	assert.Contains(t, body, "your session ended")
}

func TestWebSessionPing(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, _ := web.get("/session")
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)

	_, body := web.get("/")
	assert.Contains(t, body, `data-idle="1800"`, "app.js needs the idle timeout to warn before it")

	web.ui.sess.Clear()

	resp, _ = web.get("/session")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestReturnTo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		path         string
		wantPage     string
		wantKeepForm bool
	}{
		{
			name:         "add_device",
			path:         "/devices",
			wantPage:     "/",
			wantKeepForm: true,
		},
		{
			name:         "edit_device",
			path:         "/devices/moonraker.k1c",
			wantPage:     "/",
			wantKeepForm: true,
		},
		{
			name:     "delete_device",
			path:     "/devices/printer/delete",
			wantPage: "/",
		},
		{
			name:         "dns_settings",
			path:         "/settings",
			wantPage:     "/settings",
			wantKeepForm: true,
		},
		{
			name:     "password",
			path:     "/settings/password",
			wantPage: "/settings",
		},
		{
			name:     "devices_page",
			path:     "/",
			wantPage: "/",
		},
		{
			name:     "other_host",
			path:     "//evil.example/",
			wantPage: "/",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			page, keepForm := returnTo(test.path)
			assert.Equal(t, test.wantPage, page)
			assert.Equal(t, test.wantKeepForm, keepForm)
		})
	}
}

func TestWebLoginAfterLogout(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	_, body := web.get("/login")
	assert.NotContains(t, body, "your session ended", "the session is still valid")

	resp, body := web.post("/logout", nil)
	require.Equal(t, "/login", resp.Request.URL.Path)
	assert.NotContains(t, body, "your session ended", "logging out isn't a session that ended")
}

// startWithPrinter starts the web UI signed in, with one device called printer.
func startWithPrinter(t *testing.T) *webClient {
	t.Helper()

	web := startWeb(t)
	web.setupAdmin()

	resp, _ := web.post("/devices", url.Values{"name": {"printer"}, "target": {"192.168.1.20"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	return web
}

// savedForms is the state the device and settings forms change, so not the login's TOTP step.
func savedForms(web *webClient) store.State {
	web.t.Helper()

	state := web.ui.store.Snapshot()
	state.Admin.LastTOTPStep = 0

	return state
}

// expireAndSignIn ends the session, posts form to path, and signs in again from the login page
// that answers. It returns that login page, then the response to the login.
func (web *webClient) expireAndSignIn(path string, form url.Values) (string, *http.Response, string) {
	web.t.Helper()

	web.ui.sess.Clear()

	resp, loginPage := web.post(path, form)
	require.Equal(web.t, http.StatusUnauthorized, resp.StatusCode)
	assert.Contains(web.t, loginPage, `action="/login"`)
	assert.Contains(web.t, loginPage, "your session ended")

	resp, body := web.post("/login", withLogin(web, hiddenFields(web.t, loginPage)))

	return loginPage, resp, body
}

// hiddenFields returns the hidden inputs of the page's forms.
func hiddenFields(t *testing.T, body string) url.Values {
	t.Helper()

	doc, err := html.Parse(strings.NewReader(body))
	require.NoError(t, err)

	fields := url.Values{}

	for node := range doc.Descendants() {
		if node.Type == html.ElementNode && node.Data == "input" && attr(node, "type") == "hidden" {
			fields.Add(attr(node, "name"), attr(node, "value"))
		}
	}

	return fields
}

// withLogin adds the next login's credentials to fields.
func withLogin(web *webClient, fields url.Values) url.Values {
	web.t.Helper()

	fields.Set("password", testPassword)
	fields.Set("code", mustCode(web.t, web.secret, web.setupAt.Add(totpStep)))

	return fields
}
