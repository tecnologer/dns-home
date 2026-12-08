package web

import (
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestWebSetupCustom(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		provider  string
		custom    string
		wantList  []string
		wantShown string
	}{
		{
			name:      "quad9",
			provider:  "quad9",
			custom:    "203.0.113.1", // ignored: a preset is marked
			wantList:  []string{"9.9.9.9:53", "149.112.112.112:53"},
			wantShown: "Quad9: 9.9.9.9, 149.112.112.112",
		},
		{
			name:      "adguard",
			provider:  "adguard",
			wantList:  []string{"94.140.14.14:53", "94.140.15.15:53"},
			wantShown: "AdGuard: 94.140.14.14, 94.140.15.15",
		},
		{
			name:      "custom",
			provider:  "custom",
			custom:    "203.0.113.1, 203.0.113.2:5353",
			wantList:  []string{"203.0.113.1:53", "203.0.113.2:5353"},
			wantShown: "Custom: 203.0.113.1, 203.0.113.2:5353",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			resp, _ := web.post("/setup/domain", url.Values{"domain": {"lan"}})
			require.Equal(t, "/setup/upstreams", resp.Request.URL.Path)

			resp, body := web.post("/setup/upstreams", withQuery(resp, url.Values{
				"provider": {test.provider}, "custom_upstreams": {test.custom},
			}))
			require.Equal(t, "/setup/review", resp.Request.URL.Path)
			assert.Contains(t, body, test.wantShown)
			assert.Contains(t, body, "Devices answer as NAME.lan")

			web.assertNothingSaved()

			resp, body = web.post("/setup/review", resp.Request.URL.Query())
			assert.Equal(t, "/setup/device", resp.Request.URL.Path)
			assert.Contains(t, body, "Settings saved.")

			state := web.ui.store.Snapshot()
			assert.Equal(t, "lan", state.Domain)
			assert.Equal(t, test.wantList, state.Upstreams)
		})
	}
}

func TestWebSetupCustomRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		path      string
		form      url.Values
		wantError string
		wantKept  string
	}{
		{
			name:      "invalid_domain",
			path:      "/setup/domain",
			form:      url.Values{"domain": {"bad_domain!"}},
			wantError: "Invalid domain label",
			wantKept:  `value="bad_domain!"`,
		},
		{
			name:      "custom_empty",
			path:      "/setup/upstreams",
			form:      url.Values{"domain": {"lan"}, "provider": {"custom"}, "custom_upstreams": {"  "}},
			wantError: "Enter at least one server address, or pick a provider.",
		},
		{
			name:      "custom_invalid",
			path:      "/setup/upstreams",
			form:      url.Values{"domain": {"lan"}, "provider": {"custom"}, "custom_upstreams": {"dns.google"}},
			wantError: "must be an IP address",
			wantKept:  `value="dns.google"`,
		},
		{
			name:      "unknown_provider",
			path:      "/setup/upstreams",
			form:      url.Values{"domain": {"lan"}, "provider": {"evil"}},
			wantError: "Pick a provider.",
		},
		{
			name:      "tampered_review",
			path:      "/setup/review",
			form:      url.Values{"domain": {"bad!"}, "provider": {"quad9"}},
			wantError: "Invalid domain label",
			wantKept:  `aria-label="Change local domain"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			resp, body := web.post(test.path, test.form)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantError)
			assert.Contains(t, body, test.wantKept)
			assert.Equal(t, test.path != "/setup/review", strings.Contains(body, `aria-invalid="true"`),
				"a step marks its field; Review has none")
			web.assertNothingSaved()
		})
	}
}

func TestWebSetupUseRecommended(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	resp, _ := web.post("/setup/domain", url.Values{"domain": {"lan"}, "use": {"recommended"}})
	assert.Equal(t, store.DefaultDomain, resp.Request.URL.Query().Get("domain"))

	resp, body := web.post("/setup/upstreams", withQuery(resp, url.Values{
		"provider": {"google"}, "use": {"recommended"},
	}))
	assert.Equal(t, "/setup/review", resp.Request.URL.Path)
	assert.Contains(t, body, "Quad9: 9.9.9.9, 149.112.112.112")
}

func TestWebSetupReviewFlow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		form     url.Values // nil: GET path
		wantPath string
		wantKeep url.Values // query values the landing page must carry
	}{
		{
			name:     "edit_domain_returns_to_review",
			path:     "/setup/domain",
			form:     url.Values{"domain": {"lab"}, "provider": {"google"}, "return": {"review"}},
			wantPath: "/setup/review",
			wantKeep: url.Values{"domain": {"lab"}, "provider": {"google"}},
		},
		{
			name:     "bad_return_ignored",
			path:     "/setup/domain",
			form:     url.Values{"domain": {"lab"}, "return": {"evil"}},
			wantPath: "/setup/upstreams",
		},
		{
			name:     "review_without_values",
			path:     "/setup/review",
			wantPath: "/setup/domain",
		},
		{
			name:     "provider_without_domain",
			path:     "/setup/upstreams?domain=bad!",
			wantPath: "/setup/domain",
		},
		{
			name:     "review_without_provider",
			path:     "/setup/review?domain=lan",
			wantPath: "/setup/upstreams",
			wantKeep: url.Values{"domain": {"lan"}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			var resp *http.Response
			if test.form == nil {
				resp, _ = web.get(test.path)
			} else {
				resp, _ = web.post(test.path, test.form)
			}

			assert.Equal(t, test.wantPath, resp.Request.URL.Path)

			for key := range test.wantKeep {
				assert.Equal(t, test.wantKeep.Get(key), resp.Request.URL.Query().Get(key), key)
			}
		})
	}
}

func TestWebSetupReviewWarnsAboutDomain(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	_, body := web.get("/setup/review?domain=local&provider=quad9")
	assert.Contains(t, body, "Heads up: .local is used by Apple devices")
	assert.Contains(t, body, `href="/setup/domain?domain=local&amp;provider=quad9&amp;return=review"`)
}

func TestWebSetupFooter(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	for _, path := range []string{"/setup/domain", "/setup/upstreams?domain=lan", "/setup/review?domain=lan&provider=quad9"} {
		_, body := web.get(path)
		assert.Regexp(t, `<p class="setup-footer"><a href="[^"]+">Back</a>\s*<a href="/setup/skip">Skip setup</a></p>`, body, path)
	}
}

func TestWebSetupUpstreamLabels(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	_, body := web.get("/setup/upstreams?domain=home.arpa")
	for _, want := range []string{
		"Quad9: 9.9.9.9, 149.112.112.112 (default)",
		"Google: 8.8.8.8, 8.8.4.4",
		"Cloudflare: 1.1.1.1, 1.0.0.1",
		"AdGuard: 94.140.14.14, 94.140.15.15",
		"Blocks known malicious sites (malware, phishing).",
		"No filtering: answers every name as it is.",
		`value="quad9" checked`,
	} {
		assert.Contains(t, body, want)
	}
}

// withQuery returns form plus every value in the query of the page resp landed on: what a
// form's hidden fields carry forward.
func withQuery(resp *http.Response, form url.Values) url.Values {
	merged := resp.Request.URL.Query()
	maps.Copy(merged, form)

	return merged
}

// assertNothingSaved checks that the DNS settings are still the defaults.
func (web *webClient) assertNothingSaved() {
	web.t.Helper()

	state := web.ui.store.Snapshot()
	assert.Equal(web.t, store.DefaultDomain, state.Domain, "nothing is saved before Save settings")
	assert.Equal(web.t, store.DefaultUpstreams(), state.Upstreams)
}
