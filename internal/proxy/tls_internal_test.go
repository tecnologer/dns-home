package proxy

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestTLSProxy(t *testing.T) {
	t.Parallel()

	proxyAddr := startTLSProxy(t)

	tests := []struct {
		name       string
		serverName string
	}{
		{
			name:       "with_domain",
			serverName: "web.box.home.arpa",
		},
		{
			name:       "without_domain",
			serverName: "Web.Box",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			client := &http.Client{Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					var dialer net.Dialer

					return dialer.DialContext(ctx, network, proxyAddr)
				},
				TLSClientConfig: &tls.Config{
					ServerName:         test.serverName,
					InsecureSkipVerify: true, //nolint:gosec // the test backend's certificate is self-signed
					MinVersion:         tls.VersionTLS12,
				},
			}}

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+test.serverName+"/server/info", nil)
			require.NoError(t, err)

			resp, err := client.Do(req)
			require.NoError(t, err)

			defer func() { require.NoError(t, resp.Body.Close()) }()

			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "/server/info", resp.Header.Get("X-Backend-Path"))
			assert.Equal(t, "tls backend", string(body))
		})
	}
}

func TestTLSProxyRejects(t *testing.T) {
	t.Parallel()

	proxyAddr := startTLSProxy(t)

	tests := []struct {
		name       string
		serverName string
	}{
		{
			name:       "unknown_name",
			serverName: "printer.home.arpa",
		},
		{
			name:       "http_service",
			serverName: "api.box.home.arpa",
		},
		{
			name:       "device_without_port",
			serverName: "box.home.arpa",
		},
		{
			name:       "device_offline",
			serverName: "web.gone.home.arpa",
		},
		{
			name:       "no_sni",
			serverName: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var dialer net.Dialer

			conn, err := dialer.DialContext(t.Context(), "tcp", proxyAddr)
			require.NoError(t, err)

			defer func() { _ = conn.Close() }()

			client := tls.Client(conn, &tls.Config{
				ServerName:         test.serverName,
				InsecureSkipVerify: true, //nolint:gosec // only checks that the proxy hangs up
				MinVersion:         tls.VersionTLS12,
			})

			require.ErrorIs(t, client.HandshakeContext(t.Context()), io.EOF)
		})
	}
}

func TestTLSProxyListenAndServeBusyPort(t *testing.T) {
	t.Parallel()

	var config net.ListenConfig

	busy, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	defer func() { _ = busy.Close() }()

	err = NewTLS(nil, nil).ListenAndServe(t.Context(), busy.Addr().String())
	require.ErrorIs(t, err, syscall.EADDRINUSE)
}

// startTLSProxy starts a TLS proxy and returns its address. Its devices are box (no port),
// with HTTPS service web on a local TLS test backend and HTTP service api, and gone, a MAC
// that is not on the network, with HTTPS service web.
func startTLSProxy(t *testing.T) string {
	t.Helper()

	backend := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		writer.Header().Set("X-Backend-Path", req.URL.Path)
		_, _ = io.WriteString(writer, "tls backend")
	}))
	t.Cleanup(backend.Close)

	backendAddr, err := netip.ParseAddrPort(backend.Listener.Addr().String())
	require.NoError(t, err)

	states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	require.NoError(t, states.Update(func(state *store.State) error {
		state.Devices = []store.Device{
			{
				Name: "box",
				IP:   "127.0.0.1",
				Services: []store.Service{
					{Name: "web", Port: backendAddr.Port(), Protocol: store.ProtoHTTPS},
					{Name: "api", Port: backendAddr.Port()},
				},
			},
			{
				Name:     "gone",
				MAC:      "de:ad:be:ef:00:01",
				Services: []store.Service{{Name: "web", Port: backendAddr.Port(), Protocol: store.ProtoHTTPS}},
			},
		}

		return nil
	}))

	var config net.ListenConfig

	listener, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- NewTLS(states, arp.New(os.DevNull)).Serve(ctx, listener) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	return listener.Addr().String()
}
