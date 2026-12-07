package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSign(t *testing.T) {
	t.Parallel()

	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 1
	priv := ed25519.NewKeyFromSeed(seed)

	file := filepath.Join(t.TempDir(), "checksums.txt")
	data := []byte("abc  dns-home-linux-arm64\n")
	require.NoError(t, os.WriteFile(file, data, 0o600))

	err := newCommand().Run(t.Context(), []string{"sign", "sign", "--key", base64.StdEncoding.EncodeToString(seed), file})
	require.NoError(t, err)

	sig, err := os.ReadFile(file + ".sig")
	require.NoError(t, err)
	assert.True(t, ed25519.Verify(ed25519.PublicKey(priv[ed25519.SeedSize:]), data, sig), "signature must verify with the matching public key")
}

func TestSignRejects(t *testing.T) {
	t.Parallel()

	validKey := base64.StdEncoding.EncodeToString(make([]byte, ed25519.SeedSize))
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.txt")

	blocked := filepath.Join(dir, "blocked.txt") // blocked.txt.sig is a directory
	require.NoError(t, os.WriteFile(blocked, []byte("data"), 0o600))
	require.NoError(t, os.Mkdir(blocked+".sig", 0o700))

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing_file_argument",
			args:    []string{"--key", validKey},
			wantErr: "missing FILE argument",
		},
		{
			name:    "key_empty",
			args:    []string{"--key", "", missing},
			wantErr: "--key is empty: is the RELEASE_SIGNING_KEY secret set?",
		},
		{
			name:    "key_not_base64",
			args:    []string{"--key", "not base64!", missing},
			wantErr: "--key must be the base64 private key printed by genkey",
		},
		{
			name:    "key_wrong_size",
			args:    []string{"--key", base64.StdEncoding.EncodeToString([]byte("short")), missing},
			wantErr: "--key must be the base64 private key printed by genkey",
		},
		{
			name:    "file_unreadable",
			args:    []string{"--key", validKey, missing},
			wantErr: "reading " + missing + ": open " + missing + ": no such file or directory",
		},
		{
			name:    "signature_unwritable",
			args:    []string{"--key", validKey, blocked},
			wantErr: "writing signature: open " + blocked + ".sig: is a directory",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := newCommand().Run(t.Context(), append([]string{"sign", "sign"}, test.args...))
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestSignRequiresKey(t *testing.T) {
	t.Setenv("RELEASE_SIGNING_KEY", "")
	require.NoError(t, os.Unsetenv("RELEASE_SIGNING_KEY"))

	err := newCommand().Run(t.Context(), []string{"sign", "sign", filepath.Join(t.TempDir(), "checksums.txt")})
	require.EqualError(t, err, `Required flag "key" not set`)
}
