package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestProxy(t *testing.T) {
	t.Parallel()

	prx := startProxy(t)

	tests := []struct {
		name string
		host string
	}{
		{
			name: "with_domain",
			host: "moonraker.k1c.home.arpa",
		},
		{
			name: "without_domain_with_port",
			host: "Moonraker.K1C:80",
		},
		{
			name: "web_app_of_device",
			host: "api.k1c.home.arpa",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resp, body := get(t, prx, test.host)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "/server/info", resp.Header.Get("X-Backend-Path"), "path must reach the device unchanged")
			assert.Equal(t, test.host, resp.Header.Get("X-Backend-Host"), "host must reach the device unchanged")
			assert.Equal(t, "backend", body)
		})
	}
}

func TestProxyRejects(t *testing.T) {
	t.Parallel()

	prx := startProxy(t)

	tests := []struct {
		name       string
		host       string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "device_without_port",
			host:       "k1c.home.arpa",
			wantStatus: http.StatusNotFound,
			wantBody:   "dns-home: no device with a port is called k1c.home.arpa\n",
		},
		{
			name:       "unknown_name",
			host:       "printer.home.arpa",
			wantStatus: http.StatusNotFound,
			wantBody:   "dns-home: no device with a port is called printer.home.arpa\n",
		},
		{
			name:       "https_service",
			host:       "secure.k1c.home.arpa",
			wantStatus: http.StatusNotFound,
			wantBody:   "dns-home: no device with a port is called secure.k1c.home.arpa\n",
		},
		{
			name:       "device_offline",
			host:       "fluidd.k1c.home.arpa",
			wantStatus: http.StatusBadGateway,
			wantBody:   "dns-home: fluidd.k1c is not on the network right now\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resp, body := get(t, prx, test.host)
			require.Equal(t, test.wantStatus, resp.StatusCode)
			assert.Equal(t, test.wantBody, body)
		})
	}
}

// startProxy starts a proxy whose devices are k1c (no port, with web app api on a local
// test backend and HTTPS service secure on the same port), moonraker.k1c (the same backend)
// and fluidd.k1c (a MAC that is not on the network).
func startProxy(t *testing.T) *httptest.Server {
	t.Helper()

	backend := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		writer.Header().Set("X-Backend-Path", req.URL.Path)
		writer.Header().Set("X-Backend-Host", req.Host)
		_, _ = io.WriteString(writer, "backend")
	}))
	t.Cleanup(backend.Close)

	backendAddr, err := netip.ParseAddrPort(backend.Listener.Addr().String())
	require.NoError(t, err)

	states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	require.NoError(t, states.Update(func(state *store.State) error {
		state.Devices = []store.Device{
			{
				Name: "k1c",
				IP:   "127.0.0.1",
				Services: []store.Service{
					{Name: "api", Port: backendAddr.Port()},
					{Name: "secure", Port: backendAddr.Port(), Protocol: store.ProtoHTTPS},
				},
			},
			{
				Name: "moonraker.k1c",
				IP:   "127.0.0.1",
				Port: backendAddr.Port(),
			},
			{
				Name: "fluidd.k1c",
				MAC:  "de:ad:be:ef:00:01",
				Port: 4408,
			},
		}

		return nil
	}))

	srv := httptest.NewServer(New(states, arp.New(os.DevNull)))
	t.Cleanup(srv.Close)

	return srv
}

// get requests /server/info from the proxy with the given Host header.
func get(t *testing.T, prx *httptest.Server, host string) (*http.Response, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, prx.URL+"/server/info", nil)
	require.NoError(t, err)

	req.Host = host

	resp, err := prx.Client().Do(req)
	require.NoError(t, err)

	defer func() { require.NoError(t, resp.Body.Close()) }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp, string(body)
}
