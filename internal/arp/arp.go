package arp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
)

// arpEntry matches an IPv4/MAC pair in `arp -a` output on macOS
// ("? (192.168.1.20) at aa:bb:cc:dd:ee:ff on en0") and Windows
// ("  192.168.1.20   aa-bb-cc-dd-ee-ff   dynamic"). macOS drops leading zeros.
var arpEntry = regexp.MustCompile(`(\d+\.\d+\.\d+\.\d+)\)?\s+(?:at\s+)?([0-9A-Fa-f]{1,2}(?:[:-][0-9A-Fa-f]{1,2}){5})\b`)

const (
	arpRefreshInterval = 30 * time.Second
	arpSweepInterval   = 5 * time.Minute
	arpMinRefreshGap   = 2 * time.Second
	arpCmdTimeout      = 5 * time.Second
	sweepPacketGap     = 2 * time.Millisecond
	rescanSettle       = 500 * time.Millisecond // for the last ARP replies of a Rescan to land
	discardPort        = 9
	minSweepPrefix     = 24 // never sweep anything larger than a /24
	maxSweepPrefix     = 30
	ipv4Bits           = 32
)

// NeighbourTable resolves MAC addresses to IPv4 addresses using the kernel's neighbour table.
// On macOS and Windows (not tested) it parses `arp -a` instead of /proc/net/arp.
// ponytail: IPv4/ARP only; add NDP (`ip -6 neigh`) if AAAA-by-MAC is ever needed.
type NeighbourTable struct {
	path string

	mu        sync.RWMutex
	table     map[string]netip.Addr
	refreshed time.Time
}

func New(path string) *NeighbourTable {
	return &NeighbourTable{path: path, table: map[string]netip.Addr{}}
}

func (nt *NeighbourTable) Lookup(mac string) (netip.Addr, bool) {
	nt.mu.RLock()
	addr, found := nt.table[mac]
	stale := time.Since(nt.refreshed) > arpMinRefreshGap
	nt.mu.RUnlock()

	if found || !stale {
		return addr, found
	}

	// The device may have appeared since the last periodic refresh.
	nt.refresh(context.Background())

	nt.mu.RLock()
	defer nt.mu.RUnlock()

	addr, found = nt.table[mac]

	return addr, found
}

// Neighbours returns a copy of the table: MAC to IPv4 address.
func (nt *NeighbourTable) Neighbours() map[string]netip.Addr {
	nt.mu.RLock()
	defer nt.mu.RUnlock()

	return maps.Clone(nt.table)
}

// Run refreshes the table every 30s and sweeps the local subnets every 5 min until ctx ends.
func (nt *NeighbourTable) Run(ctx context.Context) {
	nt.refresh(ctx)

	refreshT := time.NewTicker(arpRefreshInterval)
	defer refreshT.Stop()

	sweepT := time.NewTicker(arpSweepInterval)
	defer sweepT.Stop()

	sweeps := make(chan struct{}, 1)
	sweeps <- struct{}{} // sweep once at startup

	go nt.sweeper(ctx, sweeps)

	for {
		select {
		case <-ctx.Done():
			return
		case <-refreshT.C:
			nt.refresh(ctx)
		case <-sweepT.C:
			select {
			case sweeps <- struct{}{}:
			default: // previous sweep still running
			}
		}
	}
}

// Rescan sweeps the local subnets now and rereads the table, so a device that just joined or
// changed IP shows up without waiting for the next periodic sweep. It returns once the table is
// fresh, or right after the reread if ctx ends first.
func (nt *NeighbourTable) Rescan(ctx context.Context) {
	sweep(ctx)

	select {
	case <-ctx.Done():
	case <-time.After(rescanSettle):
	}

	nt.refresh(ctx)
}

func (nt *NeighbourTable) refresh(ctx context.Context) {
	table, err := nt.read(ctx)
	if err != nil {
		slog.Warn(i18n.T("arp: refresh failed"), "error", err)
		return
	}

	nt.mu.Lock()
	nt.table = table
	nt.refreshed = time.Now()
	nt.mu.Unlock()
}

// sweeper runs one sweep at a time, on request, until ctx ends.
func (nt *NeighbourTable) sweeper(ctx context.Context, requests <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-requests:
			sweep(ctx)
			nt.refresh(ctx)
		}
	}
}

// read returns the kernel's ARP table: /proc/net/arp on Linux, `arp -a` elsewhere.
func (nt *NeighbourTable) read(ctx context.Context) (map[string]netip.Addr, error) {
	if runtime.GOOS != "linux" {
		ctx, cancel := context.WithTimeout(ctx, arpCmdTimeout)
		defer cancel()

		out, err := exec.CommandContext(ctx, "arp", "-a").Output()
		if err != nil {
			return nil, fmt.Errorf(i18n.T("running arp -a: %w"), err)
		}

		return parseArpCmd(bytes.NewReader(out)), nil
	}

	file, err := os.Open(nt.path)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("opening %s: %w"), nt.path, err)
	}

	defer func() { _ = file.Close() }()

	return parseARP(file), nil
}

// parseArpCmd reads `arp -a` output from macOS or Windows.
func parseArpCmd(reader io.Reader) map[string]netip.Addr {
	table := map[string]netip.Addr{}

	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		match := arpEntry.FindStringSubmatch(scanner.Text())
		if match == nil {
			continue
		}

		addr, err := netip.ParseAddr(match[1])
		if err != nil {
			continue
		}

		mac, valid := cmdMAC(match[2])
		if !valid {
			continue
		}

		table[mac] = addr
	}

	return table
}

// cmdMAC normalises a MAC from `arp -a` (macOS drops leading zeros, Windows uses dashes).
// It rejects the all-zero and broadcast addresses, which are not devices.
func cmdMAC(raw string) (string, bool) {
	octets := strings.FieldsFunc(raw, func(r rune) bool { return r == ':' || r == '-' })
	for i, octet := range octets {
		if len(octet) == 1 {
			octets[i] = "0" + octet
		}
	}

	hw, err := net.ParseMAC(strings.Join(octets, ":"))
	if err != nil {
		return "", false
	}

	mac := hw.String()

	return mac, mac != "00:00:00:00:00:00" && mac != "ff:ff:ff:ff:ff:ff"
}

// parseARP reads /proc/net/arp:
//
//	IP address       HW type     Flags       HW address            Mask     Device
//	192.168.1.20     0x1         0x2         aa:bb:cc:dd:ee:ff     *        eth0
func parseARP(reader io.Reader) map[string]netip.Addr {
	table := map[string]netip.Addr{}

	scanner := bufio.NewScanner(reader)
	scanner.Scan() // header

	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[2] == "0x0" { // 0x0 = incomplete entry
			continue
		}

		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}

		hw, err := net.ParseMAC(fields[3])
		if err != nil || hw.String() == "00:00:00:00:00:00" {
			continue
		}

		table[hw.String()] = addr
	}

	return table
}

// sweep sends one tiny UDP packet to every address in the local IPv4 subnets
// (/24 or smaller). To send it the kernel must ARP the address, which fills the
// neighbour table for every device that is online. No raw sockets or root needed.
func sweep(ctx context.Context) {
	var listener net.ListenConfig

	packetConn, err := listener.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		slog.Warn(i18n.T("arp: sweep failed"), "error", err)
		return
	}

	conn, _ := packetConn.(*net.UDPConn)

	defer func() { _ = conn.Close() }()

	for _, prefix := range sweepPrefixes() {
		for addr := range sweepTargets(prefix) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(sweepPacketGap):
			}

			_, _ = conn.WriteToUDPAddrPort([]byte{0}, netip.AddrPortFrom(addr, discardPort))
		}
	}
}

// sweepTargets yields every host address in prefix: all but the network and broadcast addresses.
func sweepTargets(prefix netip.Prefix) iter.Seq[netip.Addr] {
	return func(yield func(netip.Addr) bool) {
		for addr := prefix.Addr().Next(); prefix.Contains(addr.Next()); addr = addr.Next() {
			if !yield(addr) {
				return
			}
		}
	}
}

// sweepPrefixes returns this host's IPv4 subnets that are small enough to sweep.
func sweepPrefixes() []netip.Prefix {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		slog.Warn(i18n.T("arp: sweep failed"), "error", err)
		return nil
	}

	return sweepable(addrs)
}

// sweepable keeps the IPv4, non-loopback subnets from /24 to /30, masked to their network address.
func sweepable(addrs []net.Addr) []netip.Prefix {
	var prefixes []netip.Prefix

	for _, addr := range addrs {
		ipNet, isNet := addr.(*net.IPNet)
		if !isNet {
			continue
		}

		ip4 := ipNet.IP.To4()
		ones, bits := ipNet.Mask.Size()

		if ip4 == nil || ip4.IsLoopback() || bits != ipv4Bits || ones < minSweepPrefix || ones > maxSweepPrefix {
			continue
		}

		prefixes = append(prefixes, netip.PrefixFrom(netip.AddrFrom4([4]byte(ip4)), ones).Masked())
	}

	return prefixes
}
