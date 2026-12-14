package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/service"
	"github.com/urfave/cli/v3"
)

const (
	repo            = "tecnologer/dns-home"
	downloadTimeout = 2 * time.Minute
	maxDownload     = 100 << 20
	restartSettle   = 3 * time.Second
	versionParts    = 3
	checksumFields  = 2
)

// releasePublicKey verifies the signature on each release's checksums.txt.
// Generate the pair with `go run ./cmd/sign genkey`, paste the public key here and
// store the private key in the RELEASE_SIGNING_KEY GitHub secret.
const releasePublicKey = "ZHhe2DGOPhX0DQY28iwGKClfVVu8maDaGQ/NCI+Lmkk="

// release is a downloaded and verified release binary.
type release struct {
	tag string
	bin []byte
}

// Run is the update command: it installs the latest release if it is newer than this build.
func Run(ctx context.Context, cmd *cli.Command) error {
	version := cmd.Root().Version

	tag, err := LatestRelease(ctx, version)
	if err != nil {
		return fmt.Errorf(i18n.T("checking for updates: %w"), err)
	}

	if !Newer(tag, version) {
		_, _ = fmt.Fprintf(os.Stdout, i18n.T("dns-home %s is up to date\n"), version)
		return nil
	}

	if cmd.Bool("check") {
		_, _ = fmt.Fprintf(os.Stdout, i18n.T("update available: %s -> %s (run: sudo dns-home update)\n"), version, tag)
		return nil
	}

	err = service.RequireRoot()
	if err != nil {
		return fmt.Errorf(i18n.T("update: %w"), err)
	}

	rel, err := fetchRelease(ctx, tag, version)
	if err != nil {
		return fmt.Errorf(i18n.T("fetching %s: %w"), tag, err)
	}

	err = swapBinary(ctx, rel.bin, version)
	if err != nil {
		return fmt.Errorf(i18n.T("installing %s: %w"), tag, err)
	}

	_, _ = fmt.Fprintf(os.Stdout, i18n.T("updated %s -> %s\n"), version, rel.tag)

	return nil
}

// fetchRelease downloads the binary for this architecture and verifies it against the signed checksums.
func fetchRelease(ctx context.Context, tag, version string) (release, error) {
	pub, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil {
		return release{}, fmt.Errorf(i18n.T("built-in release public key: %w"), err)
	}

	asset := "dns-home-linux-" + runtime.GOARCH
	base := fmt.Sprintf("https://github.com/%s/releases/download/%s/", repo, tag)

	files := map[string][]byte{"checksums.txt": nil, "checksums.txt.sig": nil, asset: nil}
	for name := range files {
		files[name], err = download(ctx, base+name, version)
		if err != nil {
			return release{}, fmt.Errorf(i18n.T("downloading %s: %w"), name, err)
		}
	}

	err = verifyRelease(pub, files["checksums.txt"], files["checksums.txt.sig"], asset, files[asset])
	if err != nil {
		return release{}, fmt.Errorf(i18n.T("refusing to install %s: %w"), tag, err)
	}

	return release{tag: tag, bin: files[asset]}, nil
}

// swapBinary installs bin over service.BinPath and restarts the service, rolling back if it doesn't come up.
func swapBinary(ctx context.Context, bin []byte, version string) error {
	backup := service.BinPath + ".old"

	_ = os.Remove(backup) // leftover from an earlier failed update

	err := os.Link(service.BinPath, backup)
	if err != nil {
		return fmt.Errorf(i18n.T("backing up current binary: %w"), err)
	}

	err = service.ReplaceFile(service.BinPath, bytes.NewReader(bin))
	if err != nil {
		return fmt.Errorf(i18n.T("installing new binary: %w"), err)
	}

	err = restartAndCheck(ctx)
	if err != nil {
		rollbackErr := os.Rename(backup, service.BinPath)
		if rollbackErr != nil {
			return fmt.Errorf(i18n.T("new version failed (%w) and rollback failed: %w"), err, rollbackErr)
		}

		_ = service.RunCmd(ctx, "systemctl", "restart", service.Name)

		return fmt.Errorf(i18n.T("new version failed to start, rolled back to %s: %w"), version, err)
	}

	_ = os.Remove(backup)

	return nil
}

func restartAndCheck(ctx context.Context) error {
	err := service.RunCmd(ctx, "systemctl", "restart", service.Name)
	if err != nil {
		return fmt.Errorf(i18n.T("restarting: %w"), err)
	}

	select {
	case <-ctx.Done():
		return fmt.Errorf(i18n.T("waiting for restart: %w"), ctx.Err())
	case <-time.After(restartSettle):
	}

	err = service.RunCmd(ctx, "systemctl", "is-active", "--quiet", service.Name)
	if err != nil {
		return fmt.Errorf(i18n.T("checking service: %w"), err)
	}

	return nil
}

// verifyRelease checks the ed25519 signature on checksums.txt, then the asset's sha256 in it.
func verifyRelease(pub ed25519.PublicKey, sums, sig []byte, asset string, bin []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New(i18n.T("this build has no release signing key; reinstall with install.sh"))
	}

	if !ed25519.Verify(pub, sums, sig) {
		return errors.New(i18n.T("checksums.txt signature is invalid"))
	}

	var want string

	for line := range strings.Lines(string(sums)) {
		fields := strings.Fields(line)
		if len(fields) == checksumFields && strings.TrimPrefix(fields[1], "*") == asset {
			want = fields[0]
		}
	}

	if want == "" {
		return fmt.Errorf(i18n.T("%s is not listed in checksums.txt"), asset)
	}

	got := sha256.Sum256(bin)
	if hex.EncodeToString(got[:]) != strings.ToLower(want) {
		return fmt.Errorf(i18n.T("%s checksum mismatch"), asset)
	}

	return nil
}

// LatestRelease returns the tag of the newest GitHub release. version goes in the User-Agent.
func LatestRelease(ctx context.Context, version string) (string, error) {
	body, err := download(ctx, fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo), version)
	if err != nil {
		return "", fmt.Errorf(i18n.T("asking GitHub for the latest release: %w"), err)
	}

	var rel struct {
		TagName string `json:"tag_name"`
	}

	err = json.Unmarshal(body, &rel)
	if err != nil {
		return "", fmt.Errorf(i18n.T("decoding release: %w"), err)
	}

	return rel.TagName, nil
}

func download(ctx context.Context, url, version string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("building request: %w"), err)
	}

	req.Header.Set("User-Agent", "dns-home/"+version)

	client := &http.Client{Timeout: downloadTimeout}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload))
	if err != nil {
		return nil, fmt.Errorf(i18n.T("reading %s: %w"), url, err)
	}

	return body, nil
}

// Newer reports whether release tag latest (vX.Y.Z) is newer than current.
// A non-release current version ("dev") counts as 0.0.0.
func Newer(latest, current string) bool {
	latestV, valid := parseVersion(latest)
	if !valid {
		return false
	}

	currentV, _ := parseVersion(current)

	return slices.Compare(latestV[:], currentV[:]) > 0
}

func parseVersion(tag string) ([versionParts]int, bool) {
	var out [versionParts]int

	parts := strings.SplitN(strings.TrimPrefix(tag, "v"), ".", versionParts)
	if len(parts) != versionParts {
		return out, false
	}

	for idx, part := range parts {
		part, _, _ = strings.Cut(part, "-")

		num, err := strconv.Atoi(part)
		if err != nil || num < 0 {
			return out, false
		}

		out[idx] = num
	}

	return out, true
}
