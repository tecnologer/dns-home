<p align="center"><img src="docs/banner.png" alt="dns-home: names for every device on your home network" width="800"></p>

# <img src="docs/icon.svg" alt="" width="32" height="32"> dns-home

**English** · [Español](README.es.md)

Give devices on your home network names like `printer.home.arpa`. Register a fixed IP address or use a MAC address so the name follows the device when its IP changes. dns-home answers local queries and forwards external lookups to your DNS provider.

Run it on a Raspberry Pi or an always-on Linux PC. Manage devices and services from a web interface in English or Spanish.

## Contents

- [Quick start](#quick-start)
  - [1. Install](#1-install)
  - [2. Set up the admin account](#2-set-up-the-admin-account)
  - [3. Test before changing the router](#3-test-before-changing-the-router)
  - [4. Connect your network](#4-connect-your-network)
- [Devices](#devices)
  - [Discovered devices](#discovered-devices)
- [Services](#services)
- [Upstream DNS](#upstream-dns)
- [Ports](#ports)
- [Maintenance](#maintenance)
  - [Update](#update)
  - [Recover admin access](#recover-admin-access)
  - [Uninstall](#uninstall)
- [Troubleshooting](#troubleshooting)
  - [macOS and VPNs](#macos-and-vpns)
- [Development](#development)
  - [Running locally](#running-locally)
  - [Building from source](#building-from-source)
  - [macOS and Windows builds](#macos-and-windows-builds)

## Quick start

You'll need Linux with systemd (ARM, ARM64 or x86-64), access to your router's DHCP settings and an authenticator app.

**Reserve an IP address for the server** in your router and disable sleep. Ethernet is preferable. Once clients use dns-home, they depend on this machine for DNS.

### 1. Install

Run on the server. If another application uses port 80 or 443, see [Ports](#ports) first.

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh
```

The installer checks the release checksum, installs `/usr/local/bin/dns-home` and sets up a dedicated user, a systemd service and an update helper. It disables the systemd-resolved stub listener if needed to free port 53.

### 2. Set up the admin account

1. Open the printed URL (for example, `https://192.168.1.2:8443/setup`) from the same network. Compare the self-signed certificate's SHA-256 fingerprint with the installer output before continuing.
2. Choose **English** or **Español**. With JavaScript enabled, the page previews your choice. **Continue** saves it for everyone. Change the interface, log and error language later under **Settings → Language**.
3. Choose a password of at least 12 characters, scan the QR code with your authenticator and enter the six-digit code. Each code works once.
4. Choose **Use Express** for `home.arpa` and Quad9, or **Custom** to pick a domain and [DNS provider](#upstream-dns).
5. Select **Add my first device**. Keep the suggested name (`dns-home`) and server IP, then press **Add device**.

### 3. Test before changing the router

From another computer, substitute your server's IP and the name and domain you saved.

```sh
dig @192.168.1.2 dns-home.home.arpa +short
dig @192.168.1.2 example.com +short
```

The first command should return your server's IP. The second should return a public address. If either fails, check [Troubleshooting](#troubleshooting) before continuing.

### 4. Connect your network

Set the **DNS server** in your router's **DHCP settings** to the server's IP. Leave secondary DNS blank unless you have another DNS server that knows the same local names. Clients may use either server, so a public secondary can cause intermittent failures.

Reconnect a client to renew its DHCP lease. Check that it now resolves the name without specifying a server.

```sh
dig dns-home.home.arpa +short
```

## Devices

Open **Devices → Add device**. Enter a name such as `printer` and choose a target.

| Target | Example | Best for |
| --- | --- | --- |
| IP address | `192.168.1.20` | Fixed IPs and DHCP reservations |
| MAC address | `aa:bb:cc:dd:ee:ff` | Devices whose IP changes on the same LAN |

Press **Add device** to save. dns-home answers both `printer.home.arpa` and `printer`. Use the full name if your client appends a search domain.

Select the icon beside the name to replace the default initial with a built-in icon or upload a PNG, JPEG or GIF up to 2 MB.

### Discovered devices

The **Add device** badge counts newly discovered devices. **On your network now** shows the last scan of the server's local subnet (/24 or smaller). With JavaScript enabled, opening the page starts a fresh scan.

| Action | Result |
| --- | --- |
| **Use** | Fills in the MAC address and suggested name. Review them and press **Add device** to save. |
| **Refresh** | Rescans without losing form edits. If the scan fails, the previous list stays visible. |
| **Ignore** | Hides the device across restarts. Restore it under **Ignored → Unhide**. |

**Unnamed** means dns-home hasn't learned a name over mDNS or DHCP. Reconnecting the device can help. You can also enter a name yourself.

**Private address** means the device uses a randomized Wi-Fi MAC. If it rotates, the saved MAC stops matching. Choose a stable address for this network.

## Services

Edit a device and add a name, port and protocol under **Services**. For a printer named `k1c`, these entries give you the following connections.

| Name | Type | Device port | Connect with |
| --- | --- | --- | --- |
| `moonraker` | HTTP | 7125 | `http://moonraker.k1c.home.arpa` |
| `panel` | HTTPS | 8443 | `https://panel.k1c.home.arpa` |
| `ssh` | SSH | 22 | `ssh -p 22 ssh.k1c.home.arpa` |

- **HTTP** uses the server's port 80 proxy and supports WebSockets.
- **HTTPS** uses port 443 and routes by server name (SNI). The device presents its own certificate. Clients must send SNI.
- **Other protocols** connect directly to the device. Specify the port in your client.

Proxied services see the dns-home server's IP. Check any IP-based access rules on the device. If you move or disable a proxy, use the URL shown on the device card.

**Up** means the port accepted a TCP connection. UDP-only services can appear **Down**. Refresh the device to check again or copy its details to share the addresses.

## Upstream DNS

Express uses Quad9 (`9.9.9.9` and `149.112.112.112`). Custom setup also offers Google, Cloudflare, AdGuard or up to four addresses of your own. **Test speed** compares providers from your server.

Use two addresses from the same provider for consistent filtering. If the first server is slow or fails, dns-home can ask another and use the first successful answer. Unknown names under your local domain return `NXDOMAIN`.

Check **Settings → DNS health** for response times and failures. Statistics reset when dns-home restarts.

## Ports

Allow the ports you need from your LAN. Keep the admin interface and DNS service private.

| Port | Purpose | Install flag |
| --- | --- | --- |
| 53 UDP/TCP | DNS | Fixed for the installed service |
| 8443 TCP | HTTPS admin interface | `--https-addr :9443` |
| 8080 TCP | Redirect to HTTPS | `--http-addr=` to disable |
| 80 TCP | HTTP service proxy | `--proxy-addr=` to disable |
| 443 TCP | HTTPS service proxy | `--tls-proxy-addr=` to disable |
| 67 UDP | Passive DHCP name discovery | Optional. If busy, discovery uses mDNS alone. |

To install with both service proxies disabled, pass flags after `sh -s --`.

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh -s -- --proxy-addr= --tls-proxy-addr=
```

To change an existing installation, rerun `install` with **all** desired flags. This rewrites the service and keeps your account and devices. For example, move the HTTP proxy to port 8000 and disable the redirect.

```sh
sudo dns-home install --proxy-addr :8000 --http-addr=
```

Include the new port in service URLs, such as `http://moonraker.k1c.home.arpa:8000`.

## Maintenance

```sh
systemctl status dns-home
journalctl -u dns-home -f
sudo systemctl restart dns-home
```

Keep `/var/lib/dns-home/` private. It contains `state.json` (devices, settings and admin credentials), uploaded icons and the admin interface's TLS certificate and private key.

### Update

In **Settings**, select **Check for updates**. If a newer release is available, the **About** card moves to the top. Select **Update to** followed by the version to start installation. If the systemd update unit is missing, use the terminal instead.

```sh
dns-home update --check
sudo dns-home update
```

dns-home verifies the update signature, restarts and restores the previous version if startup fails. Sign in again after the restart.

### Recover admin access

If you lose your password or authenticator, restrict access to trusted devices during recovery. Removing the admin account reopens setup to the LAN.

With `jq` installed, run the following on the server. It saves a private backup of the original state and keeps your devices.

```sh
sudo sh -eu <<'SH'
command -v jq >/dev/null
cd /var/lib/dns-home
systemctl stop dns-home
trap 'systemctl start dns-home' EXIT
umask 077
backup=$(mktemp state.backup.XXXXXX)
cp state.json "$backup"
echo "Backup: $PWD/$backup"
tmp=$(mktemp state.new.XXXXXX)
jq -e 'del(.admin)' state.json > "$tmp"
chown dns-home:dns-home "$tmp"
mv "$tmp" state.json
SH
```

Open `/setup` immediately and create a new account. The script attempts to restart the service even if editing the file fails.

### Uninstall

**Restore your router's previous DNS settings and renew client leases first.** Then choose one command.

```sh
sudo dns-home uninstall          # keep devices and account
sudo dns-home uninstall --purge  # also delete saved data
```

## Troubleshooting

Check the latest service logs first.

```sh
journalctl -u dns-home -n 30 --no-pager
```

| Symptom | What to check |
| --- | --- |
| Port already in use | Run `sudo ss -lntup 'sport = :8080'` with the conflicting port. Move the other listener or change the [install flags](#ports). |
| Setup won't open | Check the server's LAN IP, HTTPS port and firewall. Use a private network address. |
| Permission denied when running by hand | Use high ports and a separate state directory as shown in [Development](#development). |
| Direct queries work but normal lookups fail | Renew the DHCP lease, remove public secondary DNS servers and check for VPN or browser DNS overrides. |
| One client can't find a new device | Clear its DNS cache or reconnect it. For MAC targets, check that the device is online and its MAC hasn't changed. |
| Pages load slowly | Look for **Slow** or **Not responding** under **Settings → DNS health**. Check the server's network connection. |

### macOS and VPNs

If `dig @192.168.1.2 dns-home.home.arpa` works but apps fail, check the system resolver with `dscacheutil -q host -a name dns-home.home.arpa`.

To route just your local domain to dns-home, substitute your server IP and domain below. Check for an existing resolver file before replacing it. Some VPNs override these settings.

```sh
sudo mkdir -p /etc/resolver
echo 'nameserver 192.168.1.2' | sudo tee /etc/resolver/home.arpa
sudo dscacheutil -flushcache
sudo killall -HUP mDNSResponder
```

Prefer `home.arpa` over `.local`, which macOS uses for multicast DNS.

## Development

Use the Go version in [go.mod](go.mod). See [Adding a language](internal/i18n/README.md) for translation instructions.

### Running locally

From the repository root, run without root privileges or service proxies. Keep `./tmp` private because it contains credentials and TLS keys.

```sh
go run ./cmd/dns-home serve --state-dir ./tmp \
  --dns-addr 127.0.0.1:15353 --https-addr 127.0.0.1:18443 \
  --http-addr 127.0.0.1:18080 --proxy-addr= --tls-proxy-addr=
```

Open <https://localhost:18443/setup>. With the default domain, try these queries in another terminal.

```sh
dig @127.0.0.1 -p 15353 example.com
dig @127.0.0.1 -p 15353 nope.home.arpa  # NXDOMAIN until registered
```

### Building from source

```sh
go test -race ./...
golangci-lint run ./...
go build -o dns-home ./cmd/dns-home
```

To cross-compile for a Pi, choose the command matching its operating system.

```sh
# 64-bit
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home

# 32-bit
GOOS=linux GOARCH=arm GOARM=6 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home
```

Copy the binary to the Linux server and run `sudo ./dns-home install` there.

### macOS and Windows builds

Linux is the supported platform. The experimental macOS and Windows builds are untested on real machines. Only `serve` is available. Start the process manually and replace the binary to update.

```sh
# macOS on Apple silicon
sudo ./dns-home-darwin-arm64 serve --state-dir ~/dns-home
```

```powershell
# Windows x64, from an Administrator prompt
.\dns-home-windows-amd64.exe serve --state-dir C:\dns-home
```
