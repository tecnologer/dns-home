package service

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/cert"
)

func TestValidateInstallFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		httpsAddr string
		httpAddr  string
		proxyAddr string
		wantPort  string
	}{
		{
			name:      "defaults",
			httpsAddr: ":8443",
			httpAddr:  ":8080",
			proxyAddr: ":80",
			wantPort:  "8443",
		},
		{
			name:      "optional_listeners_off",
			httpsAddr: "192.168.1.5:443",
			wantPort:  "443",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			port, err := validateInstallFlags("/var/lib/dns-home", test.httpsAddr, test.httpAddr, test.proxyAddr)
			require.NoError(t, err)
			assert.Equal(t, test.wantPort, port)
		})
	}
}

func TestValidateInstallFlagsRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		stateDir  string
		httpsAddr string
		httpAddr  string
		proxyAddr string
		wantErr   string
	}{
		{
			name:      "relative_state_dir",
			stateDir:  "state",
			httpsAddr: ":8443",
			wantErr:   `--state-dir must be an absolute path without spaces, quotes or %: "state"`,
		},
		{
			name:      "state_dir_with_space",
			stateDir:  "/var/lib/dns home",
			httpsAddr: ":8443",
			wantErr:   `--state-dir must be an absolute path without spaces, quotes or %: "/var/lib/dns home"`,
		},
		{
			name:      "https_without_port",
			httpsAddr: "8443",
			wantErr:   `invalid --https-addr "8443", expected something like :8443: address 8443: missing port in address`,
		},
		{
			name:      "https_with_quote",
			httpsAddr: `"x:8443`,
			wantErr:   `invalid --https-addr "\"x:8443", expected something like :8443`,
		},
		{
			name:      "http_without_port",
			httpsAddr: ":8443",
			httpAddr:  "8080",
			wantErr:   `invalid --http-addr "8080", expected something like :8080, or --http-addr= to turn it off`,
		},
		{
			name:      "http_with_percent",
			httpsAddr: ":8443",
			httpAddr:  "%x:8080",
			wantErr:   `invalid --http-addr "%x:8080", expected something like :8080, or --http-addr= to turn it off`,
		},
		{
			name:      "proxy_without_port",
			httpsAddr: ":8443",
			proxyAddr: "80",
			wantErr:   `invalid --proxy-addr "80", expected something like :80, or --proxy-addr= to turn it off`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := validateInstallFlags(cmp.Or(test.stateDir, "/var/lib/dns-home"), test.httpsAddr, test.httpAddr, test.proxyAddr)
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestReplaceFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dns-home")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))

	require.NoError(t, ReplaceFile(path, strings.NewReader("new")))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the binary must stay executable")

	assert.NoFileExists(t, path+".new")
}

func TestReplaceFileRejects(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missingDir := filepath.Join(dir, "missing", "dns-home")
	target := filepath.Join(dir, "target") // a non-empty directory can't be renamed over
	require.NoError(t, os.MkdirAll(filepath.Join(target, "child"), 0o700))

	tests := []struct {
		name    string
		path    string
		wantErr string
	}{
		{
			name:    "directory_missing",
			path:    missingDir,
			wantErr: "creating " + missingDir + ".new: open " + missingDir + ".new: no such file or directory",
		},
		{
			name:    "target_is_a_directory",
			path:    target,
			wantErr: "replacing " + target + ": rename " + target + ".new " + target + ": file exists",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := ReplaceFile(test.path, strings.NewReader("new"))
			require.EqualError(t, err, test.wantErr)
			assert.NoFileExists(t, test.path+".new", "the temp file must be cleaned up")
		})
	}
}

func TestWaitForFingerprint(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, want, err := cert.LoadOrCreate(dir)
	require.NoError(t, err)

	assert.Equal(t, want, waitForFingerprint(t.Context(), filepath.Join(dir, "cert.pem")))
}

func TestWaitForFingerprintGivesUp(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	notPEM := filepath.Join(dir, "cert.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("not a certificate"), 0o600))

	tests := []struct {
		name string
		path string
	}{
		{
			name: "no_certificate_yet",
			path: filepath.Join(dir, "missing.pem"),
		},
		{
			name: "not_pem",
			path: notPEM,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 2*certWaitGap)
			defer cancel()

			start := time.Now()

			assert.Empty(t, waitForFingerprint(ctx, test.path))
			assert.Less(t, time.Since(start), certWaitTries*certWaitGap, "must stop when ctx ends")
		})
	}
}

func TestPurgeRefusesForeignDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	keep := filepath.Join(dir, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("x"), 0o600))

	err := purge(t.Context(), dir)
	require.EqualError(t, err, "refusing to delete "+dir+": it doesn't look like a dns-home state directory")
	assert.FileExists(t, keep)
}

func TestPurgeRemovesStateDirectory(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte("{}"), 0o600))

	// A cancelled context keeps exec from starting userdel.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.NoError(t, purge(ctx, dir))
	assert.NoDirExists(t, dir)
}

func TestRunCmd(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		args    []string
		wantErr string
	}{
		{
			name:    "success",
			command: "true",
		},
		{
			name:    "failure_names_the_command",
			command: "false",
			args:    []string{"--flag", "value"},
			wantErr: "false --flag value: exit status 1",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := RunCmd(t.Context(), test.command, test.args...)
			if test.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.EqualError(t, err, test.wantErr)
		})
	}
}
