package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/resolver"
)

const presetsSpeed = "quad9.43,google.31,cloudflare.99,adguard.x"

func TestWebSetupSpeedTest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		form      url.Values
		wantAddrs int
		wantSpeed string
		wantBody  []string
	}{
		{
			name:      "presets_only",
			form:      url.Values{"provider": {"quad9"}},
			wantAddrs: 8,
			wantSpeed: presetsSpeed,
			wantBody:  []string{`<code>31 ms</code> <span class="pill on">Fastest</span>`, "No response", `value="quad9" checked`},
		},
		{
			name:      "custom_marked_valid",
			form:      url.Values{"provider": {"custom"}, "custom_upstreams": {"203.0.113.1"}},
			wantAddrs: 9,
			wantSpeed: presetsSpeed + ",custom.40",
			wantBody:  []string{`value="custom" checked`, `value="203.0.113.1"`},
		},
		{
			name:      "custom_invalid",
			form:      url.Values{"provider": {"custom"}, "custom_upstreams": {"dns.google"}},
			wantAddrs: 8,
			wantSpeed: presetsSpeed,
			wantBody:  []string{`value="dns.google"`},
		},
		{
			name: "custom_over_cap_says_why",
			form: url.Values{"provider": {"custom"}, "custom_upstreams": {
				"203.0.113.1, 203.0.113.2, 203.0.113.3, 203.0.113.4, 203.0.113.5",
			}},
			wantAddrs: 8,
			wantSpeed: presetsSpeed,
			wantBody:  []string{"Custom wasn&#39;t tested: use at most 4 upstream servers, got 5"},
		},
		{
			name:      "selection_unchanged",
			form:      url.Values{"provider": {"adguard"}},
			wantAddrs: 8,
			wantSpeed: presetsSpeed,
			wantBody:  []string{`value="adguard" checked`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			body := web.testSpeed(test.form, test.wantAddrs, test.wantSpeed)
			assertBody(t, body, append(test.wantBody, "Measured from this server just now"), []string{"alert error"})
		})
	}
}

func TestWebSetupSpeedTestKeepsReturn(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	resp, body := web.post("/setup/upstreams/test", url.Values{"domain": {"lan"}, "provider": {"quad9"}, "return": {"review"}})
	assert.Equal(t, "review", resp.Request.URL.Query().Get("return"))
	assert.Contains(t, body, `name="return" value="review"`)
}

func TestWebSetupSpeedTestRateLimit(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	form := url.Values{"domain": {"lan"}, "provider": {"quad9"}}
	first, _ := web.post("/setup/upstreams/test", form)
	second, _ := web.post("/setup/upstreams/test", form)
	web.get(second.Request.URL.RequestURI()) // a reload measures nothing either

	assert.Len(t, web.measured.all(), 1)
	assert.Equal(t, first.Request.URL.Query(), second.Request.URL.Query(), "the same test, with its time")
}

func TestWebSetupSpeedTestNewCustomIsTested(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	web.post("/setup/upstreams/test", url.Values{"domain": {"lan"}, "provider": {"quad9"}})
	resp, _ := web.post("/setup/upstreams/test", url.Values{
		"domain": {"lan"}, "provider": {"custom"}, "custom_upstreams": {"203.0.113.1"},
	})

	assert.Len(t, web.measured.all(), 2, "a custom server the last test didn't cover is measured")
	assert.Equal(t, presetsSpeed+",custom.40", resp.Request.URL.Query().Get("speed"))
}

func TestWebSetupSpeedTestGuards(t *testing.T) {
	t.Parallel()

	form := url.Values{"domain": {"lan"}, "provider": {"quad9"}}

	t.Run("no_session", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.createAdmin()
		web.post("/logout", nil)

		resp, body := web.post("/setup/upstreams/test", form)
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		assert.Contains(t, body, `action="/login"`)
		assert.Empty(t, web.measured.all())
	})

	t.Run("finished", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.setupAdmin()

		resp, _ := web.post("/setup/upstreams/test", form)
		assert.Equal(t, "/", resp.Request.URL.Path)
		assert.Empty(t, web.measured.all())
	})

	t.Run("public_address", func(t *testing.T) {
		t.Parallel()

		web := startWeb(t)
		web.createAdmin()

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/setup/upstreams/test", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "203.0.113.9:4000"
		req.AddCookie(web.sessionCookie())

		rec := httptest.NewRecorder()
		web.ui.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Empty(t, web.measured.all())
	})
}

func TestWebSetupSpeedShown(t *testing.T) {
	t.Parallel()

	now := time.Now()

	tests := []struct {
		name     string
		speed    string
		at       time.Time
		want     []string
		wantNone []string
	}{
		{
			name:  "none_answered",
			speed: "quad9.x,google.x,cloudflare.x,adguard.x",
			at:    now,
			want:  []string{"None of the providers answered. Check that this server is connected to the internet, then try again."},
		},
		{
			name:  "partial",
			speed: "quad9.43~,google.31",
			at:    now,
			want:  []string{"<code>43 ms</code>", "Some lookups didn&#39;t answer."},
		},
		{
			name:  "older",
			speed: presetsSpeed,
			at:    now.Add(-2 * time.Minute),
			want:  []string{"Measured from this server 2 min ago"},
		},
		{
			name:     "stale_hidden",
			speed:    presetsSpeed,
			at:       now.Add(-6 * time.Minute),
			wantNone: []string{"Measured from this server", "Fastest"},
		},
		{
			name:     "garbage_hidden",
			speed:    "evil.1,quad9.-5,google.abc,<script>",
			at:       now,
			wantNone: []string{"Measured from this server", " ms</code>", "&lt;script"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			query := url.Values{"domain": {"lan"}, "provider": {"quad9"}, "speed": {test.speed}, "at": {strconv.FormatInt(test.at.Unix(), 10)}}
			resp, body := web.get("/setup/upstreams?" + query.Encode())
			assert.Equal(t, http.StatusOK, resp.StatusCode)

			assertBody(t, body, test.want, test.wantNone)
		})
	}
}

func TestProviderMedian(t *testing.T) {
	t.Parallel()

	milli := time.Millisecond

	tests := []struct {
		name    string
		samples [][]time.Duration
		want    time.Duration
		wantOK  bool
	}{
		{
			name:    "odd",
			samples: [][]time.Duration{{30 * milli, 10 * milli, 20 * milli}},
			want:    20 * milli,
			wantOK:  true,
		},
		{
			name:    "even",
			samples: [][]time.Duration{{10 * milli, 40 * milli, 20 * milli, 30 * milli}},
			want:    25 * milli,
			wantOK:  true,
		},
		{
			name:    "two_addresses_merged",
			samples: [][]time.Duration{{10 * milli}, {50 * milli, 60 * milli}},
			want:    50 * milli,
			wantOK:  true,
		},
		{
			name:    "no_samples",
			samples: [][]time.Duration{nil, {}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, ok := providerMedian(test.samples...)
			assert.Equal(t, test.wantOK, ok)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestParseSpeed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want map[string]speedResult
	}{
		{
			name: "valid",
			raw:  "quad9.43,google.31,custom.40~",
			want: map[string]speedResult{
				"quad9":  {Millis: 43, Answered: true},
				"google": {Millis: 31, Answered: true, Fastest: true},
				"custom": {Millis: 40, Answered: true, Partial: true},
			},
		},
		{
			name: "no_response",
			raw:  "quad9.43,adguard.x",
			want: map[string]speedResult{"quad9": {Millis: 43, Answered: true, Fastest: true}, "adguard": {}},
		},
		{
			name: "unknown_id_ignored",
			raw:  "evil.1,quad9.43",
			want: map[string]speedResult{"quad9": {Millis: 43, Answered: true, Fastest: true}},
		},
		{
			name: "out_of_range_ignored",
			raw:  "quad9.10000,google.-1,cloudflare.9999",
			want: map[string]speedResult{"cloudflare": {Millis: 9999, Answered: true, Fastest: true}},
		},
		{
			name: "garbage_ignored",
			raw:  "quad9,google.,.5,cloudflare.1.2,adguard.x~,,quad9.4~4",
			want: map[string]speedResult{},
		},
		{
			name: "fastest_tie",
			raw:  "quad9.31,google.31,cloudflare.40",
			want: map[string]speedResult{
				"quad9":      {Millis: 31, Answered: true, Fastest: true},
				"google":     {Millis: 31, Answered: true, Fastest: true},
				"cloudflare": {Millis: 40, Answered: true},
			},
		},
		{
			name: "all_no_response",
			raw:  "quad9.x,google.x",
			want: map[string]speedResult{"quad9": {}, "google": {}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, parseSpeed(test.raw))
		})
	}
}

func TestSpeedTestRun(t *testing.T) {
	t.Parallel()

	var (
		speed speedTest
		calls int
	)

	measure := func(context.Context) string {
		calls++

		return "quad9." + strconv.Itoa(calls)
	}

	start := time.Now()
	first, firstAt := speed.run(t.Context(), start, "", measure)
	again, againAt := speed.run(t.Context(), start.Add(speedEvery-time.Second), "", measure)
	other, otherAt := speed.run(t.Context(), start.Add(speedEvery-time.Second), "203.0.113.1:53", measure)
	later, laterAt := speed.run(t.Context(), otherAt.Add(speedEvery), "203.0.113.1:53", measure)

	assert.Equal(t, "quad9.1", first)
	assert.Equal(t, first, again, "within 15 s: the last test")
	assert.Equal(t, firstAt, againAt)
	assert.Equal(t, "quad9.2", other, "other servers: a new test")
	assert.Equal(t, "quad9.3", later, "after 15 s: a new test")
	assert.Equal(t, otherAt.Add(speedEvery), laterAt)
}

func TestSpeedAge(t *testing.T) {
	t.Parallel()

	now := time.Now()

	tests := []struct {
		name   string
		at     string
		want   string
		wantOK bool
	}{
		{
			name:   "just_now",
			at:     strconv.FormatInt(now.Unix(), 10),
			want:   "just now",
			wantOK: true,
		},
		{
			name:   "seconds",
			at:     strconv.FormatInt(now.Add(-40*time.Second).Unix(), 10),
			want:   "40 s ago",
			wantOK: true,
		},
		{
			name:   "minutes",
			at:     strconv.FormatInt(now.Add(-150*time.Second).Unix(), 10),
			want:   "2 min ago",
			wantOK: true,
		},
		{
			name: "too_old",
			at:   strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10),
		},
		{
			name: "future",
			at:   strconv.FormatInt(now.Add(time.Hour).Unix(), 10),
		},
		{
			name: "garbage",
			at:   "soon",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, ok := speedAge(now, test.at)
			assert.Equal(t, test.wantOK, ok)
			assert.Equal(t, test.want, got)
		})
	}
}

// testSpeed presses Test speed with form and checks it measured wantAddrs addresses and
// landed on the step with wantSpeed. It returns the page.
func (web *webClient) testSpeed(form url.Values, wantAddrs int, wantSpeed string) string {
	web.t.Helper()

	form.Set("domain", "lan")
	resp, body := web.post("/setup/upstreams/test", form)
	require.Equal(web.t, http.StatusOK, resp.StatusCode)
	assert.Equal(web.t, "/setup/upstreams", resp.Request.URL.Path)
	assert.Equal(web.t, wantSpeed, resp.Request.URL.Query().Get("speed"))

	calls := web.measured.all()
	require.Len(web.t, calls, 1)
	assert.Len(web.t, calls[0], wantAddrs)

	return body
}

func assertBody(t *testing.T, body string, want, notWant []string) {
	t.Helper()

	for _, text := range want {
		assert.Contains(t, body, text)
	}

	for _, text := range notWant {
		assert.NotContains(t, body, text)
	}
}

// fakeMeasure stands in for resolver.Measure: fixed times per provider, AdGuard silent,
// any other address 40 ms. It records every call.
type fakeMeasure struct {
	mu    sync.Mutex
	calls [][]string
}

func (fake *fakeMeasure) measure(_ context.Context, addrs []string) map[string][]time.Duration {
	fake.mu.Lock()
	fake.calls = append(fake.calls, addrs)
	fake.mu.Unlock()

	millis := map[string]int{
		"9.9.9.9:53": 43, "149.112.112.112:53": 43, "8.8.8.8:53": 31, "8.8.4.4:53": 31,
		"1.1.1.1:53": 99, "1.0.0.1:53": 99, "94.140.14.14:53": 0, "94.140.15.15:53": 0,
	}

	samples := map[string][]time.Duration{}

	for _, addr := range addrs {
		took, known := millis[addr]
		if !known {
			took = 40
		}

		if took == 0 { // silent
			continue
		}

		for range resolver.LookupsPerAddr {
			samples[addr] = append(samples[addr], time.Duration(took)*time.Millisecond)
		}
	}

	return samples
}

func (fake *fakeMeasure) all() [][]string {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	return fake.calls
}
