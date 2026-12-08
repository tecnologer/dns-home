package cert

import (
	"cmp"
	"crypto/x509"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadOrCreate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	created, fingerprint, err := LoadOrCreate(dir)
	require.NoError(t, err)
	assert.Equal(t, Fingerprint(created.Certificate[0]), fingerprint)
	assert.Len(t, fingerprint, 32*3-1, "32 hex pairs joined by colons")

	leaf, err := x509.ParseCertificate(created.Certificate[0])
	require.NoError(t, err)
	assert.Contains(t, leaf.DNSNames, "localhost")
	assert.Equal(t, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, leaf.ExtKeyUsage)

	host, _ := os.Hostname()
	assert.Equal(t, cmp.Or(host, certOrg), leaf.Subject.CommonName)

	now := time.Now()
	assert.WithinDuration(t, now.Add(-time.Hour), leaf.NotBefore, time.Minute, "valid from an hour ago, for clock skew")
	assert.WithinDuration(t, now.AddDate(certValidYears, 0, 0), leaf.NotAfter, time.Minute)

	keyInfo, err := os.Stat(filepath.Join(dir, "key.pem"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), keyInfo.Mode().Perm(), "the private key must be owner-only")

	_, again, err := LoadOrCreate(dir)
	require.NoError(t, err)
	assert.Equal(t, fingerprint, again, "a second start must reuse the certificate")
}

func TestLoadOrCreateRejects(t *testing.T) {
	t.Parallel()

	_, _, err := LoadOrCreate(filepath.Join(t.TempDir(), "missing"))
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.ErrorContains(t, err, "writing key: ")
}

func TestLocalAddrToward(t *testing.T) {
	t.Parallel()

	addr, err := localAddrToward(t.Context(), "127.0.0.1:53")
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", addr.String(), "the source address the kernel picks for that route")
}

func TestFirstLANIPv4(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ips  []string
		want string
	}{
		{
			name: "skips_loopback_link_local_and_ipv6",
			ips:  []string{"127.0.0.1", "169.254.1.2", "fd00::1", "192.168.1.5", "10.0.0.1"},
			want: "192.168.1.5",
		},
		{
			name: "no_lan_address",
			ips:  []string{"127.0.0.1", "::1"},
			want: "localhost",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ips := make([]net.IP, 0, len(test.ips))
			for _, ip := range test.ips {
				ips = append(ips, net.ParseIP(ip))
			}

			assert.Equal(t, test.want, firstLANIPv4(ips))
		})
	}
}
