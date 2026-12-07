package update

import (
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAsset = "dns-home-linux-arm64"

// signedRelease is a release signed with a fresh key, for verifyRelease tests.
type signedRelease struct {
	pub  ed25519.PublicKey
	sums []byte
	sig  []byte
	bin  []byte
}

func TestVerifyRelease(t *testing.T) {
	t.Parallel()

	rel := newSignedRelease(t)

	require.NoError(t, verifyRelease(rel.pub, rel.sums, rel.sig, testAsset, rel.bin))
}

func TestVerifyReleaseRejects(t *testing.T) {
	t.Parallel()

	rel := newSignedRelease(t)

	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	tests := []struct {
		name    string
		pub     ed25519.PublicKey
		sums    []byte
		asset   string // empty = testAsset
		bin     []byte
		wantErr string
	}{
		{
			name:    "no_key_built_in",
			sums:    rel.sums,
			bin:     rel.bin,
			wantErr: "this build has no release signing key; reinstall with install.sh",
		},
		{
			name:    "wrong_key",
			pub:     otherPub,
			sums:    rel.sums,
			bin:     rel.bin,
			wantErr: "checksums.txt signature is invalid",
		},
		{
			name:    "tampered_checksums",
			pub:     rel.pub,
			sums:    []byte(hex.EncodeToString(make([]byte, sha256.Size)) + "  " + testAsset + "\n"),
			bin:     rel.bin,
			wantErr: "checksums.txt signature is invalid",
		},
		{
			name:    "asset_not_listed",
			pub:     rel.pub,
			sums:    rel.sums,
			asset:   "dns-home-linux-amd64",
			bin:     rel.bin,
			wantErr: "dns-home-linux-amd64 is not listed in checksums.txt",
		},
		{
			name:    "tampered_binary",
			pub:     rel.pub,
			sums:    rel.sums,
			bin:     []byte("evil"),
			wantErr: testAsset + " checksum mismatch",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := verifyRelease(test.pub, test.sums, rel.sig, cmp.Or(test.asset, testAsset), test.bin)
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestNewer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		latest  string
		current string
	}{
		{
			name:    "patch_bump",
			latest:  "v1.2.3",
			current: "v1.2.2",
		},
		{
			name:    "numeric_not_lexical",
			latest:  "v1.10.0",
			current: "v1.9.9",
		},
		{
			name:    "dev_build",
			latest:  "v0.1.0",
			current: "dev",
		},
		{
			name:    "prerelease_suffix",
			latest:  "v1.3.0-rc1",
			current: "v1.2.0",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.True(t, Newer(test.latest, test.current))
		})
	}
}

func TestNewerNotNewer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		latest  string
		current string
	}{
		{
			name:    "same_version",
			latest:  "v1.2.3",
			current: "v1.2.3",
		},
		{
			name:    "older_release",
			latest:  "v1.2.3",
			current: "v2.0.0",
		},
		{
			name:    "invalid_tag",
			latest:  "garbage",
			current: "v1.0.0",
		},
		{
			name:    "empty_tag",
			latest:  "",
			current: "dev",
		},
		{
			name:    "non_numeric_part",
			latest:  "v9.x.0",
			current: "v1.0.0",
		},
		{
			name:    "negative_part",
			latest:  "v9.-1.0",
			current: "v1.0.0",
		},
		{
			name:    "two_parts",
			latest:  "v9.1",
			current: "dev",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.False(t, Newer(test.latest, test.current))
		})
	}
}

func TestDownload(t *testing.T) {
	t.Parallel()

	agents := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		agents <- req.Header.Get("User-Agent")

		_, _ = io.WriteString(writer, "release body")
	}))
	t.Cleanup(srv.Close)

	body, err := download(t.Context(), srv.URL+"/asset", "v1.2.3")
	require.NoError(t, err)
	assert.Equal(t, "release body", string(body))
	assert.Equal(t, "dns-home/v1.2.3", <-agents, "the version goes in the User-Agent")
}

func TestDownloadRejects(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	tests := []struct {
		name    string
		url     string
		wantErr string
	}{
		{
			name:    "not_found",
			url:     srv.URL + "/missing",
			wantErr: "GET " + srv.URL + "/missing: 404 Not Found",
		},
		{
			name:    "server_down",
			url:     closed.URL + "/asset",
			wantErr: "GET " + closed.URL + "/asset: ",
		},
		{
			name:    "bad_url",
			url:     "http://bad host/",
			wantErr: "building request: ",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			body, err := download(t.Context(), test.url, "dev")
			require.ErrorContains(t, err, test.wantErr)
			assert.Nil(t, body)
		})
	}
}

func newSignedRelease(t *testing.T) signedRelease {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	bin := []byte("binary contents")
	sum := sha256.Sum256(bin)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + testAsset + "\n")

	return signedRelease{
		pub:  pub,
		sums: sums,
		sig:  ed25519.Sign(priv, sums),
		bin:  bin,
	}
}
