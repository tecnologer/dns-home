package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestRedirectToHTTPS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		httpsAddr string
		host      string
		path      string
		want      string
	}{
		{
			name:      "host_with_port",
			httpsAddr: ":8443",
			host:      "pi.home.arpa:8080",
			path:      "/devices",
			want:      "https://pi.home.arpa:8443/devices",
		},
		{
			name:      "host_without_port",
			httpsAddr: "0.0.0.0:443",
			host:      "192.168.1.5",
			path:      "/",
			want:      "https://192.168.1.5:443/",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+test.host+test.path+"?drop=me", nil)
			rec := httptest.NewRecorder()

			RedirectToHTTPS(test.httpsAddr).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusMovedPermanently, rec.Code)
			assert.Equal(t, test.want, rec.Header().Get("Location"))
		})
	}
}

func TestWebSetupOnlyFromLocalNetwork(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		remoteAddr string
		wantStatus int
	}{
		{
			name:       "public_ip",
			remoteAddr: "203.0.113.7:51000",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "private_ip",
			remoteAddr: "192.168.1.20:51000",
			wantStatus: http.StatusOK,
		},
		{
			name:       "link_local",
			remoteAddr: "169.254.10.1:51000",
			wantStatus: http.StatusOK,
		},
		{
			name:       "ipv4_mapped_private",
			remoteAddr: "[::ffff:10.0.0.2]:51000",
			wantStatus: http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			require.NoError(t, err)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://pi.home.arpa/setup", nil)
			req.RemoteAddr = test.remoteAddr
			rec := httptest.NewRecorder()

			New(states, arp.New(os.DevNull), "dev", t.TempDir(), false, nil, func() string { return "" }, nil).Handler().ServeHTTP(rec, req)

			assert.Equal(t, test.wantStatus, rec.Code)
		})
	}
}
