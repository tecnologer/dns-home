package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/auth"
	"github.com/tecnologer/dns-home/internal/discover"
	"github.com/tecnologer/dns-home/internal/resolver"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	testPassword = "a long enough password"
	totpStep     = 30 * time.Second
)

var (
	secretRe  = regexp.MustCompile(`name="secret" value="([A-Z2-7]+)"`)
	uploadSrc = regexp.MustCompile(`/icons/([0-9a-f]{32}\.png)`)
)

// webClient is a cookie-keeping HTTPS client for one test server.
type webClient struct {
	t        *testing.T
	base     string
	client   *http.Client
	ui       *Web
	secret   string       // the admin's TOTP secret, once created
	setupAt  time.Time    // the instant whose code created the admin
	measured *fakeMeasure // what Test speed asked to measure
}

func TestWebSetupRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		password string
		confirm  string
		badCode  bool
		wantBody string
	}{
		{
			name:     "short_password",
			password: "short",
			confirm:  "short",
			wantBody: "Use at least 12 characters for the password.",
		},
		{
			name:     "passwords_differ",
			password: testPassword,
			confirm:  testPassword + "x",
			wantBody: "The two passwords don&#39;t match.",
		},
		{
			name:     "wrong_code",
			password: testPassword,
			confirm:  testPassword,
			badCode:  true,
			wantBody: "That code didn&#39;t work.",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)

			resp, _ := web.get("/")
			require.Equal(t, "/setup", resp.Request.URL.Path, "no admin yet: must land on setup")

			_, body := web.post("/setup/language", url.Values{"language": {"en"}})
			secret := setupSecret(t, body)

			code := mustCode(t, secret, time.Now())
			if test.badCode {
				code = "000000"
			}

			resp, body = web.post("/setup", url.Values{
				"password": {test.password},
				"confirm":  {test.confirm},
				"secret":   {secret},
				"code":     {code},
			})
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantBody)
			assert.Contains(t, body, "For your security, enter the password again.")
			assert.NotContains(t, body, `value="`+test.password+`"`, "passwords never go back to the browser")
			assert.Contains(t, body, "Step 1 of 4: Account")
		})
	}
}

func TestWebDevicesRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		form     url.Values
		wantBody string
		wantKept []string // submitted values the form must show again
		wantAdd  bool     // shown again on the add page, not in the device list
	}{
		{
			name:     "duplicate_name",
			path:     "/devices",
			form:     url.Values{"name": {"laptop"}, "target": {"192.168.1.5"}},
			wantBody: "a device called &#34;laptop&#34; already exists",
			wantKept: []string{`value="laptop"`, `value="192.168.1.5"`},
			wantAdd:  true,
		},
		{
			name:     "invalid_target",
			path:     "/devices",
			form:     url.Values{"name": {"tv.home"}, "target": {"nope"}, "svc_name": {"tv"}, "svc_port": {"8080"}},
			wantBody: "target must be an IP address or a MAC address",
			wantKept: []string{`value="tv.home"`, `value="nope"`, `value="tv"`, `value="8080"`},
			wantAdd:  true,
		},
		{
			name:     "edit_invalid_target",
			path:     "/devices/laptop",
			form:     url.Values{"name": {"laptop2"}, "target": {"bad"}},
			wantBody: "target must be an IP address or a MAC address",
			wantKept: []string{`value="laptop2"`, `value="bad"`},
		},
		{
			name:     "edit_missing_device",
			path:     "/devices/ghost",
			form:     url.Values{"name": {"ghost"}, "target": {"192.168.1.5"}},
			wantBody: "device &#34;ghost&#34; no longer exists",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()
			web.post("/devices", url.Values{"name": {"laptop"}, "target": {"aa:bb:cc:dd:ee:ff"}})

			resp, body := web.post(test.path, test.form)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantBody)
			assert.Equal(t, test.wantAdd, strings.Contains(body, addHeading))

			for _, kept := range test.wantKept {
				assert.Contains(t, body, kept)
			}
		})
	}
}

func TestWebDeviceServicesRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		form     url.Values
		wantBody string
	}{
		{
			name:     "service_without_port_kept",
			form:     url.Values{"name": {"k1c"}, "target": {"192.168.1.40"}, "svc_name": {"moonraker"}, "svc_port": {""}},
			wantBody: `value="moonraker"`,
		},
		{
			name:     "service_port_out_of_range",
			form:     url.Values{"name": {"k1c"}, "target": {"192.168.1.40"}, "svc_name": {"moonraker"}, "svc_port": {"70000"}},
			wantBody: "service moonraker: ",
		},
		{
			name:     "service_named_like_device",
			form:     url.Values{"name": {"k1c"}, "target": {"192.168.1.40"}, "services": {"web 80"}},
			wantBody: "service &#34;web&#34; has the same name as the device &#34;web.k1c&#34;",
		},
		{
			name:     "device_named_like_service",
			form:     url.Values{"name": {"admin.laptop"}, "target": {"192.168.1.40"}},
			wantBody: "&#34;admin.laptop&#34; is already a service of &#34;laptop&#34;",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()
			web.post("/devices", url.Values{"name": {"laptop"}, "target": {"192.168.1.30"}, "services": {"admin 8443"}})
			web.post("/devices", url.Values{"name": {"web.k1c"}, "target": {"192.168.1.41"}})

			resp, body := web.post("/devices", test.form)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantBody)
		})
	}
}

func TestServicesText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		legacy  string
		rows    []appRow
		want    string
		wantErr string
	}{
		{
			name:   "rows_after_legacy_lines",
			legacy: "admin 8443",
			rows: []appRow{
				{Name: "moonraker", Port: "7125"},
				{Name: "ssh", Port: "22", Protocol: "ssh"},
			},
			want: "admin 8443\nmoonraker 7125\nssh 22 ssh",
		},
		{
			name:    "protocol_with_newline",
			rows:    []appRow{{Name: "ssh", Port: "22", Protocol: "ssh\nevil 1"}},
			wantErr: `service "ssh" has an invalid protocol`,
		},
		{
			name: "missing_port",
			rows: []appRow{
				{Name: "moonraker"},
			},
			wantErr: `service "moonraker" needs a port`,
		},
		{
			name: "missing_name",
			rows: []appRow{
				{Port: "7125"},
			},
			wantErr: "the service on port 7125 needs a name",
		},
		{
			name: "name_with_space",
			rows: []appRow{
				{Name: "moon raker", Port: "7125"},
			},
			wantErr: `service name "moon raker" must be letters, digits or hyphens`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := servicesText(test.legacy, test.rows)
			if test.wantErr != "" {
				require.EqualError(t, err, test.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestDeviceRowText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		row  deviceRow
		want string
	}{
		{
			name: "fixed_ip_without_services",
			row:  deviceRow{Path: "nas", SavedTarget: "192.168.1.5", Resolved: "192.168.1.5"},
			want: "Name: nas (nas.home.arpa)\nIP: 192.168.1.5\n",
		},
		{
			name: "online_mac_with_services",
			row: deviceRow{
				Path: "k1c", SavedTarget: "aa:bb:cc:dd:ee:ff", Resolved: "192.168.1.20", IsMAC: true,
				Apps: []appRow{
					{Name: "moonraker", Port: "7125", Host: "moonraker.k1c.home.arpa"},
					{Name: "panel", Port: "8443", Host: "panel.k1c.home.arpa", Protocol: store.ProtoHTTPS},
					{Name: "ssh", Port: "22", Host: "ssh.k1c.home.arpa", Protocol: "ssh"},
				},
			},
			want: "Name: k1c (k1c.home.arpa)\n" +
				"MAC/IP: aa:bb:cc:dd:ee:ff / 192.168.1.20\n" +
				"Services:\n" +
				"   - HTTP >> moonraker:7125 (http://moonraker.k1c.home.arpa)\n" +
				"   - HTTPS >> panel:8443 (https://panel.k1c.home.arpa:8443)\n" +
				"   - SSH >> ssh:22 (ssh.k1c.home.arpa:22)\n",
		},
		{
			name: "offline_mac",
			row:  deviceRow{Path: "phone", SavedTarget: "aa:bb:cc:dd:ee:01", IsMAC: true},
			want: "Name: phone (phone.home.arpa)\nMAC: aa:bb:cc:dd:ee:01 (offline)\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, test.row.Text("home.arpa"))
		})
	}
}

func TestAppRowURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		app  appRow
		want string
	}{
		{
			name: "http",
			app:  appRow{Host: "fluidd.k1c.home.arpa", Port: "4408"},
			want: "http://fluidd.k1c.home.arpa",
		},
		{
			name: "https_with_tls_proxy",
			app:  appRow{Host: "dns.host.home", Port: "8443", Protocol: store.ProtoHTTPS, tlsProxy: true},
			want: "https://dns.host.home",
		},
		{
			name: "https_without_tls_proxy",
			app:  appRow{Host: "dns.host.home", Port: "8443", Protocol: store.ProtoHTTPS},
			want: "https://dns.host.home:8443",
		},
		{
			name: "other_has_no_link",
			app:  appRow{Host: "ssh.k1c.home.arpa", Port: "22", Protocol: "ssh", tlsProxy: true},
			want: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, test.app.URL())
		})
	}
}

func TestWebDevicesTLSProxy(t *testing.T) {
	t.Parallel()

	web := startWebWith(t, true, nil, "")
	web.setupAdmin()

	resp, body := web.post("/devices", url.Values{
		"name": {"host"}, "target": {"127.0.0.1"},
		"svc_name": {"dns"}, "svc_port": {"8443"}, "svc_kind": {"https"},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, `href="https://dns.host.home.arpa"`)
	assert.Contains(t, body, "HTTP and HTTPS services open without a port")
}

func TestWebDevicesSelf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		lanIP    string // this server's address, as cert.LANIP finds it
		target   string
		wantSelf bool
	}{
		{
			name:     "this_server",
			lanIP:    "192.168.1.20",
			target:   "192.168.1.20",
			wantSelf: true,
		},
		{
			name:   "other_device",
			lanIP:  "192.168.1.20",
			target: "192.168.1.21",
		},
		{
			name:   "no_lan_address",
			lanIP:  "",
			target: "192.168.1.20",
		},
		{
			name:   "offline_mac",
			lanIP:  "192.168.1.20",
			target: "aa:bb:cc:dd:ee:ff",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.ui.lanIP = func(context.Context) string { return test.lanIP }
			web.setupAdmin()

			resp, body := web.post("/devices", url.Values{"name": {"box"}, "target": {test.target}})
			require.Equal(t, http.StatusOK, resp.StatusCode, body)

			if test.wantSelf {
				assert.Contains(t, body, `<span class="pill self"`)
			} else {
				assert.NotContains(t, body, `pill self`)
			}
		})
	}
}

func TestWebDevicesLifecycle(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, body := web.post("/devices", url.Values{"name": {"Laptop"}, "target": {"AA-BB-CC-DD-EE-FF"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, `value="aa:bb:cc:dd:ee:ff"`)

	upPort, downPort := listeningPort(t), closedPort(t)

	resp, body = web.post("/devices/laptop", url.Values{
		"name": {"laptop"}, "target": {"127.0.0.1"},
		"svc_name": {"fluidd", "ssh", "panel", ""},
		"svc_port": {upPort, downPort, downPort, ""},
		"svc_kind": {"", "ssh", "https", ""},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, `value="127.0.0.1"`)
	assert.Contains(t, body, `name="svc_name" value="fluidd"`)
	assert.Contains(t, body, `name="svc_port" value="`+upPort+`"`)
	assert.Contains(t, body, `href="http://fluidd.laptop.home.arpa"`)
	assert.Contains(t, body, "<code>127.0.0.1:"+upPort+"</code> <span class=\"pill on\">Up</span>")
	// A direct service gets no proxy link, keeps its type, and shows Down when its port is closed.
	assert.NotContains(t, body, `href="http://ssh.laptop.home.arpa"`)
	assert.Contains(t, body, "<code>ssh.laptop.home.arpa:"+downPort+"</code>")
	assert.Contains(t, body, `<option value="ssh" selected>SSH</option>`)
	// An HTTPS service skips the proxy too, but the browser can still open it on its port.
	assert.Contains(t, body, `href="https://panel.laptop.home.arpa:`+downPort+`"`)
	assert.Contains(t, body, "data-copy=\"Name: laptop (laptop.home.arpa)\nIP: 127.0.0.1\nServices:\n   - HTTP &gt;&gt; fluidd:"+upPort)
	assert.Contains(t, body, "<code>127.0.0.1:"+downPort+"</code> <span class=\"pill off\"")
	assert.Contains(t, body, `<form id="refresh-laptop" method="post" action="/devices/laptop/refresh" hidden></form>`)

	resp, body = web.post("/devices/laptop/refresh", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, "refresh redirects back to the devices page")
	assert.Contains(t, body, "<code>127.0.0.1:"+upPort+"</code> <span class=\"pill on\">Up</span>")

	resp, _ = web.post("/devices/nobody/refresh", nil)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	// Enter submits a form through its first submit button, so delete must
	// live in its own form, not as a formaction inside the edit form.
	assert.NotContains(t, body, "formaction")
	assert.Contains(t, body, `<form id="delete-laptop" method="post" action="/devices/laptop/delete"`)

	resp, body = web.post("/devices/laptop/delete", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "No devices yet")
}

func TestWebDeviceIconRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		fields   map[string]string
		file     []byte
		wantBody string
	}{
		{
			name:     "unknown_icon",
			fields:   map[string]string{"icon": "rocket"},
			wantBody: "unknown icon",
		},
		{
			name:     "missing_upload",
			fields:   map[string]string{"icon": "0123456789abcdef0123456789abcdef.png"},
			wantBody: "unknown icon",
		},
		{
			name:     "not_an_image",
			file:     []byte("<svg onload=alert(1)>"),
			wantBody: "icon must be a PNG, JPEG or GIF image",
		},
		{
			name:     "file_over_2_mb",
			file:     append(testPNG(t, 1, 1), make([]byte, maxUploadBytes)...),
			wantBody: "icon must be a PNG, JPEG or GIF image",
		},
		{
			name:     "image_too_wide",
			file:     testPNG(t, maxImageSide+1, 1),
			wantBody: "icon must be a PNG, JPEG or GIF image",
		},
		{
			name:     "image_too_tall",
			file:     testPNG(t, 1, maxImageSide+1),
			wantBody: "icon must be a PNG, JPEG or GIF image",
		},
		{
			name:     "truncated_image",
			file:     testPNG(t, 8, 8)[:60],
			wantBody: "icon must be a PNG, JPEG or GIF image",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.setupAdmin()

			fields := map[string]string{"name": "tv", "target": "192.168.1.9"}
			maps.Copy(fields, test.fields)

			resp, body := web.postMultipart("/devices", fields, test.file)
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			assert.Contains(t, body, test.wantBody)
		})
	}
}

func TestWebDeviceIconLifecycle(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, body := web.postMultipart("/devices", map[string]string{"name": "nas", "target": "192.168.1.5", "icon": "server"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, `<use href="/static/icons.svg#server"/></svg></span>`)

	resp, body = web.postMultipart("/devices/nas", map[string]string{"name": "nas", "target": "192.168.1.5"}, testPNG(t, 300, 200))
	require.Equal(t, http.StatusOK, resp.StatusCode)

	match := uploadSrc.FindStringSubmatch(body)
	require.NotNil(t, match, "uploaded icon not shown")

	resp, icon := web.get("/icons/" + match[1])
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "image/png", resp.Header.Get("Content-Type"))

	img, err := png.Decode(strings.NewReader(icon))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, iconSide, iconSide), img.Bounds())

	resp, _ = web.postMultipart("/devices/nas", map[string]string{"name": "nas", "target": "192.168.1.5", "icon": "chip"}, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp, _ = web.get("/icons/" + match[1])
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "unused upload must be pruned")
}

func TestSquareThumbKeepsWholeImage(t *testing.T) {
	t.Parallel()

	wide := image.NewNRGBA(image.Rect(0, 0, 200, 100))

	for y := range 100 {
		for x := range 200 {
			wide.Set(x, y, color.NRGBA{R: 255, A: 255})
		}
	}

	thumb := squareThumb(wide)
	require.Equal(t, image.Rect(0, 0, iconSide, iconSide), thumb.Bounds())

	assert.Zero(t, thumb.NRGBAAt(iconSide/2, 0).A, "padding above a wide image is transparent")
	assert.NotZero(t, thumb.NRGBAAt(0, iconSide/2).A, "the left edge is kept, not cropped")
}

func TestBuiltinIconsSorted(t *testing.T) {
	t.Parallel()

	assert.True(t, slices.IsSortedFunc(builtinIcons(), func(left, right iconOption) int {
		return strings.Compare(strings.ToLower(left.Label), strings.ToLower(right.Label))
	}))
}

func TestWebCrossOriginRejected(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, web.base+"/devices", nil)
	require.NoError(t, err)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	resp, body := web.do(req)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, body)
}

func TestWebLogin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		password   string
		codeAt     time.Duration // offset from now for the TOTP code; setup used the current step
		badCode    bool
		wantStatus int
		wantPath   string
	}{
		{
			name:       "valid_login",
			password:   testPassword,
			codeAt:     totpStep,
			wantStatus: http.StatusOK,
			wantPath:   "/",
		},
		{
			name:       "replayed_setup_code",
			password:   testPassword,
			wantStatus: http.StatusUnauthorized,
			wantPath:   "/login",
		},
		{
			name:       "wrong_password",
			password:   "wrong password!!",
			codeAt:     totpStep,
			wantStatus: http.StatusUnauthorized,
			wantPath:   "/login",
		},
		{
			name:       "wrong_code",
			password:   testPassword,
			badCode:    true,
			wantStatus: http.StatusUnauthorized,
			wantPath:   "/login",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			secret := web.setupAdmin()
			web.post("/logout", nil)

			code := mustCode(t, secret, web.setupAt.Add(test.codeAt))
			if test.badCode {
				code = "000000"
			}

			resp, _ := web.post("/login", url.Values{"password": {test.password}, "code": {code}})
			require.Equal(t, test.wantStatus, resp.StatusCode)
			assert.Equal(t, test.wantPath, resp.Request.URL.Path)
		})
	}
}

func TestWebLogout(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, _ := web.post("/logout", nil)
	require.Equal(t, "/login", resp.Request.URL.Path)

	resp, _ = web.get("/")
	assert.Equal(t, "/login", resp.Request.URL.Path, "device page must not be reachable after logout")
}

func TestWebLoginLockout(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	secret := web.setupAdmin()
	web.post("/logout", nil)

	for range ipFailThreshold {
		resp, body := web.post("/login", url.Values{"password": {"wrong password!"}, "code": {"000000"}})
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		require.Contains(t, body, genericLoginError)
	}

	resp, body := web.post("/login", url.Values{
		"password": {testPassword},
		"code":     {mustCode(t, secret, time.Now().Add(totpStep))},
	})
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "correct credentials must be refused while locked out")
	assert.Contains(t, body, "too many failed attempts")
}

func TestWebLoginLockoutConcurrent(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()
	web.post("/logout", nil)

	const burst = 30

	form := url.Values{"password": {"wrong password!"}, "code": {"000000"}}.Encode()
	start := make(chan struct{})
	statuses := make(chan int, burst)

	var wait sync.WaitGroup
	for range burst {
		wait.Go(func() {
			<-start

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, web.base+"/login", strings.NewReader(form))
			if err != nil {
				statuses <- 0
				return
			}

			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			resp, err := web.client.Do(req)
			if err != nil {
				statuses <- 0
				return
			}

			_ = resp.Body.Close()
			statuses <- resp.StatusCode
		})
	}

	close(start)
	wait.Wait()
	close(statuses)

	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}

	assert.LessOrEqual(t, counts[http.StatusUnauthorized], ipFailThreshold, "a burst must not evaluate more than the per-IP limit")
	evaluatedOrLocked := counts[http.StatusUnauthorized] + counts[http.StatusTooManyRequests]
	assert.Equal(t, burst, evaluatedOrLocked, "every request is either evaluated or locked out: %v", counts)
}

// Other clients can keep the global lockout on, but an address the admin has signed in
// from before still gets in; an unknown one is still refused.
func TestWebLoginGlobalLockoutTrustedClient(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	secret := web.setupAdmin()
	web.post("/logout", nil)

	// The first login uses step, the second step+1: both stay valid if the clock crosses a step.
	step := time.Now().Unix() / int64(totpStep/time.Second)

	require.NoError(t, web.ui.store.Update(func(state *store.State) error {
		state.Admin.LastTOTPStep = step - 1
		return nil
	}))

	resp, _ := web.post("/login", url.Values{"password": {testPassword}, "code": {stepCode(t, secret, step)}})
	require.Equal(t, "/", resp.Request.URL.Path, "the admin signs in once from this address")
	web.post("/logout", nil)

	handler := web.ui.Handler()
	cheapFailure := url.Values{"password": {strings.Repeat("x", maxPasswordLen+1)}, "code": {"000000"}}

	for client := range globalFailLimit {
		remoteAddr := "192.0.2." + strconv.Itoa(client/ipFailThreshold+1) + ":1234"
		require.Equal(t, http.StatusUnauthorized, postFrom(t, handler, remoteAddr, cheapFailure))
	}

	valid := url.Values{"password": {testPassword}, "code": {stepCode(t, secret, step+1)}}
	assert.Equal(t, http.StatusTooManyRequests, postFrom(t, handler, "198.51.100.1:1234", valid), "an unknown address stays locked out")

	resp, _ = web.post("/login", valid)
	assert.Equal(t, http.StatusOK, resp.StatusCode, "the admin's address gets in despite the global lockout")
	assert.Equal(t, "/", resp.Request.URL.Path)
}

func startWeb(t *testing.T) *webClient {
	t.Helper()

	return startWebWith(t, false, nil, "")
}

// startWebWith starts the web UI, telling it whether the TLS proxy is on, where DNS stats
// come from (nil: nowhere) and which file asks for an update ("": updates can't be started).
func startWebWith(t *testing.T, tlsProxy bool, dnsStats func() resolver.Stats, updateTrigger string) *webClient {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	return serveTestWeb(t, New(db, arp.New(os.DevNull), "dev", t.TempDir(), tlsProxy, dnsStats, func() string { return updateTrigger }, nil))
}

// startWebDiscovering starts the web UI with discovery fed by neighbours, read once now.
func startWebDiscovering(t *testing.T, neighbours map[string]netip.Addr) *webClient {
	t.Helper()

	states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	disc := discover.New(states, func() map[string]netip.Addr { return neighbours }, func(context.Context) string { return "" })
	disc.Refresh(t.Context())

	return serveTestWeb(t, New(states, arp.New(os.DevNull), "dev", t.TempDir(), false, nil, func() string { return "" }, disc))
}

// serveTestWeb serves web over TLS with fakes in place of everything that leaves the machine.
func serveTestWeb(t *testing.T, web *Web) *webClient {
	t.Helper()

	measured := &fakeMeasure{}
	web.measure = measured.measure
	web.lanIP = func(context.Context) string { return "localhost" } // no LAN: tests don't read the host's network
	web.latestRelease = func(context.Context, string) (string, error) { return "", errors.New("tests don't ask GitHub") }
	srv := httptest.NewTLSServer(web.Handler())
	t.Cleanup(srv.Close)

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)

	client := srv.Client()
	client.Jar = jar

	return &webClient{t: t, base: srv.URL, client: client, ui: web, measured: measured}
}

// setupAdmin creates the admin with testPassword, skips the rest of the wizard, and returns
// the TOTP secret.
func (web *webClient) setupAdmin() string {
	web.t.Helper()

	web.createAdmin()

	resp, _ := web.post("/setup/finish", url.Values{"result": {"skipped"}})
	require.Equal(web.t, "/", resp.Request.URL.Path)

	return web.secret
}

// withSession returns a second client for the same server, signed in with sessionID.
func (web *webClient) withSession(sessionID string) *webClient {
	web.t.Helper()

	jar, err := cookiejar.New(nil)
	require.NoError(web.t, err)

	base, err := url.Parse(web.base)
	require.NoError(web.t, err)

	jar.SetCookies(base, []*http.Cookie{{
		Name: auth.SessionCookie, Value: sessionID, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}})

	client := *web.client
	client.Jar = jar

	return &webClient{t: web.t, base: web.base, client: &client, ui: web.ui}
}

func (web *webClient) get(path string) (*http.Response, string) {
	web.t.Helper()

	req, err := http.NewRequestWithContext(web.t.Context(), http.MethodGet, web.base+path, nil)
	require.NoError(web.t, err)

	return web.do(req)
}

func (web *webClient) post(path string, form url.Values) (*http.Response, string) {
	web.t.Helper()

	req, err := http.NewRequestWithContext(web.t.Context(), http.MethodPost, web.base+path, strings.NewReader(form.Encode()))
	require.NoError(web.t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	return web.do(req)
}

// postMultipart posts fields, plus file as icon_file when it isn't nil.
func (web *webClient) postMultipart(path string, fields map[string]string, file []byte) (*http.Response, string) {
	web.t.Helper()

	var buf bytes.Buffer

	form := multipart.NewWriter(&buf)
	for key, value := range fields {
		require.NoError(web.t, form.WriteField(key, value))
	}

	if file != nil {
		part, err := form.CreateFormFile("icon_file", "icon.png")
		require.NoError(web.t, err)

		_, err = part.Write(file)
		require.NoError(web.t, err)
	}

	require.NoError(web.t, form.Close())

	req, err := http.NewRequestWithContext(web.t.Context(), http.MethodPost, web.base+path, &buf)
	require.NoError(web.t, err)
	req.Header.Set("Content-Type", form.FormDataContentType())

	return web.do(req)
}

func (web *webClient) do(req *http.Request) (*http.Response, string) {
	web.t.Helper()

	resp, err := web.client.Do(req)
	require.NoError(web.t, err)

	defer func() { require.NoError(web.t, resp.Body.Close()) }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(web.t, err)

	return resp, string(body)
}

// listeningPort returns the port of a TCP listener that stays open until the test ends.
func listeningPort(t *testing.T) string {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	_, port, err := net.SplitHostPort(lis.Addr().String())
	require.NoError(t, err)

	return port
}

// closedPort returns a port that nothing listens on: one that was free a moment ago.
func closedPort(t *testing.T) string {
	t.Helper()

	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	_, port, err := net.SplitHostPort(lis.Addr().String())
	require.NoError(t, err)
	require.NoError(t, lis.Close())

	return port
}

func setupSecret(t *testing.T, body string) string {
	t.Helper()

	match := secretRe.FindStringSubmatch(body)
	require.NotNil(t, match, "no TOTP secret on setup page")

	return match[1]
}

func mustCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()

	code, err := totp.GenerateCodeCustom(secret, at, totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	require.NoError(t, err)

	return code
}

// testPNG returns a width×height PNG with a horizontal gradient.
func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x), G: 100, B: 200, A: 255})
		}
	}

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))

	return buf.Bytes()
}

// postFrom posts form straight to handler as if it came from remoteAddr, and returns the status.
func postFrom(t *testing.T, handler http.Handler, remoteAddr string, form url.Values) int {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://dns-home.test/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = remoteAddr
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	return recorder.Code
}

// stepCode returns the TOTP code for a 30s step.
func stepCode(t *testing.T, secret string, step int64) string {
	t.Helper()

	return mustCode(t, secret, time.Unix(step*int64(totpStep/time.Second), 0))
}
