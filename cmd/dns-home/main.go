package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/miekg/dns"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/cert"
	"github.com/tecnologer/dns-home/internal/discover"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/proxy"
	"github.com/tecnologer/dns-home/internal/resolver"
	"github.com/tecnologer/dns-home/internal/service"
	"github.com/tecnologer/dns-home/internal/store"
	"github.com/tecnologer/dns-home/internal/update"
	"github.com/tecnologer/dns-home/internal/web"
	"github.com/urfave/cli/v3"
)

// version is set at build time with -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

const (
	shutdownTimeout = 5 * time.Second
	// stateDirPerm keeps the state dir (password hash, TOTP secret, TLS key) owner-only.
	stateDirPerm = 0o700
)

func main() {
	err := run()
	if err != nil {
		slog.Error(i18n.T("dns-home failed"), "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := &cli.Command{
		Name:    service.Name,
		Usage:   "DNS resolver for home network devices, with a web UI",
		Version: version,
		Flags:   serveFlags(),
		Action:  serve,
		Commands: []*cli.Command{
			{
				Name:   "serve",
				Usage:  "run the DNS and web servers (default)",
				Flags:  serveFlags(),
				Action: serve,
			},
			{
				Name:   "install",
				Usage:  "install as a systemd service that starts on boot (run with sudo)",
				Flags:  installFlags(),
				Before: linuxOnly,
				Action: service.Install,
			},
			{
				Name:  "uninstall",
				Usage: "stop and remove the systemd service and binary (run with sudo)",
				Flags: []cli.Flag{
					stateDirFlag(),
					&cli.BoolFlag{
						Name:  "purge",
						Usage: "also delete the state directory (devices, admin account, TLS cert) and the service user",
					},
				},
				Before: linuxOnly,
				Action: service.Uninstall,
			},
			{
				Name:  "update",
				Usage: "download, verify and install the latest release (run with sudo)",
				Flags: []cli.Flag{
					stateDirFlag(),
					&cli.BoolFlag{
						Name:  "check",
						Usage: "only report whether an update is available",
					},
				},
				Before: linuxOnly,
				Action: update.Run,
			},
		},
	}

	return cmd.Run(ctx, os.Args) //nolint:wrapcheck // top-level error, printed as is
}

// linuxOnly stops install, uninstall and update elsewhere: they drive systemd.
func linuxOnly(ctx context.Context, cmd *cli.Command) (context.Context, error) {
	// Maintenance commands should still work if the state is absent or damaged.
	states, err := store.Open(filepath.Join(cmd.String("state-dir"), "state.json"))
	if err == nil {
		i18n.Select(states.Snapshot().Language)
	}

	if runtime.GOOS != "linux" {
		return ctx, fmt.Errorf(i18n.T("%s needs Linux with systemd; on %s run \"dns-home serve\" yourself (not tested)"), cmd.Name, runtime.GOOS)
	}

	return ctx, nil
}

// envFlag is a string flag that can also be set with DNS_HOME_<NAME>, e.g. --https-addr from DNS_HOME_HTTPS_ADDR.
func envFlag(name, value, usage string) *cli.StringFlag {
	env := "DNS_HOME_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))

	return &cli.StringFlag{Name: name, Value: value, Usage: usage, Sources: cli.EnvVars(env)}
}

func stateDirFlag() *cli.StringFlag {
	return envFlag("state-dir", store.DefaultStateDir, "directory for state.json and the TLS certificate")
}

// installFlags are the serve flags that install writes into the systemd unit.
func installFlags() []cli.Flag {
	return []cli.Flag{
		stateDirFlag(),
		envFlag("https-addr", ":8443", "web UI listen address (HTTPS)"),
		envFlag("http-addr", ":8080", "plain HTTP listen address that only redirects to HTTPS; empty (--http-addr=) disables it"),
		envFlag("proxy-addr", service.DefaultProxyAddr,
			"HTTP listen address for devices with a port (NAME.domain -> device:port); empty (--proxy-addr=) disables it"),
		envFlag("tls-proxy-addr", service.DefaultTLSProxyAddr,
			"TLS listen address for HTTPS services, forwarded by server name without decrypting; empty (--tls-proxy-addr=) disables it"),
	}
}

func serveFlags() []cli.Flag {
	return append(installFlags(), envFlag("dns-addr", service.DefaultDNSAddr, "DNS listen address (UDP and TCP)"))
}

// servers holds everything serve starts, so it can shut them all down.
type servers struct {
	udp      *dns.Server
	tcp      *dns.Server
	https    *http.Server
	redirect *http.Server // nil when --http-addr is empty
	proxy    *http.Server // nil when --proxy-addr is empty
	tlsProxy *proxy.TLSProxy
	// tlsProxyAddr is where tlsProxy listens; "" when --tls-proxy-addr is empty.
	tlsProxyAddr string
}

func serve(ctx context.Context, cmd *cli.Command) error {
	dir := cmd.String("state-dir")

	states, tlsCert, err := openState(dir)
	if err != nil {
		return fmt.Errorf(i18n.T("serve: %w"), err)
	}

	neigh := arp.New("/proc/net/arp")
	go neigh.Run(ctx)

	tlsProxyAddr := cmd.String("tls-proxy-addr")

	dnsResolver := resolver.New(states, neigh, tlsProxyAddr != "")

	disc := discover.New(states, neigh.Neighbours, cert.LANIP)
	go disc.Run(ctx)

	webUI := web.New(
		states, neigh, version, filepath.Join(dir, "icons"), tlsProxyAddr != "", dnsResolver.Stats,
		func() string { return service.UpdateTrigger(dir) },
		disc,
	)
	go webUI.CheckUpdates(ctx)

	srvs := newServers(cmd, dnsResolver, webUI.Handler(), tlsCert)
	optionalServers(srvs, cmd.String("proxy-addr"), tlsProxyAddr, states, neigh)

	return srvs.run(ctx, cmd.String("dns-addr"), cmd.String("https-addr"))
}

// openState creates the state dir if needed, then loads the state and the TLS certificate.
func openState(dir string) (*store.Store, tls.Certificate, error) {
	err := os.MkdirAll(dir, stateDirPerm)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf(i18n.T("creating state dir: %w"), err)
	}

	states, err := store.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf(i18n.T("opening state: %w"), err)
	}

	i18n.Select(states.Snapshot().Language)

	tlsCert, fingerprint, err := cert.LoadOrCreate(dir)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf(i18n.T("tls certificate: %w"), err)
	}

	slog.Info(i18n.T("dns-home starting"), "version", version, "built", buildTime(), "tls_sha256", fingerprint)

	return states, tlsCert, nil
}

// optionalServers adds the proxies whose address is set.
func optionalServers(srvs *servers, proxyAddr, tlsProxyAddr string, states *store.Store, neigh *arp.NeighbourTable) {
	if proxyAddr != "" {
		// No read or write timeouts: proxied apps keep websockets open.
		srvs.proxy = &http.Server{Addr: proxyAddr, Handler: proxy.New(states, neigh), ReadHeaderTimeout: 5 * time.Second}
	}

	if tlsProxyAddr != "" {
		srvs.tlsProxy, srvs.tlsProxyAddr = proxy.NewTLS(states, neigh), tlsProxyAddr
	}
}

func newServers(cmd *cli.Command, dnsHandler dns.Handler, handler http.Handler, tlsCert tls.Certificate) *servers {
	dnsAddr := cmd.String("dns-addr")
	httpsAddr := cmd.String("https-addr")

	srvs := &servers{
		udp: &dns.Server{Addr: dnsAddr, Net: "udp", Handler: dnsHandler},
		tcp: &dns.Server{Addr: dnsAddr, Net: "tcp", Handler: dnsHandler},
		https: &http.Server{
			Addr:              httpsAddr,
			Handler:           handler,
			TLSConfig:         &tls.Config{Certificates: []tls.Certificate{tlsCert}, MinVersion: tls.VersionTLS12},
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		},
	}

	if addr := cmd.String("http-addr"); addr != "" {
		srvs.redirect = &http.Server{
			Addr:              addr,
			Handler:           web.RedirectToHTTPS(httpsAddr),
			ReadHeaderTimeout: 5 * time.Second,
		}
	}

	return srvs
}

// serveProxy runs the web app proxy. A failure is logged, not fatal: DNS matters more than
// the proxy, and an update must not take DNS down because port 80 is busy.
func (srvs *servers) serveProxy(lis service.Listener) {
	err := srvs.proxy.ListenAndServe()
	if !errors.Is(err, http.ErrServerClosed) {
		slog.Warn(i18n.T("web app proxy is down, names with a port won't work"), "error", lis.ListenError(err))
	}
}

// serveTLSProxy runs the HTTPS app proxy until ctx is cancelled. Like serveProxy, a failure is
// logged, not fatal.
func (srvs *servers) serveTLSProxy(ctx context.Context, lis service.Listener) {
	err := srvs.tlsProxy.ListenAndServe(ctx, lis.Addr)
	if err != nil {
		slog.Warn(i18n.T("HTTPS app proxy is down, HTTPS names need their port"), "error", lis.ListenError(err))
	}
}

// run serves until ctx is cancelled or a server fails, then shuts everything down.
func (srvs *servers) run(ctx context.Context, dnsAddr, httpsAddr string) error {
	ctx, cancel := context.WithCancel(ctx) // stops the TLS proxy when another server fails
	defer cancel()

	errc := make(chan error, 4)
	lis := service.Listeners(service.Addrs{
		DNS: dnsAddr, HTTPS: httpsAddr, HTTP: optionalAddr(srvs.redirect), Proxy: optionalAddr(srvs.proxy), TLSProxy: srvs.tlsProxyAddr,
	})

	go func() { errc <- lis[0].ListenError(srvs.udp.ListenAndServe()) }()
	go func() { errc <- lis[1].ListenError(srvs.tcp.ListenAndServe()) }()
	go func() { errc <- lis[2].ListenError(srvs.https.ListenAndServeTLS("", "")) }()

	if srvs.redirect != nil {
		go func() { errc <- listenerFor(lis, "--http-addr").ListenError(srvs.redirect.ListenAndServe()) }()
	}

	if srvs.proxy != nil {
		go srvs.serveProxy(listenerFor(lis, "--proxy-addr"))
	}

	if srvs.tlsProxy != nil {
		go srvs.serveTLSProxy(ctx, listenerFor(lis, "--tls-proxy-addr"))
	}

	slog.Info(i18n.T("listening"), "dns", dnsAddr, "web_ui", "https://"+httpsAddr)

	var err error

	select {
	case <-ctx.Done():
	case err = <-errc:
	}

	cancel()
	srvs.shutdown(context.WithoutCancel(ctx))

	if err == nil || errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return fmt.Errorf(i18n.T("serving: %w"), err)
}

// shutdown stops every server, giving open connections up to shutdownTimeout to finish.
func (srvs *servers) shutdown(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()

	_ = srvs.udp.ShutdownContext(ctx)
	_ = srvs.tcp.ShutdownContext(ctx)

	for _, srv := range []*http.Server{srvs.https, srvs.redirect, srvs.proxy} {
		if srv != nil {
			_ = srv.Shutdown(ctx)
		}
	}
}

// listenerFor returns the listener set by flag; for an optional one, which is on.
func listenerFor(lis []service.Listener, flag string) service.Listener {
	return lis[slices.IndexFunc(lis, func(one service.Listener) bool { return one.Flag == flag })]
}

// optionalAddr is the address of a server that may be turned off (nil), or "" when it is.
func optionalAddr(srv *http.Server) string {
	if srv == nil {
		return ""
	}

	return srv.Addr
}

// buildTime returns the commit time Go stamps into the binary (vcs.time), or "unknown" for builds
// outside a git checkout such as go run.
func buildTime() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}

	return vcsTime(info.Settings)
}

// vcsTime returns the vcs.time build setting, or "unknown".
func vcsTime(settings []debug.BuildSetting) string {
	for _, setting := range settings {
		if setting.Key == "vcs.time" {
			return setting.Value
		}
	}

	return "unknown"
}
