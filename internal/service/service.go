package service

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tecnologer/dns-home/internal/cert"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
	"github.com/urfave/cli/v3"
)

const (
	BinPath  = "/usr/local/bin/dns-home"
	unitPath = "/etc/systemd/system/dns-home.service"
	// The web UI can't replace the binary, so it creates updateTriggerName in the state dir;
	// the path unit sees it and starts the update unit, which runs `dns-home update` as root.
	updatePathUnitPath    = "/etc/systemd/system/dns-home-update.path"
	updateServiceUnitPath = "/etc/systemd/system/dns-home-update.service"
	updatePathUnit        = "dns-home-update.path"
	updateTriggerName     = "update-requested"
	resolvedDropIn        = "/etc/systemd/resolved.conf.d/dns-home.conf"
	resolvConf            = "/etc/resolv.conf"
	Name                  = "dns-home"
	User                  = "dns-home"
	unsafePathChar        = " \t\n\"'%\\"
	certWaitTries         = 20
	certWaitGap           = 500 * time.Millisecond
)

const unitTemplate = `[Unit]
Description=dns-home LAN DNS resolver
Wants=network-online.target
After=network-online.target

[Service]
User=%[1]s
Group=%[1]s
ExecStart=%[2]s serve --state-dir %[3]s --https-addr %[4]s --http-addr=%[5]s --proxy-addr=%[6]s --tls-proxy-addr=%[7]s
Restart=on-failure
RestartSec=2
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
StateDirectory=dns-home
StateDirectoryMode=0700
ReadWritePaths=%[3]s
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
`

const updatePathTemplate = `[Unit]
Description=Start a dns-home update when the web UI asks for one

[Path]
PathExists=%[1]s
Unit=dns-home-update.service

[Install]
WantedBy=multi-user.target
`

// The trigger is removed first: while it exists, the path unit would start the update again.
const updateServiceTemplate = `[Unit]
Description=Update dns-home to the latest release

[Service]
Type=oneshot
ExecStartPre=/bin/rm -f %[1]s
ExecStart=%[2]s update --state-dir %[3]s
`

// UpdateTrigger returns the file the web UI creates to start an update, or "" when install
// didn't set up the unit that watches for it.
func UpdateTrigger(stateDir string) string {
	_, err := os.Stat(updatePathUnitPath)
	if err != nil {
		return ""
	}

	return filepath.Join(stateDir, updateTriggerName)
}

// updateUnits returns the update units' contents by path.
func updateUnits(stateDir string) map[string]string {
	trigger := filepath.Join(stateDir, updateTriggerName)

	return map[string]string{
		updatePathUnitPath:    fmt.Sprintf(updatePathTemplate, trigger),
		updateServiceUnitPath: fmt.Sprintf(updateServiceTemplate, trigger, BinPath, stateDir),
	}
}

func Install(ctx context.Context, cmd *cli.Command) error {
	err := RequireRoot()
	if err != nil {
		return fmt.Errorf(i18n.T("install: %w"), err)
	}

	stateDir := cmd.String("state-dir")
	addrs := FlagAddrs(cmd)
	addrs.DNS = DefaultDNSAddr

	httpsPort, err := validateInstallFlags(stateDir, addrs)
	if err != nil {
		return fmt.Errorf(i18n.T("install: %w"), err)
	}

	err = preflight(ctx, addrs)
	if err != nil {
		return fmt.Errorf(i18n.T("install: %w"), err)
	}

	err = copySelf()
	if err != nil {
		return fmt.Errorf(i18n.T("installing binary: %w"), err)
	}

	err = prepareStateDir(ctx, stateDir)
	if err != nil {
		return fmt.Errorf(i18n.T("preparing %s: %w"), stateDir, err)
	}

	unit := fmt.Sprintf(unitTemplate, User, BinPath, stateDir, addrs.HTTPS, addrs.HTTP, addrs.Proxy, addrs.TLSProxy)

	units := updateUnits(stateDir)
	units[unitPath] = unit

	for path, content := range units {
		err = os.WriteFile(path, []byte(content), 0o644)
		if err != nil {
			return fmt.Errorf(i18n.T("writing %s: %w"), path, err)
		}
	}

	for _, args := range [][]string{{"daemon-reload"}, {"enable", Name}, {"restart", Name}, {"enable", "--now", updatePathUnit}} {
		err = RunCmd(ctx, "systemctl", args...)
		if err != nil {
			return fmt.Errorf(i18n.T("enabling the service: %w"), err)
		}
	}

	reportInstalled(ctx, stateDir, httpsPort)

	return nil
}

// validateInstallFlags rejects values that would break the generated unit file, and returns the HTTPS port.
func validateInstallFlags(stateDir string, addrs Addrs) (string, error) {
	httpsAddr := addrs.HTTPS

	if !filepath.IsAbs(stateDir) || strings.ContainsAny(stateDir, unsafePathChar) {
		return "", fmt.Errorf(i18n.T("--state-dir must be an absolute path without spaces, quotes or %%: %q"), stateDir)
	}

	_, httpsPort, err := net.SplitHostPort(httpsAddr)
	if err != nil {
		slog.Warn(i18n.T("invalid --https-addr"), "addr", httpsAddr, "error", err)

		return "", fmt.Errorf(i18n.T("invalid --https-addr %q, expected something like :8443: %w"), httpsAddr, err)
	}

	if strings.ContainsAny(httpsAddr, unsafePathChar) {
		return "", fmt.Errorf(i18n.T("invalid --https-addr %q, expected something like :8443"), httpsAddr)
	}

	for _, lis := range optionalListeners(addrs) {
		err := validOptionalAddr(lis)
		if err != nil {
			return "", fmt.Errorf(i18n.T("optional listener: %w"), err)
		}
	}

	return httpsPort, nil
}

// validOptionalAddr accepts host:port, or "" for a listener that is turned off.
func validOptionalAddr(lis Listener) error {
	if lis.Addr == "" {
		return nil
	}

	_, _, err := net.SplitHostPort(lis.Addr)
	if err != nil || strings.ContainsAny(lis.Addr, unsafePathChar) {
		return fmt.Errorf(i18n.T("invalid %s %q, expected something like %s, or %s= to turn it off"), lis.Flag, lis.Addr, lis.example, lis.Flag)
	}

	return nil
}

// preflight stops a previous install, frees port 53 from systemd-resolved, and checks that every port the
// service needs is free, so a taken port fails here with a clear message instead of in a restart loop.
func preflight(ctx context.Context, addrs Addrs) error {
	if isActive(ctx, Name) {
		err := RunCmd(ctx, "systemctl", "stop", Name)
		if err != nil {
			return fmt.Errorf(i18n.T("stopping the running service: %w"), err)
		}
	}

	err := freePort53(ctx)
	if err != nil {
		return fmt.Errorf(i18n.T("freeing port 53 from systemd-resolved: %w"), err)
	}

	var problems []error

	for _, lis := range Listeners(addrs) {
		err := lis.Check(ctx)
		if err != nil {
			problems = append(problems, err)
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf(i18n.T("nothing was installed, fix these ports first:\n%w"), errors.Join(problems...))
	}

	return nil
}

// prepareStateDir creates the service user and a state directory it owns.
func prepareStateDir(ctx context.Context, stateDir string) error {
	uid, gid, err := ensureUser(ctx)
	if err != nil {
		return fmt.Errorf(i18n.T("creating user %s: %w"), User, err)
	}

	err = os.MkdirAll(stateDir, 0o700)
	if err != nil {
		return fmt.Errorf(i18n.T("creating %s: %w"), stateDir, err)
	}

	err = os.Chown(stateDir, uid, gid)
	if err != nil {
		return fmt.Errorf(i18n.T("chown %s: %w"), stateDir, err)
	}

	return nil
}

func reportInstalled(ctx context.Context, stateDir, httpsPort string) {
	lanIP := cert.LANIP(ctx)

	_, _ = fmt.Fprint(os.Stdout, i18n.T("\ndns-home is installed and will start on every boot.\n\n"))
	_, _ = fmt.Fprintf(os.Stdout, i18n.T("Finish setup at: https://%s/setup\n"), net.JoinHostPort(lanIP, httpsPort))

	if fp := waitForFingerprint(ctx, filepath.Join(stateDir, "cert.pem")); fp != "" {
		_, _ = fmt.Fprintf(os.Stdout, i18n.T("Your browser will warn about the self-signed certificate. Its SHA-256 fingerprint is:\n  %s\n"), fp)
	}

	_, _ = fmt.Fprintf(os.Stdout, i18n.T("\nThen point your router's DHCP DNS server setting to %s.\n"), lanIP)
}

func Uninstall(ctx context.Context, cmd *cli.Command) error {
	err := RequireRoot()
	if err != nil {
		return fmt.Errorf(i18n.T("uninstall: %w"), err)
	}

	_ = RunCmd(ctx, "systemctl", "disable", "--now", updatePathUnit)
	_ = RunCmd(ctx, "systemctl", "disable", "--now", Name)

	for _, path := range []string{unitPath, updatePathUnitPath, updateServiceUnitPath, BinPath, BinPath + ".old"} {
		err := os.Remove(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf(i18n.T("removing %s: %w"), path, err)
		}
	}

	err = RunCmd(ctx, "systemctl", "daemon-reload")
	if err != nil {
		return fmt.Errorf(i18n.T("reloading systemd: %w"), err)
	}

	err = os.Remove(resolvedDropIn)
	if err == nil {
		_ = RunCmd(ctx, "systemctl", "restart", "systemd-resolved")
	}

	if !cmd.Bool("purge") {
		_, _ = fmt.Fprintln(os.Stdout, i18n.T("dns-home removed. Devices, admin account and certificate were kept; use --purge to delete them."))
		return nil
	}

	return purge(ctx, cmd.String("state-dir"))
}

// purge deletes the state directory and the service user.
func purge(ctx context.Context, stateDir string) error {
	_, err := os.Stat(filepath.Join(stateDir, "state.json"))
	if stateDir != store.DefaultStateDir && err != nil {
		return fmt.Errorf(i18n.T("refusing to delete %s: it doesn't look like a dns-home state directory"), stateDir)
	}

	err = os.RemoveAll(stateDir)
	if err != nil {
		return fmt.Errorf(i18n.T("removing %s: %w"), stateDir, err)
	}

	_ = RunCmd(ctx, "userdel", User)
	_, _ = fmt.Fprintln(os.Stdout, i18n.T("dns-home and all its data removed."))

	return nil
}

func RequireRoot() error {
	if os.Geteuid() != 0 {
		return errors.New(i18n.T("this command must run as root, try again with sudo"))
	}

	return nil
}

func RunCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}

	return nil
}

// copySelf installs the running binary at BinPath, atomically.
func copySelf() error {
	src, err := os.Executable()
	if err != nil {
		return fmt.Errorf(i18n.T("finding own binary: %w"), err)
	}

	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return fmt.Errorf(i18n.T("resolving own binary: %w"), err)
	}

	if src == BinPath {
		return nil
	}

	input, err := os.Open(src)
	if err != nil {
		return fmt.Errorf(i18n.T("opening own binary: %w"), err)
	}

	defer func() { _ = input.Close() }()

	return ReplaceFile(BinPath, input)
}

// ReplaceFile writes src to path+".new" and renames it over path.
func ReplaceFile(path string, src io.Reader) error {
	tmp := path + ".new"

	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755) //nolint:gosec // it's an executable
	if err != nil {
		return fmt.Errorf(i18n.T("creating %s: %w"), tmp, err)
	}

	defer func() { _ = os.Remove(tmp) }() // no-op after a successful rename

	_, err = io.Copy(out, src)
	if err != nil {
		_ = out.Close()
		return fmt.Errorf(i18n.T("writing %s: %w"), tmp, err)
	}

	err = out.Close()
	if err != nil {
		return fmt.Errorf(i18n.T("closing %s: %w"), tmp, err)
	}

	err = os.Rename(tmp, path)
	if err != nil {
		return fmt.Errorf(i18n.T("replacing %s: %w"), path, err)
	}

	return nil
}

func ensureUser(ctx context.Context) (int, int, error) {
	usr, err := user.Lookup(User)
	if err != nil {
		err = RunCmd(ctx, "useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", User)
		if err != nil {
			return 0, 0, fmt.Errorf(i18n.T("creating user %s: %w"), User, err)
		}

		usr, err = user.Lookup(User)
		if err != nil {
			return 0, 0, fmt.Errorf(i18n.T("looking up new user: %w"), err)
		}
	}

	uid, err := strconv.Atoi(usr.Uid)
	if err != nil {
		return 0, 0, fmt.Errorf(i18n.T("parsing uid: %w"), err)
	}

	gid, err := strconv.Atoi(usr.Gid)
	if err != nil {
		return 0, 0, fmt.Errorf(i18n.T("parsing gid: %w"), err)
	}

	return uid, gid, nil
}

func isActive(ctx context.Context, unit string) bool {
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil
}

// freePort53 turns off systemd-resolved's stub listener (Ubuntu and similar), which holds port 53.
func freePort53(ctx context.Context) error {
	if !isActive(ctx, "systemd-resolved") {
		return nil // stock Raspberry Pi OS: nothing to do
	}

	err := os.MkdirAll(filepath.Dir(resolvedDropIn), 0o755)
	if err != nil {
		return fmt.Errorf(i18n.T("creating %s: %w"), filepath.Dir(resolvedDropIn), err)
	}

	err = os.WriteFile(resolvedDropIn, []byte("[Resolve]\nDNSStubListener=no\n"), 0o644)
	if err != nil {
		return fmt.Errorf(i18n.T("writing %s: %w"), resolvedDropIn, err)
	}

	// The stub resolv.conf points at 127.0.0.53, which stops answering; use the real upstream list.
	target, err := os.Readlink(resolvConf)
	if err == nil && strings.HasSuffix(target, "stub-resolv.conf") {
		err := os.Remove(resolvConf)
		if err != nil {
			return fmt.Errorf(i18n.T("removing %s: %w"), resolvConf, err)
		}

		err = os.Symlink("/run/systemd/resolve/resolv.conf", resolvConf)
		if err != nil {
			return fmt.Errorf(i18n.T("linking %s: %w"), resolvConf, err)
		}
	}

	return RunCmd(ctx, "systemctl", "restart", "systemd-resolved")
}

// waitForFingerprint waits for the service to create its certificate on first start.
func waitForFingerprint(ctx context.Context, certPath string) string {
	for range certWaitTries {
		data, err := os.ReadFile(certPath)
		if err == nil {
			if block, _ := pem.Decode(data); block != nil {
				return cert.Fingerprint(block.Bytes)
			}
		}

		select {
		case <-ctx.Done():
			return ""
		case <-time.After(certWaitGap):
		}
	}

	return ""
}
