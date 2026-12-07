package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
)

const (
	DefaultDNSAddr   = ":53"
	DefaultProxyAddr = ":80"
	privilegedPort   = 1024
)

// Listener is one address serve listens on, with the flag that sets it.
type Listener struct {
	Name string // what it serves, e.g. "web UI"
	Flag string // e.g. "--https-addr"
	Addr string
	UDP  bool
	// Optional listeners can be turned off with an empty flag value.
	Optional bool
}

// ListenError turns a failed listen into a message that says which flag is involved and how to fix it.
// It returns nil for a nil err.
func (lis Listener) ListenError(err error) error {
	if err == nil {
		return nil
	}

	_, port, _ := net.SplitHostPort(lis.Addr)
	proto := "tcp"

	if lis.UDP {
		proto = "udp"
	}

	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		hint := "give dns-home another one with " + lis.Flag
		if lis.Optional {
			hint += ", or turn it off with " + lis.Flag + "="
		}

		return fmt.Errorf("%s: %s port %s (%s) is already used by another program. "+
			"See which with: sudo ss -lnp%c 'sport = :%s'. Stop that program, or %s: %w",
			lis.Name, proto, port, lis.Flag, proto[0], port, hint, err)
	case errors.Is(err, syscall.EACCES):
		return fmt.Errorf("%s: %s port %s (%s) is below %d and needs root. "+
			"Run with sudo, install the service with 'sudo dns-home install', or choose a port above %d with %s: %w",
			lis.Name, proto, port, lis.Flag, privilegedPort, privilegedPort, lis.Flag, err)
	default:
		return fmt.Errorf("%s on %s (%s): %w", lis.Name, lis.Addr, lis.Flag, err)
	}
}

// Check binds the address and releases it right away, so install can fail before starting a service that can't run.
func (lis Listener) Check(ctx context.Context) error {
	var config net.ListenConfig

	if lis.UDP {
		conn, err := config.ListenPacket(ctx, "udp", lis.Addr)
		if err != nil {
			return lis.ListenError(err)
		}

		return conn.Close() //nolint:wrapcheck // closing a socket we just opened
	}

	listener, err := config.Listen(ctx, "tcp", lis.Addr)
	if err != nil {
		return lis.ListenError(err)
	}

	return listener.Close() //nolint:wrapcheck // closing a socket we just opened
}

// Listeners lists every address serve opens; an empty httpAddr or proxyAddr means that one is off.
func Listeners(dnsAddr, httpsAddr, httpAddr, proxyAddr string) []Listener {
	listeners := []Listener{
		{Name: "DNS", Flag: "--dns-addr", Addr: dnsAddr, UDP: true},
		{Name: "DNS", Flag: "--dns-addr", Addr: dnsAddr},
		{Name: "web UI", Flag: "--https-addr", Addr: httpsAddr},
	}

	if httpAddr != "" {
		listeners = append(listeners, Listener{Name: "HTTP-to-HTTPS redirect", Flag: "--http-addr", Addr: httpAddr, Optional: true})
	}

	if proxyAddr != "" {
		listeners = append(listeners, Listener{Name: "web app proxy", Flag: "--proxy-addr", Addr: proxyAddr, Optional: true})
	}

	return listeners
}
