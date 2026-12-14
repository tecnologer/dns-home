<p align="center"><img src="docs/banner.png" alt="dns-home: names for every device on your home network" width="800"></p>

# <img src="docs/icon.svg" alt="" width="32" height="32"> dns-home

DNS server for your home network, made for a Raspberry Pi. Give each device a name (`nas.home.arpa`, `printer.home.arpa`) that points to a fixed IP, or to a MAC address. With a MAC address, the name follows the device even when its IP changes. Every other name (google.com, …) is forwarded to an upstream DNS server. A web UI, protected by a password and a two-factor code, is where you manage it all.

## Contents

- [Requirements](#requirements)
- [Install](#install)
  - [1. Create the admin account](#1-create-the-admin-account)
  - [2. Add your devices](#2-add-your-devices)
    - [Discovered devices](#discovered-devices)
  - [3. Point your network at the Pi](#3-point-your-network-at-the-pi)
- [Choosing upstream servers](#choosing-upstream-servers)
- [Using a PC instead of a Pi](#using-a-pc-instead-of-a-pi)
- [macOS and Windows (not tested)](#macos-and-windows-not-tested)
- [Update](#update)
- [Uninstall](#uninstall)
- [Day-to-day](#day-to-day)
- [Ports](#ports)
- [Troubleshooting](#troubleshooting)
- [Running locally](#running-locally)
- [Building from source](#building-from-source)

## Requirements

- A Raspberry Pi (any model) running Raspberry Pi OS, Ubuntu or another Linux distribution with systemd
- A fixed IP for the Pi on your network (a DHCP reservation on your router is easiest)
- A network cable for the Pi, if you can. Every lookup in the house goes through it, and Wi-Fi drops packets that a cable doesn't
- An authenticator app on your phone (Aegis, Google Authenticator, 1Password, …)

## Install

On the Pi, run:

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh
```

This command:
- downloads the latest release for your Pi and verifies its checksum;
- installs it to `/usr/local/bin/dns-home`;
- creates a `dns-home` system user;
- installs a systemd service that starts on every boot. If systemd-resolved is running (as on Ubuntu), it turns off its port-53 listener so dns-home can use the port;
- installs a second, small systemd unit that lets the **Update now** button in Settings install updates (see [Update](#update)).

When it finishes, it prints something like:

```
Finish setup at: https://192.168.1.2:8443/setup
Your browser will warn about the self-signed certificate. Its SHA-256 fingerprint is:
  11:65:B2:4C:...

Then point your router's DHCP DNS server setting to 192.168.1.2.
```

The address is the Pi's address on the network your router is on (the one its default route uses), so Docker bridges or other virtual networks on the same machine aren't picked by mistake.

#### If port 80 or 443 is taken

The installer needs ports 80 and 443 free for the [web service proxies](#services-on-a-port), and stops if something else (a web server, Pi-hole…) already uses one. Pass `install` flags after `sh -s --` to move a proxy to another port:

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh -s -- --proxy-addr :8000
```

Web service URLs then need that port, as in `http://moonraker.k1c.home.arpa:8000`. If you don't need a proxy, turn it off instead (`--tls-proxy-addr=` for the HTTPS one):

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh -s -- --proxy-addr=
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh -s -- --tls-proxy-addr=
```

Any other `install` flag from [Ports](#ports) works the same way.

### 1. Create the admin account

Open the printed URL from a device on the same network. Your browser will show a certificate warning. That's expected, because the Pi signs its own certificate. To be sure you're talking to your Pi, compare the fingerprint shown in the browser's certificate details with the one `install` printed, then continue.

First choose **English** (default) or **Español**. The server saves the language immediately, before you create the admin account. Change it later under **Settings → Language**. This affects the web UI, application logs and errors for everyone. Operating system and third-party diagnostics keep their original wording.

See [Adding a language](internal/i18n/README.md) to contribute a translation.

Then create the administrator account.

1. Choose a password of at least 12 characters.
2. Scan the QR code with your authenticator app.
3. Enter the 6-digit code from the app.

You can only do this once, from your local network.

**Note:** each code can only be used once. If you log out right after setup, wait for the app to show a new code before logging in again.

Then the setup asks how to configure DNS:

- **Express** keeps the defaults: devices are named `NAME.home.arpa` and other lookups go to Quad9.
- **Custom** lets you pick the local domain and the DNS provider (Quad9, Google, Cloudflare, AdGuard or up to 4 servers of your own), then review before saving. **Test speed** times a few real lookups to each provider from the Pi, your own servers included when **Custom** is selected: 5 per address, half of them never-visited names, all in about a second. The same servers are measured at most once every 15 seconds, and it's a small sample, so a few tens of milliseconds between providers means nothing.

The last step shows the address to give your router. **Add my first device** finishes setup and opens the Devices page with the Pi itself filled in (named `dns-home`, with its address), so it answers as `dns-home.home.arpa`. Nothing is saved until you press **Add device**, and you can change both fields to add another device instead. **Skip for now** finishes setup without filling anything in.

**Skip setup**, at the bottom of each step before the last, keeps the current settings. If you sign out before finishing, the setup picks up where it left off at your next sign-in. Once it's done, `/setup` just says so and links to Settings. Everything can be changed later in **Settings**.

The setup works from the keyboard alone: each step starts with its main button or field focused, so **Enter** continues; **Tab** moves to the next control; and the **up and down arrows** pick a DNS provider.

### 2. Add your devices

On the **Devices** page, give each device a name and a target:

| Target | Use it for |
| --- | --- |
| IP address, e.g. `192.168.1.20` | devices with a fixed IP |
| MAC address, e.g. `aa:bb:cc:dd:ee:ff` | devices whose IP changes. dns-home finds the current IP on the network. |

Each device then resolves as `NAME.home.arpa` and as plain `NAME`. You can change the domain under **Settings**.

Names can have several parts, such as `moonraker.k1c`.

#### Discovered devices

**Add device** opens its own page. At the top, **On your network now** lists the devices that are online but not registered, so you don't have to look up a MAC address on the router. The page scans the network as it opens, and a spinner shows while it does: the list you see first is from the last background check, so you can pick straight away or wait for the scan. The number on the **Add device** button is how many new devices dns-home has seen.

**Use** fills in the form below with the device's MAC and a suggested name; nothing is saved, and no name resolves, until you press **Add device**. **Ignore** hides a device you'll never register (it stays hidden after a restart), and **Unhide** under **Ignored** brings it back.

Names come from two places:
- **mDNS**: Macs, iPhones, Linux machines, printers and ESPHome boards answer with their own name.
- **DHCP**: most phones, smart plugs and Windows PCs send their name when they ask the router for an address. dns-home only listens on port 67 and never answers, so your router keeps handing out addresses as before. It only hears this when a device joins or reconnects, so after dns-home restarts a device shows as **Unnamed** until its next reconnect (turning its Wi-Fi off and on is enough).

A **Private address** badge means the device uses a randomized Wi-Fi MAC. Phones usually keep the same private address for each network, but if yours is set to change it, a device registered by that MAC stops resolving when it does.

The list only covers your Pi's own network, and only devices on a /24 or smaller.

#### Services on a port

DNS only maps names to IP addresses, never to ports. To give a port on a device its own name, add it under **Services** when you edit the device. For example, on a Creality K1C printer called `k1c`:

| Name | Port | Type |
| --- | --- | --- |
| `moonraker` | `7125` | HTTP |
| `panel` | `8443` | HTTPS |
| `ssh` | `22` | SSH |

- **HTTP** (the default): `http://moonraker.k1c.home.arpa` opens the printer's port 7125. The name resolves to dns-home itself, and dns-home's proxy on port 80 forwards each request to the device's current IP and that port. Websockets work through it.
- **HTTPS**: `https://panel.k1c.home.arpa` opens the printer's port 8443. The name resolves to dns-home itself, and dns-home's TLS proxy on port 443 reads the name the browser asks for (SNI) and passes the still-encrypted connection to the device's current IP and that port. With the TLS proxy off (`--tls-proxy-addr=`), the name resolves straight to the device and the link keeps the port, like `https://panel.k1c.home.arpa:8443`.
- **Any other type** (SSH, SFTP, FTP, SMB, RDP, VNC, MQTT, RTSP, MySQL, PostgreSQL, Redis, Telnet, or **Other** for anything not listed): `ssh.k1c.home.arpa` resolves straight to the device, so the client must still give the port, as in `ssh -p 22 ssh.k1c.home.arpa`.

Each service shows **Up** when its port accepts a TCP connection and **Down** when it doesn't. The check can't see UDP-only services. The refresh button next to a device checks again right away: for a MAC device it scans the network for its current IP first.

The copy button next to each device's arrow puts the device on the clipboard as plain text:

```
Name: k1c (k1c.home.arpa)
MAC/IP: aa:bb:cc:dd:ee:ff / 192.168.1.20
Services:
   - HTTP >> moonraker:7125 (http://moonraker.k1c.home.arpa)
   - SSH >> ssh:22 (ssh.k1c.home.arpa:22)
```

The proxies have some limits:
- **HTTPS isn't decrypted.** The TLS proxy never sees inside the connection, so the browser gets the device's own certificate (a self-signed one still shows the usual warning), and a client that doesn't send a server name (SNI) is hung up on.
- **Requests come from dns-home's IP.** Apps that allow clients by IP see the requests coming from the dns-home machine, not from your device. Moonraker is one of these: add the dns-home machine's IP to `trusted_clients` in `moonraker.conf`.

### 3. Point your network at the Pi

In your router's DHCP settings, set the **DNS server** to the Pi's IP. Devices pick up the change when they renew their DHCP lease; reconnecting to Wi-Fi does it right away.

To try it before changing the router, run this from any computer, replacing `192.168.1.2` with your Pi's IP (the one `install` printed in the setup URL):

```sh
dig @192.168.1.2 nas.home.arpa
```

## Choosing upstream servers

Every name that isn't one of your devices is forwarded to the upstream servers on the Settings page. New installs use Quad9 (`9.9.9.9, 149.112.112.112`).

**Use two addresses of one provider.** A list holds at most 4 servers (a longer list saved by an older version keeps working, but Settings won't save it until you shorten it). dns-home asks the first server, and also asks the second when the first is slow or fails. The first good answer wins. If the two providers follow different rules, a site can be blocked or allowed depending on which one happened to answer.

- **Quad9** (`9.9.9.9, 149.112.112.112`) blocks sites known to spread malware or phishing.
- **Google** (`8.8.8.8, 8.8.4.4`) and **Cloudflare** (`1.1.1.1, 1.0.0.1`) answer everything, unfiltered.

**Don't use your router.** Most routers forward DNS slowly; one measured here took about 3 seconds per lookup.

**Measure from the Pi.** Speed depends on where you are, so try your candidates from the Pi itself. Random names skip the providers' caches, so you see what a new name costs:

```sh
sudo apt install -y dnsutils
for server in 9.9.9.9 149.112.112.112 8.8.8.8 8.8.4.4; do
  for i in $(seq 1 20); do
    dig @"$server" "test-$(od -An -N4 -tx4 /dev/urandom | tr -d ' ').com" +tries=1 +timeout=3 | awk '/Query time/ {print $4}'
  done | sort -n | awk -v s="$server" '{t[NR] = $1} END {printf "%-16s median %s ms, max %s ms\n", s, t[int((NR + 1) / 2)], t[NR]}'
done
```

Pick the provider whose two addresses both look good, and put the faster one first. The **DNS health** card on the Settings page then shows how each server is doing: its typical time, how often it failed, and whether it's **Slow** or **Not responding**. The numbers start again at every restart.

## Using a PC instead of a Pi

Any Linux computer with systemd works the same way; there's an `amd64` release. For macOS and Windows, see [below](#macos-and-windows-not-tested).

1. **Give the computer a fixed IP.** Add a DHCP reservation for it on the router.
2. **Check that nothing else is using port 53:**

   ```sh
   sudo ss -lntup 'sport = :53'
   ```

   systemd-resolved is handled by `install`. Anything else, such as dnsmasq from libvirt or NetworkManager, or Docker DNS, has to be stopped first.

   A PC is more likely than a Pi to already run something on 8443 or 8080. If it does, you don't have to stop it; see [Ports](#ports) to give dns-home other ones.
3. **Install.** Use the same one-line command as on a Pi. Or, before any release exists, build from a checkout and install that:

   ```sh
   go build -o dns-home ./cmd/dns-home && sudo ./dns-home install
   ```

4. **Open the firewall** for DNS from your LAN, and for the web UI if you want to manage it from other devices:

   ```sh
   sudo ufw allow 53 && sudo ufw allow 8443/tcp && sudo ufw allow 80/tcp && sudo ufw allow 443/tcp                                        # ufw
   sudo firewall-cmd --permanent --add-service=dns --add-port=8443/tcp --add-service=http --add-service=https && sudo firewall-cmd --reload  # firewalld
   ```

5. **Test from another device** before touching the router: `dig @<pc-ip> example.com`.
6. **Point the router at it.** Follow step 3 above, using the PC's IP.
7. **Turn off sleep and suspend.** While the PC is asleep or off, no device on your network can resolve any name.

If the router lets you set a second DNS server, you might be tempted to add a public one like `1.1.1.1` as a fallback. Clients use both servers at random, though, so local names would stop working some of the time. Leave the second field empty, or set it to the same PC.

## macOS and Windows (not tested)

> **Not tested.** These builds compile and pass the unit tests, but nobody has run them on a real Mac or Windows machine yet. Linux is the supported platform. Reports and fixes are welcome.

Releases include `dns-home-darwin-arm64`, `dns-home-darwin-amd64` and `dns-home-windows-amd64.exe`. Only `serve` works: `install`, `uninstall` and `update` need systemd, so they refuse to run. Start it yourself, and keep it running however you like (launchd, Task Scheduler, NSSM, …):

```sh
sudo ./dns-home-darwin-arm64 serve --state-dir ~/dns-home        # macOS
dns-home-windows-amd64.exe serve --state-dir C:\dns-home          # Windows, from an Administrator prompt
```

- Port 53 needs root on macOS and an Administrator prompt on Windows. Let it through the firewall too.
- Devices added by MAC address are found with `arp -a` instead of `/proc/net/arp`.
- To update, download the new release and replace the file.

## Update

```sh
dns-home update --check   # see if a new version exists
sudo dns-home update      # install it
```

The update is only installed if its signature checks out. The service then restarts. If the new version fails to start, the previous one is restored automatically. The **Settings** page also shows when an update is available, with an **Update now** button that does the same thing. After the restart you'll need to sign in again. Installs from before this button existed get it by running `sudo dns-home install` again.

## Uninstall

```sh
sudo dns-home uninstall          # keeps your devices and admin account
sudo dns-home uninstall --purge  # deletes everything
```

Before uninstalling, point your router's DNS setting back to what it was. Otherwise your network loses DNS.

## Day-to-day

```sh
systemctl status dns-home     # is it running?
journalctl -u dns-home -f     # logs, including failed logins
sudo systemctl restart dns-home
```

Settings live in `/var/lib/dns-home/`:
- `state.json` holds devices, settings and the admin account.
- `cert.pem` and `key.pem` are the web UI certificate.

**Forgot your password or lost your authenticator?** Stop the service, remove the `admin` entry from `state.json`, then start the service and go through `/setup` again. Your devices are kept.

```sh
sudo apt install -y jq
sudo systemctl stop dns-home
sudo sh -c 'jq "del(.admin)" /var/lib/dns-home/state.json > /tmp/s && install -m 600 -o dns-home -g dns-home /tmp/s /var/lib/dns-home/state.json && rm /tmp/s'
sudo systemctl start dns-home
```

## Ports

| Port | Purpose |
| --- | --- |
| 53/udp, 53/tcp | DNS |
| 8443/tcp | web UI (HTTPS) |
| 8080/tcp | redirects to HTTPS (optional) |
| 80/tcp | proxy for [web services](#services-on-a-port) (optional) |
| 443/tcp | TLS proxy for [HTTPS services](#services-on-a-port) (optional) |
| 67/udp | listens (never answers) for the names devices send over DHCP, to name [discovered devices](#discovered-devices). If it's taken, for example by a DHCP server on the same machine, dns-home logs a warning and names them over mDNS only. |

Port 53 can't change, because that's the port routers and clients ask for DNS on. The web ports can:

```sh
sudo dns-home install --https-addr :9443   # different web UI port
sudo dns-home install --http-addr :8081    # different redirect port
sudo dns-home install --http-addr=         # no redirect at all
sudo dns-home install --proxy-addr=        # no web service proxy (port 80 stays free)
sudo dns-home install --tls-proxy-addr=    # no HTTPS service proxy (port 443 stays free)
```

Moving the proxy off port 80 (`--proxy-addr :8000`) also works, but then every web service URL needs that port, as in `http://moonraker.k1c.home.arpa:8000`. The same goes for the TLS proxy and port 443 (`--tls-proxy-addr`).

If port 80 or 443 is taken when the service starts, for example after an update, that proxy logs an error and DNS keeps working.

Running `install` again with different flags rewrites the service; your devices and admin account are kept. Before it starts anything, `install` checks that every port it needs is free. If one is taken, it stops and tells you which port it is and which flag changes it, and nothing is installed.

## Troubleshooting

**Start with the logs.** They say why the service stopped:

```sh
systemctl status dns-home
journalctl -u dns-home -n 30 --no-pager
```

If `systemctl status` shows `activating (auto-restart)` and a growing restart counter, the service is crashing on start and systemd keeps retrying. The reason is in the log lines just before each `Main process exited`.

**`port N (--flag) is already used by another program`**: another program has that port. To see which one:

```sh
sudo ss -lntup 'sport = :8080'   # put your port here
```

Then either stop that program, or leave it running and move dns-home off the port by running `install` again with the flag named in the message. For example, if something of yours already uses 8080:

```sh
sudo dns-home install --http-addr :8081    # or --http-addr= to drop the redirect
```

For port 53, see step 2 of [Using a PC instead of a Pi](#using-a-pc-instead-of-a-pi): the usual cause is dnsmasq or Docker DNS, and dns-home can't share that port.

**`port N (--flag) is below 1024 and needs root`**: you ran `dns-home` by hand as a normal user. To try it out, use the high ports in [Running locally](#running-locally). The installed service is allowed to use port 53 without being root.

**`opening state: ... permission denied`**: you ran `dns-home` by hand, so it used the service's state directory `/var/lib/dns-home`, which only the `dns-home` user can read. Pass `--state-dir ./tmp`, as shown in [Running locally](#running-locally).

**The browser can't reach the setup page.** Check that the service is running (above), that the firewall allows 8443/tcp (step 4 of [Using a PC instead of a Pi](#using-a-pc-instead-of-a-pi)), and that you're on the same network. `/setup` only answers private IPs.

**The setup link or router address is a `172.x` address.** That's a Docker bridge, which only the machine itself can reach. Versions before the **Update now** button took the first network interface they found, and Docker's bridges are often listed before the real network card. Newer versions use the address on the network your router is on. With an older version, use the machine's LAN address instead (`ip -4 addr` lists them; it's usually `192.168.x.x`), both in the browser and in the router.

**Local names work with `dig @<pi-ip>` but not without it.** That device still uses the old DNS server. Check which server it asks:

```sh
dig nas.home.arpa | grep SERVER          # should be the Pi's IP
nmcli -g IP4.DNS dev show enp6s0         # Linux with NetworkManager; put your interface
```

Devices only pick up the router's new DNS setting when they renew their DHCP lease. Some routers give reserved addresses an infinite lease, so those devices never renew on their own, even on a wired connection. Reconnect them once: on Linux, run `nmcli con up "Wired connection 1"` (`nmcli con show --active` lists the names), or unplug the cable and plug it back in. If the server is a public one like `1.1.1.1`, remove it from the router's second DNS field, as explained in [Using a PC instead of a Pi](#using-a-pc-instead-of-a-pi).

**Pages pause for a second before loading.** Open the **DNS health** card in Settings. If **Over 1 second** keeps growing, look at the servers below it: one marked **Not responding** or **Slow** should be replaced (see [Choosing upstream servers](#choosing-upstream-servers)). If they all look fine, check the Pi's own connection; on Wi-Fi, try a cable.

**I added a device, but one computer still can't find it.** That computer remembers that the name didn't exist when it last asked. dns-home tells clients to forget a "not found" after 5 seconds, but a lookup made before you updated dns-home may be remembered for up to 15 minutes. Wait, or clear the computer's DNS cache:

```sh
ipconfig /flushdns                                          # Windows
sudo dscacheutil -flushcache; sudo killall -HUP mDNSResponder   # macOS
resolvectl flush-caches                                     # Linux with systemd-resolved
```

On a phone, turn Wi-Fi off and on.

**A site opens on one device but not on another.** The upstream list probably mixes providers with different rules, for example `8.8.8.8, 9.9.9.9`: Quad9 blocks some sites that Google allows, and each lookup goes to whichever answers first. Use two addresses of one provider (see [Choosing upstream servers](#choosing-upstream-servers)).

**On a Mac, local names fail but `dig @<pi-ip>` works.** A VPN, or "DNS settings" under System Settings → Network → VPN & Filters (installed by apps like WARP, NextDNS or AdGuard), sends every lookup to its own server, which doesn't know your local domain. `dig @<pi-ip>` asks the Pi directly, so it still works. `dscacheutil` uses the same lookup path as other apps, so it shows the failure:

```sh
dscacheutil -q host -a name nas.home.arpa   # prints nothing when it fails
```

Tell macOS to send only your local domain to the Pi. Name the file after the domain set in dns-home:

```sh
sudo mkdir -p /etc/resolver
echo "nameserver <pi-ip>" | sudo tee /etc/resolver/home.arpa
sudo dscacheutil -flushcache; sudo killall -HUP mDNSResponder
```

Everything else keeps going through the VPN or DNS app. Away from home, only local names fail.

The file matches by suffix: `/etc/resolver/home` sends every `*.home` name to the Pi, `host.home` included. If you want every `*.home` name to resolve this way, set the domain to `home` on the Settings page, so that `nas.home` resolves, and name the file `home`. dns-home answers unknown names under its domain with NXDOMAIN rather than forwarding them, so nothing on the internet ending in that suffix will resolve from that Mac. `home` isn't reserved, so `home.arpa` is the safer choice. Some corporate VPNs force all DNS through themselves and ignore this file. Don't use `.local` as the domain: macOS sends `.local` names only to multicast DNS (Bonjour), never to a DNS server.

## Running locally

You don't need a Pi or root to try it. Running a bare `dns-home` uses the service's defaults (port 53, `/var/lib/dns-home`), and those fail as a normal user. Use high ports and a throwaway state directory instead:

```sh
go test -race ./...        # unit tests
golangci-lint run ./...    # lint, must report 0 issues

go run ./cmd/dns-home serve \
  --dns-addr 127.0.0.1:15353 \
  --https-addr 127.0.0.1:18443 \
  --http-addr 127.0.0.1:18080 \
  --state-dir ./tmp
```

Then, in another terminal:

```sh
dig @127.0.0.1 -p 15353 example.com          # forwarded upstream
dig @127.0.0.1 -p 15353 nope.home.arpa       # NXDOMAIN until you add "nope"
```

Open https://localhost:18443/setup, accept the self-signed certificate, and create the admin account with your authenticator app. Devices you add show up in `dig` straight away, for example `dig @127.0.0.1 -p 15353 laptop.home.arpa`. Delete `./tmp` to start over.

Port 5353 is usually taken by mDNS, which is why these examples use 15353. MAC-based devices only resolve if the machine you run on can see them in its ARP table (`/proc/net/arp` on Linux, `arp -a` on macOS and Windows).

## Building from source

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home           # 64-bit Raspberry Pi OS
GOOS=linux GOARCH=arm GOARM=6 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home     # 32-bit, any Pi
scp dns-home pi@raspberrypi.local: && ssh pi@raspberrypi.local sudo ./dns-home install
```
