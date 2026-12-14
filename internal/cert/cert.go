package cert

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
)

const (
	certValidYears = 2
	serialBits     = 128
	certOrg        = "dns-home"
)

// LoadOrCreate returns the web UI certificate, creating a self-signed one on first run.
func LoadOrCreate(dir string) (tls.Certificate, string, error) {
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		return cert, Fingerprint(cert.Certificate[0]), nil
	}

	certPEM, keyPEM, err := newSelfSigned()
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf(i18n.T("generating a self-signed certificate: %w"), err)
	}

	err = os.WriteFile(keyPath, keyPEM, 0o600)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf(i18n.T("writing key: %w"), err)
	}

	err = os.WriteFile(certPath, certPEM, 0o644)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf(i18n.T("writing certificate: %w"), err)
	}

	cert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf(i18n.T("loading new certificate: %w"), err)
	}

	return cert, Fingerprint(cert.Certificate[0]), nil
}

// newSelfSigned returns a PEM certificate and key for this host's names and IPs.
func newSelfSigned() ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf(i18n.T("generating key: %w"), err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, nil, fmt.Errorf(i18n.T("generating serial: %w"), err)
	}

	host, _ := os.Hostname()
	if host == "" {
		host = certOrg
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{certOrg}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(certValidYears, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{host, host + ".local", "localhost"},
		IPAddresses:  localIPs(),
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf(i18n.T("creating certificate: %w"), err)
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf(i18n.T("encoding key: %w"), err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return certPEM, keyPEM, nil
}

// Fingerprint formats a SHA-256 certificate fingerprint the way browsers show it (AB:CD:...).
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	encoded := strings.ToUpper(hex.EncodeToString(sum[:]))

	pairs := make([]string, 0, len(sum))
	for idx := 0; idx < len(encoded); idx += 2 {
		pairs = append(pairs, encoded[idx:idx+2])
	}

	return strings.Join(pairs, ":")
}

func localIPs() []net.IP {
	var ips []net.IP

	addrs, _ := net.InterfaceAddrs()
	for _, addr := range addrs {
		if ipNet, isNet := addr.(*net.IPNet); isNet {
			ips = append(ips, ipNet.IP)
		}
	}

	return ips
}

// routeProbe is any address outside the LAN, so the route to it is the default route. It's
// TEST-NET-1 (RFC 5737): never contacted, since connecting a UDP socket sends nothing.
const routeProbe = "192.0.2.1:53"

// LANIP returns this machine's IPv4 address on the network its default route uses, the one
// the router is on, for printing URLs and telling the user what to give the router. Without a
// default route it falls back to the first LAN-looking address. The first address alone isn't
// enough: Docker bridges are often listed before the real network card.
func LANIP(ctx context.Context) string {
	addr, err := localAddrToward(ctx, routeProbe)
	if err == nil && addr.Is4() && !addr.IsLoopback() {
		return addr.String()
	}

	return firstLANIPv4(localIPs())
}

// localAddrToward returns the source address the kernel would use to reach target.
func localAddrToward(ctx context.Context, target string) (netip.Addr, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", target)
	if err != nil {
		return netip.Addr{}, fmt.Errorf(i18n.T("finding the route to %s: %w"), target, err)
	}

	defer func() { _ = conn.Close() }()

	addrPort, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		return netip.Addr{}, fmt.Errorf(i18n.T("reading the local address: %w"), err)
	}

	return addrPort.Addr().Unmap(), nil
}

// firstLANIPv4 returns the first IPv4 address in ips that is neither loopback nor link-local, or "localhost".
func firstLANIPv4(ips []net.IP) string {
	for _, addr := range ips {
		if ip4 := addr.To4(); ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
			return ip4.String()
		}
	}

	return "localhost"
}
