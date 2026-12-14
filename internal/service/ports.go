package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/urfave/cli/v3"
)

const (
	DefaultDNSAddr      = ":53"
	DefaultProxyAddr    = ":80"
	DefaultTLSProxyAddr = ":443"
	privilegedPort      = 1024
)

// Addrs are the addresses serve listens on. HTTP, Proxy and TLSProxy are optional: "" turns
// that listener off.
type Addrs struct {
	DNS, HTTPS, HTTP, Proxy, TLSProxy string
}

// FlagAddrs reads the listen addresses that install and serve share from their flags.
// DNS isn't one of them: install always uses DefaultDNSAddr.
func FlagAddrs(cmd *cli.Command) Addrs {
	return Addrs{
		HTTPS:    cmd.String("https-addr"),
		HTTP:     cmd.String("http-addr"),
		Proxy:    cmd.String("proxy-addr"),
		TLSProxy: cmd.String("tls-proxy-addr"),
	}
}

// Listener is one address serve listens on, with the flag that sets it.
type Listener struct {
	Name string // what it serves, e.g. "web UI"
	Flag string // e.g. "--https-addr"
	Addr string
	UDP  bool
	// Optional listeners can be turned off with an empty flag value.
	Optional bool
	example  string // a valid value, for error messages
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
		hint := i18n.T("give dns-home another one with ") + lis.Flag
		if lis.Optional {
			hint += i18n.T(", or turn it off with ") + lis.Flag + "="
		}

		return fmt.Errorf(i18n.T("%s: %s port %s (%s) is already used by another program. "+
			"See which with: sudo ss -lnp%c 'sport = :%s'. Stop that program, or %s: %w"),
			i18n.T(lis.Name), proto, port, lis.Flag, proto[0], port, hint, err)
	case errors.Is(err, syscall.EACCES):
		return fmt.Errorf(i18n.T("%s: %s port %s (%s) is below %d and needs root. "+
			"Run with sudo, install the service with 'sudo dns-home install', or choose a port above %d with %s: %w"),
			i18n.T(lis.Name), proto, port, lis.Flag, privilegedPort, privilegedPort, lis.Flag, err)
	default:
		return fmt.Errorf(i18n.T("%s on %s (%s): %w"), i18n.T(lis.Name), lis.Addr, lis.Flag, err)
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

// Listeners lists every address serve opens, leaving out the optional ones that are off.
func Listeners(addrs Addrs) []Listener {
	listeners := []Listener{
		{Name: "DNS", Flag: "--dns-addr", Addr: addrs.DNS, UDP: true},
		{Name: "DNS", Flag: "--dns-addr", Addr: addrs.DNS},
		{Name: "web UI", Flag: "--https-addr", Addr: addrs.HTTPS},
	}

	for _, lis := range optionalListeners(addrs) {
		if lis.Addr != "" {
			listeners = append(listeners, lis)
		}
	}

	return listeners
}

// optionalListeners lists the listeners that an empty address turns off, on or not.
func optionalListeners(addrs Addrs) []Listener {
	return []Listener{
		{Name: "HTTP-to-HTTPS redirect", Flag: "--http-addr", Addr: addrs.HTTP, Optional: true, example: ":8080"},
		{Name: "web app proxy", Flag: "--proxy-addr", Addr: addrs.Proxy, Optional: true, example: DefaultProxyAddr},
		{Name: "HTTPS app proxy", Flag: "--tls-proxy-addr", Addr: addrs.TLSProxy, Optional: true, example: DefaultTLSProxyAddr},
	}
}
