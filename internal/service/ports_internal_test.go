package service

import (
	"errors"
	"net"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListenerCheck(t *testing.T) {
	t.Parallel()

	var config net.ListenConfig

	taken, err := config.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = taken.Close() })

	_, port, err := net.SplitHostPort(taken.Addr().String())
	require.NoError(t, err)

	tests := []struct {
		name    string
		lis     Listener
		wantErr []string
	}{
		{
			name: "free_port",
			lis: Listener{
				Name: "web UI",
				Flag: "--https-addr",
				Addr: "127.0.0.1:0",
			},
		},
		{
			name: "taken_port",
			lis: Listener{
				Name:     "HTTP-to-HTTPS redirect",
				Flag:     "--http-addr",
				Addr:     taken.Addr().String(),
				Optional: true,
			},
			wantErr: []string{
				"HTTP-to-HTTPS redirect: tcp port " + port + " (--http-addr) is already used by another program",
				"sudo ss -lnpt 'sport = :" + port + "'",
				"--http-addr=",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := test.lis.Check(t.Context())
			if test.wantErr == nil {
				require.NoError(t, err)
				return
			}

			require.ErrorIs(t, err, syscall.EADDRINUSE)

			for _, want := range test.wantErr {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

func TestListenerListenError(t *testing.T) {
	t.Parallel()

	dns := Listener{
		Name: "DNS",
		Flag: "--dns-addr",
		Addr: ":53",
		UDP:  true,
	}

	tests := []struct {
		name    string
		err     error
		wantErr string
	}{
		{
			name: "no_error",
		},
		{
			name: "permission_denied",
			err:  syscall.EACCES,
			wantErr: "DNS: udp port 53 (--dns-addr) is below 1024 and needs root. Run with sudo, " +
				"install the service with 'sudo dns-home install', or choose a port above 1024 with --dns-addr: permission denied",
		},
		{
			name:    "other_error",
			err:     errors.New("boom"),
			wantErr: "DNS on :53 (--dns-addr): boom",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := dns.ListenError(test.err)
			if test.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.EqualError(t, err, test.wantErr)
			require.ErrorIs(t, err, test.err)
		})
	}
}

func TestListeners(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		httpAddr     string
		proxyAddr    string
		tlsProxyAddr string
		wantFlags    []string
	}{
		{
			name:         "all_on",
			httpAddr:     ":8080",
			proxyAddr:    ":80",
			tlsProxyAddr: ":443",
			wantFlags:    []string{"--dns-addr", "--dns-addr", "--https-addr", "--http-addr", "--proxy-addr", "--tls-proxy-addr"},
		},
		{
			name:      "optional_off",
			wantFlags: []string{"--dns-addr", "--dns-addr", "--https-addr"},
		},
		{
			name:      "only_proxy",
			proxyAddr: ":80",
			wantFlags: []string{"--dns-addr", "--dns-addr", "--https-addr", "--proxy-addr"},
		},
		{
			name:         "only_tls_proxy",
			tlsProxyAddr: ":443",
			wantFlags:    []string{"--dns-addr", "--dns-addr", "--https-addr", "--tls-proxy-addr"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			listeners := Listeners(Addrs{
				DNS:      ":53",
				HTTPS:    ":8443",
				HTTP:     test.httpAddr,
				Proxy:    test.proxyAddr,
				TLSProxy: test.tlsProxyAddr,
			})

			flags := make([]string, 0, len(listeners))
			for _, lis := range listeners {
				flags = append(flags, lis.Flag)
				optional := lis.Flag == "--http-addr" || lis.Flag == "--proxy-addr" || lis.Flag == "--tls-proxy-addr"
				assert.Equal(t, optional, lis.Optional, lis.Flag)
			}

			require.Equal(t, test.wantFlags, flags)
			assert.True(t, listeners[0].UDP, "the first DNS listener is UDP")
			assert.False(t, listeners[1].UDP, "the second DNS listener is TCP")
		})
	}
}
