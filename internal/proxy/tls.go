package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"time"

	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	helloTimeout  = 5 * time.Second
	dialTimeout   = 5 * time.Second
	acceptBackoff = 100 * time.Millisecond
)

// errHelloRead stops the handshake once the ClientHello has been read: the proxy only
// needs its server name, never a TLS session of its own.
var errHelloRead = errors.New("client hello read")

// TLSProxy forwards TLS connections for HTTPS services, picking the device from the
// ClientHello's server name (SNI). It never decrypts anything, so it needs no certificates:
// the device answers the handshake itself.
type TLSProxy struct {
	store *store.Store
	arp   *arp.NeighbourTable
}

func NewTLS(db *store.Store, neigh *arp.NeighbourTable) *TLSProxy {
	return &TLSProxy{store: db, arp: neigh}
}

// ListenAndServe listens on addr and serves until ctx is cancelled.
func (prx *TLSProxy) ListenAndServe(ctx context.Context, addr string) error {
	var config net.ListenConfig

	listener, err := config.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf(i18n.T("listening: %w"), err)
	}

	return prx.Serve(ctx, listener)
}

// Serve accepts connections on listener until ctx is cancelled, then closes it.
// Connections already forwarded run until either side closes them.
func (prx *TLSProxy) Serve(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	for {
		conn, err := listener.Accept()

		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, net.ErrClosed):
			return fmt.Errorf(i18n.T("accepting: %w"), err)
		case err != nil: // e.g. out of file descriptors: wait instead of spinning
			slog.Warn(i18n.T("tls proxy: accept failed"), "error", err)
			time.Sleep(acceptBackoff)
		default:
			go prx.handle(ctx, conn)
		}
	}
}

// handle forwards client to the HTTPS service its ClientHello names, or hangs up.
func (prx *TLSProxy) handle(ctx context.Context, client net.Conn) {
	defer func() { _ = client.Close() }()

	_ = client.SetReadDeadline(time.Now().Add(helloTimeout))

	name, hello, err := readClientHello(ctx, client)
	if err != nil {
		return
	}

	_ = client.SetReadDeadline(time.Time{})

	backend, err := prx.dial(ctx, name)
	if err != nil {
		slog.Debug(i18n.T("tls proxy: not forwarding"), "server_name", name, "error", err)
		return
	}

	defer func() { _ = backend.Close() }()

	_, err = backend.Write(hello)
	if err != nil {
		return
	}

	pipe(client, backend)
}

// dial connects to the HTTPS service called name.
func (prx *TLSProxy) dial(ctx context.Context, name string) (net.Conn, error) {
	dev, _ := prx.store.Snapshot().Lookup(name)
	if !dev.TLS { // also when nothing has that name: Lookup's zero Device isn't TLS
		return nil, errors.New(i18n.T("no HTTPS service has that name"))
	}

	addr, found := dev.Addr(prx.arp.Lookup)
	if !found {
		return nil, errors.New(i18n.T("device is not on the network"))
	}

	dialer := net.Dialer{Timeout: dialTimeout}

	conn, err := dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(addr, dev.Port).String())
	if err != nil {
		return nil, fmt.Errorf(i18n.T("connecting to %s: %w"), dev.Name, err)
	}

	return conn, nil
}

// readClientHello reads conn's ClientHello with crypto/tls, and returns its server name and
// every byte read, so they can be replayed to the device.
func readClientHello(ctx context.Context, conn net.Conn) (string, []byte, error) {
	var (
		read bytes.Buffer
		name string
	)

	server := tls.Server(helloConn{Conn: conn, reader: io.TeeReader(conn, &read)}, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			name = hello.ServerName
			return nil, errHelloRead
		},
	})

	err := server.HandshakeContext(ctx)
	if !errors.Is(err, errHelloRead) {
		return "", nil, fmt.Errorf(i18n.T("reading client hello: %w"), err)
	}

	return name, read.Bytes(), nil
}

// helloConn lets crypto/tls read a connection, recording what it reads, but not write to it,
// so the alert it sends on abort never reaches the client.
type helloConn struct {
	net.Conn

	reader io.Reader
}

func (conn helloConn) Read(buf []byte) (int, error) {
	return conn.reader.Read(buf) //nolint:wrapcheck // crypto/tls needs io.EOF as is
}

func (helloConn) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

// pipe copies both ways until both directions are done; each side's EOF is passed on as a
// half-close, so a client that stops sending still gets the rest of the answer.
func pipe(client, backend net.Conn) {
	done := make(chan struct{})

	go func() {
		copyThenCloseWrite(backend, client)
		close(done)
	}()

	copyThenCloseWrite(client, backend)
	<-done
}

// copyThenCloseWrite copies src to dst, then tells dst nothing more is coming.
func copyThenCloseWrite(dst, src net.Conn) {
	_, _ = io.Copy(dst, src)

	if conn, ok := dst.(interface{ CloseWrite() error }); ok {
		_ = conn.CloseWrite()
		return
	}

	_ = dst.Close()
}
