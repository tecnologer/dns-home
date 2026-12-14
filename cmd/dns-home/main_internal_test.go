package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/cert"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/proxy"
	"github.com/tecnologer/dns-home/internal/store"
	"github.com/urfave/cli/v3"
)

func TestServeFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		wantValue string
		wantEnv   string
	}{
		{
			name:      "state-dir",
			wantValue: "/var/lib/dns-home",
			wantEnv:   "DNS_HOME_STATE_DIR",
		},
		{
			name:      "https-addr",
			wantValue: ":8443",
			wantEnv:   "DNS_HOME_HTTPS_ADDR",
		},
		{
			name:      "http-addr",
			wantValue: ":8080",
			wantEnv:   "DNS_HOME_HTTP_ADDR",
		},
		{
			name:      "proxy-addr",
			wantValue: ":80",
			wantEnv:   "DNS_HOME_PROXY_ADDR",
		},
		{
			name:      "tls-proxy-addr",
			wantValue: ":443",
			wantEnv:   "DNS_HOME_TLS_PROXY_ADDR",
		},
		{
			name:      "dns-addr",
			wantValue: ":53",
			wantEnv:   "DNS_HOME_DNS_ADDR",
		},
	}

	flags := stringFlags(t, serveFlags())
	require.Len(t, flags, len(tests))

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			flag := flags[test.name]
			require.NotNil(t, flag)
			assert.Equal(t, test.wantValue, flag.Value)
			assert.Equal(t, test.wantEnv, flag.Sources.EnvKeys()[0])
			assert.NotEmpty(t, flag.Usage)
		})
	}
}

func TestServersRunStopsOnCancel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		optional bool
	}{
		{
			name:     "all_servers",
			optional: true,
		},
		{
			name: "redirect_and_proxies_off",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			srvs, started := testServers(t, serverAddrs{dns: loopback, https: loopback}, test.optional)

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)

			go func() { done <- srvs.run(ctx, loopback, loopback) }()

			<-started
			<-started
			cancel()

			require.NoError(t, <-done)
		})
	}
}

func TestServersRunFailsOnBusyPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		network string // of the port that is taken
		addrs   func(busy string) serverAddrs
		wantErr string
	}{
		{
			name:    "dns_udp",
			network: "udp",
			addrs:   func(busy string) serverAddrs { return serverAddrs{dns: busy, https: loopback} },
			wantErr: "DNS: udp port %s (--dns-addr) is already used by another program",
		},
		{
			name:    "dns_tcp",
			network: "tcp",
			addrs:   func(busy string) serverAddrs { return serverAddrs{dns: busy, https: loopback} },
			wantErr: "DNS: tcp port %s (--dns-addr) is already used by another program",
		},
		{
			name:    "web_ui",
			network: "tcp",
			addrs:   func(busy string) serverAddrs { return serverAddrs{dns: loopback, https: busy} },
			wantErr: "web UI: tcp port %s (--https-addr) is already used by another program",
		},
		{
			name:    "redirect",
			network: "tcp",
			addrs:   func(busy string) serverAddrs { return serverAddrs{dns: loopback, https: loopback, redirect: busy} },
			wantErr: "HTTP-to-HTTPS redirect: tcp port %s (--http-addr) is already used by another program",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			busy := occupy(t, test.network)
			_, port, err := net.SplitHostPort(busy)
			require.NoError(t, err)

			addrs := test.addrs(busy)
			srvs, started := testServers(t, addrs, true)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second) // a missed failure returns nil here
			defer cancel()

			err = srvs.run(ctx, addrs.dns, addrs.https)
			stopDNS(srvs, started)

			require.ErrorIs(t, err, syscall.EADDRINUSE)
			require.ErrorContains(t, err, fmt.Sprintf(test.wantErr, port))
		})
	}
}

func TestServersRunKeepsGoingWhenTLSProxyPortIsBusy(t *testing.T) {
	t.Parallel()

	srvs, started := testServers(t, serverAddrs{dns: loopback, https: loopback}, true)
	srvs.tlsProxyAddr = occupy(t, "tcp")

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- srvs.run(ctx, loopback, loopback) }()

	<-started
	<-started
	cancel()

	require.NoError(t, <-done, "a busy TLS proxy port must not stop DNS")
}

//nolint:paralleltest // Captures the process logger and changes the server language.
func TestOpenStateLanguage(t *testing.T) {
	old := slog.Default()

	t.Cleanup(func() {
		slog.SetDefault(old)
		i18n.Select("en")
	})

	var output bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))

	dir := t.TempDir()
	states, err := store.Open(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	require.NoError(t, states.Update(func(state *store.State) error {
		state.Language = "es"
		return nil
	}))

	_, _, err = openState(dir)
	require.NoError(t, err)
	require.Equal(t, "es", i18n.Language())
	assert.Contains(t, output.String(), i18n.T("dns-home starting"))
	assert.NotContains(t, output.String(), "dns-home starting")
}

func TestOpenState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		prepare   func(t *testing.T, dir string) string // returns the state dir to open
		wantError string                                // a prefix that names the failing step
	}{
		{
			name:    "new_dir",
			prepare: func(_ *testing.T, dir string) string { return filepath.Join(dir, "state") },
		},
		{
			name: "state_dir_is_a_file",
			prepare: func(t *testing.T, dir string) string {
				t.Helper()

				file := filepath.Join(dir, "file")
				require.NoError(t, os.WriteFile(file, nil, 0o600))

				return filepath.Join(file, "state")
			},
			wantError: "creating state dir: ",
		},
		{
			name: "broken_state_file",
			prepare: func(t *testing.T, dir string) string {
				t.Helper()

				require.NoError(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte("{"), 0o600))

				return dir
			},
			wantError: "opening state: ",
		},
		{
			name: "key_path_taken",
			prepare: func(t *testing.T, dir string) string {
				t.Helper()

				require.NoError(t, os.Mkdir(filepath.Join(dir, "key.pem"), 0o700))

				return dir
			},
			wantError: "tls certificate: ",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			states, tlsCert, err := openState(test.prepare(t, t.TempDir()))
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				return
			}

			require.NoError(t, err)
			assert.False(t, states.HasAdmin())
			assert.NotEmpty(t, tlsCert.Certificate)
		})
	}
}

func TestOptionalServers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		proxyAddr    string
		tlsProxyAddr string
	}{
		{
			name: "none",
		},
		{
			name:      "http_proxy",
			proxyAddr: ":8080",
		},
		{
			name:         "both",
			proxyAddr:    ":8080",
			tlsProxyAddr: ":8443",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			require.NoError(t, err)

			srvs := &servers{}
			optionalServers(srvs, test.proxyAddr, test.tlsProxyAddr, states, arp.New(os.DevNull))

			assert.Equal(t, test.proxyAddr != "", srvs.proxy != nil)
			assert.Equal(t, test.tlsProxyAddr != "", srvs.tlsProxy != nil)
			assert.Equal(t, test.tlsProxyAddr, srvs.tlsProxyAddr)

			if srvs.proxy != nil {
				assert.Equal(t, test.proxyAddr, srvs.proxy.Addr)
				assert.NotZero(t, srvs.proxy.ReadHeaderTimeout)
			}
		})
	}
}

func TestVCSTime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		settings []debug.BuildSetting
		want     string
	}{
		{
			name:     "git_build",
			settings: []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.time", Value: "2026-12-06T10:00:00Z"}},
			want:     "2026-12-06T10:00:00Z",
		},
		{
			name:     "no_vcs_info",
			settings: []debug.BuildSetting{{Key: "GOARCH", Value: "arm64"}},
			want:     "unknown",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, vcsTime(test.settings))
		})
	}
}

const loopback = "127.0.0.1:0"

// stringFlags returns flags by name, failing the test if any isn't a string flag.
func stringFlags(t *testing.T, flags []cli.Flag) map[string]*cli.StringFlag {
	t.Helper()

	byName := map[string]*cli.StringFlag{}

	for _, flag := range flags {
		strFlag, isString := flag.(*cli.StringFlag)
		require.True(t, isString)

		byName[strFlag.Name] = strFlag
	}

	return byName
}

type serverAddrs struct {
	dns, https, redirect string
}

// testServers returns servers listening on addrs, with the redirect and proxies only when optional is set.
// The channel gets a value as each DNS server (UDP, TCP) starts.
func testServers(t *testing.T, addrs serverAddrs, optional bool) (*servers, chan struct{}) {
	t.Helper()

	dir := t.TempDir()

	tlsCert, _, err := cert.LoadOrCreate(dir)
	require.NoError(t, err)

	states, err := store.Open(filepath.Join(dir, "state.json"))
	require.NoError(t, err)

	started := make(chan struct{}, 2)
	notify := func() { started <- struct{}{} }
	handler := http.NotFoundHandler()

	srvs := &servers{
		udp: &dns.Server{Addr: addrs.dns, Net: "udp", Handler: dns.NewServeMux(), NotifyStartedFunc: notify},
		tcp: &dns.Server{Addr: addrs.dns, Net: "tcp", Handler: dns.NewServeMux(), NotifyStartedFunc: notify},
		https: &http.Server{
			Addr: addrs.https, Handler: handler, ReadHeaderTimeout: time.Second,
			TLSConfig: &tls.Config{Certificates: []tls.Certificate{tlsCert}, MinVersion: tls.VersionTLS12},
		},
	}

	if optional {
		srvs.redirect = &http.Server{Addr: cmp.Or(addrs.redirect, loopback), Handler: handler, ReadHeaderTimeout: time.Second}
		srvs.proxy = &http.Server{Addr: loopback, Handler: handler, ReadHeaderTimeout: time.Second}
		srvs.tlsProxy = proxy.NewTLS(states, arp.New(os.DevNull))
		srvs.tlsProxyAddr = loopback
	}

	return srvs, started
}

// occupy holds a free loopback port on network ("udp" or "tcp") for the rest of the test and returns its address.
func occupy(t *testing.T, network string) string {
	t.Helper()

	var config net.ListenConfig

	if network == "udp" {
		conn, err := config.ListenPacket(t.Context(), "udp", loopback)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		return conn.LocalAddr().String()
	}

	listener, err := config.Listen(t.Context(), "tcp", loopback)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	return listener.Addr().String()
}

// stopDNS waits for DNS servers that were still starting when run returned, and stops them,
// so none outlives the test.
func stopDNS(srvs *servers, started chan struct{}) {
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
		}
	}

	_ = srvs.udp.Shutdown()
	_ = srvs.tcp.Shutdown()
}
