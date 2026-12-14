// Package discover lists devices on the LAN that aren't registered yet, with the name they
// announce, so the admin can add one without looking up its MAC. Nothing here registers a
// device or makes a name resolve.
package discover

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	refreshInterval = 30 * time.Second
	lookupTimeout   = 500 * time.Millisecond
	renameAfter     = time.Hour      // ask a device that gave no name again after this
	forgetAfter     = 24 * time.Hour // drop a device not seen for this long
	maxLookups      = 8
	mdnsPort        = 5353
)

// Host is a device seen on the LAN. Name is what it announced (raw, maybe empty); Random is
// whether its MAC is locally administered, as phones' private Wi-Fi addresses are.
type Host struct {
	MAC    string
	Addr   netip.Addr
	Name   string
	Random bool
}

type tracked struct {
	addr     netip.Addr
	lastSeen time.Time
	askedAt  time.Time // when mDNS was last asked for this addr; zero means not yet
	mdnsName string
}

type dhcpName struct {
	name string
	seen time.Time
}

// Discoverer tracks the LAN's neighbours in memory and names them over mDNS and DHCP.
type Discoverer struct {
	states     *store.Store
	neighbours func() map[string]netip.Addr
	lanIP      func(ctx context.Context) string
	// lookupName asks a device for its name; faked in tests.
	lookupName func(ctx context.Context, addr netip.Addr) string
	dhcpAddr   string // where to read DHCP requests; a free port in tests

	mu    sync.RWMutex
	hosts map[string]*tracked
	dhcp  map[string]dhcpName // MAC to the hostname it sent in a DHCP request
}

// New returns a Discoverer fed by neighbours (MAC to IPv4, as arp.NeighbourTable.Neighbours)
// that keeps only addresses on the LAN of lanIP (as cert.LANIP).
func New(
	states *store.Store, neighbours func() map[string]netip.Addr, lanIP func(ctx context.Context) string,
) *Discoverer {
	return &Discoverer{
		states:     states,
		neighbours: neighbours,
		lanIP:      lanIP,
		lookupName: mdnsName,
		dhcpAddr:   dhcpAddr,
		hosts:      map[string]*tracked{},
		dhcp:       map[string]dhcpName{},
	}
}

// Run listens for DHCP hostnames and refreshes the list every 30s until ctx ends.
func (disc *Discoverer) Run(ctx context.Context) {
	go disc.listenDHCP(ctx, disc.dhcpAddr)

	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()

	for {
		disc.Scan(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Hosts returns the devices seen recently, sorted by address.
func (disc *Discoverer) Hosts() []Host {
	disc.mu.RLock()
	defer disc.mu.RUnlock()

	hosts := make([]Host, 0, len(disc.hosts))
	for mac, host := range disc.hosts {
		name := host.mdnsName
		if name == "" {
			name = disc.dhcp[mac].name
		}

		hosts = append(hosts, Host{MAC: mac, Addr: host.addr, Name: name, Random: isRandom(mac)})
	}

	slices.SortFunc(hosts, func(left, right Host) int { return left.Addr.Compare(right.Addr) })

	return hosts
}

// Pending splits hosts into the ones to offer (not registered, not ignored) and the ignored
// ones. A device registered by MAC hides that MAC; one registered by IP hides that address.
func Pending(hosts []Host, state store.State) ([]Host, []Host) {
	var shown, ignored []Host

	for _, host := range hosts {
		switch {
		case registered(host, state):
		case slices.Contains(state.Ignored, host.MAC):
			ignored = append(ignored, host)
		default:
			shown = append(shown, host)
		}
	}

	return shown, ignored
}

func registered(host Host, state store.State) bool {
	return slices.ContainsFunc(state.Devices, func(dev store.Device) bool {
		return dev.MAC == host.MAC || (dev.IP != "" && dev.IP == host.Addr.String())
	})
}

// Scan refreshes the list and asks the new devices their names, returning when it's done.
func (disc *Discoverer) Scan(ctx context.Context) {
	disc.Refresh(ctx)
	disc.nameMissing(ctx, time.Now())
}

// Refresh rereads the neighbours and forgets devices gone for a day. It asks no names; Run does.
func (disc *Discoverer) Refresh(ctx context.Context) {
	now := time.Now()

	disc.merge(now, disc.neighbours(), lanPrefix(disc.lanIP(ctx), interfacePrefixes()))
	disc.prune(now)
}

// merge records the neighbours on lan (all of them when lan is invalid) as seen at now.
func (disc *Discoverer) merge(now time.Time, neighbours map[string]netip.Addr, lan netip.Prefix) {
	disc.mu.Lock()
	defer disc.mu.Unlock()

	for mac, addr := range neighbours {
		if lan.IsValid() && !lan.Contains(addr) {
			continue
		}

		host, found := disc.hosts[mac]
		if !found || host.addr != addr { // new, or a new address that may answer differently
			host = &tracked{addr: addr}
			disc.hosts[mac] = host
		}

		host.lastSeen = now
	}
}

func (disc *Discoverer) prune(now time.Time) {
	disc.mu.Lock()
	defer disc.mu.Unlock()

	for mac, host := range disc.hosts {
		if now.Sub(host.lastSeen) > forgetAfter {
			delete(disc.hosts, mac)
		}
	}

	for mac, seen := range disc.dhcp {
		if now.Sub(seen.seen) > forgetAfter {
			delete(disc.dhcp, mac)
		}
	}
}

// nameMissing asks, over mDNS, each offered device that has no name yet, at most maxLookups
// at a time.
func (disc *Discoverer) nameMissing(ctx context.Context, now time.Time) {
	shown, _ := Pending(disc.Hosts(), disc.states.Snapshot())

	disc.mu.RLock()

	var targets []Host

	for _, host := range shown {
		tracked := disc.hosts[host.MAC]
		if tracked.mdnsName == "" && (tracked.askedAt.IsZero() || now.Sub(tracked.askedAt) > renameAfter) {
			targets = append(targets, host)
		}
	}

	disc.mu.RUnlock()

	slots := make(chan struct{}, maxLookups)

	var wait sync.WaitGroup

	for _, host := range targets {
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()

			disc.setMDNSName(host, disc.lookupName(ctx, host.Addr), now)
		})
	}

	wait.Wait()
}

func (disc *Discoverer) setMDNSName(host Host, name string, now time.Time) {
	disc.mu.Lock()
	defer disc.mu.Unlock()

	tracked, found := disc.hosts[host.MAC]
	if !found || tracked.addr != host.Addr { // moved while we asked
		return
	}

	tracked.askedAt, tracked.mdnsName = now, name

	if name != "" {
		slog.Debug(i18n.T("discover: mDNS name"), "mac", host.MAC, "name", name)
	}
}

func (disc *Discoverer) setDHCPName(mac, name string, now time.Time) {
	disc.mu.Lock()
	defer disc.mu.Unlock()

	disc.dhcp[mac] = dhcpName{name: name, seen: now}

	slog.Debug(i18n.T("discover: DHCP hostname"), "mac", mac, "name", name)
}

// mdnsName asks the device at addr for its name with a unicast mDNS reverse lookup (RFC 6762
// legacy unicast: it answers to our port, so nothing binds 5353). "" when it doesn't answer.
func mdnsName(ctx context.Context, addr netip.Addr) string {
	return askName(ctx, netip.AddrPortFrom(addr, mdnsPort), addr)
}

// askName asks server for the PTR name of addr; "" when there's none.
func askName(ctx context.Context, server netip.AddrPort, addr netip.Addr) string {
	rev, err := dns.ReverseAddr(addr.String())
	if err != nil {
		return ""
	}

	query := new(dns.Msg)
	query.SetQuestion(rev, dns.TypePTR)

	client := &dns.Client{Net: "udp", Timeout: lookupTimeout}

	resp, _, err := client.ExchangeContext(ctx, query, server.String())
	if err != nil {
		return ""
	}

	for _, answer := range resp.Answer {
		ptr, isPTR := answer.(*dns.PTR)
		if isPTR {
			return ptr.Ptr
		}
	}

	return ""
}

// lanPrefix returns the prefix among prefixes that holds lanIP, or the zero Prefix.
func lanPrefix(lanIP string, prefixes []netip.Prefix) netip.Prefix {
	addr, err := netip.ParseAddr(lanIP)
	if err != nil {
		return netip.Prefix{}
	}

	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return prefix.Masked()
		}
	}

	return netip.Prefix{}
}

func interfacePrefixes() []netip.Prefix {
	addrs, _ := net.InterfaceAddrs() // on error, no prefixes: Refresh then keeps every neighbour

	prefixes := make([]netip.Prefix, 0, len(addrs))

	for _, addr := range addrs {
		prefix, err := netip.ParsePrefix(addr.String())
		if err == nil && prefix.Addr().Is4() {
			prefixes = append(prefixes, prefix)
		}
	}

	return prefixes
}

// isRandom reports whether mac is locally administered, as private (randomized) Wi-Fi
// addresses are, so it may change.
func isRandom(mac string) bool {
	hw, err := net.ParseMAC(mac)

	return err == nil && hw[0]&0x02 != 0
}
