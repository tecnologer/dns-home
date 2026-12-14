package resolver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	localTTL       = 60
	negativeTTL    = 5                       // how long clients may cache "no such name": a new device shows up within seconds
	resolveTimeout = 1500 * time.Millisecond // the longest an external name may take
	maxInflight    = 64                      // upstream lookups at once; more get SERVFAIL
	ipv4Labels     = 4
	routePort      = 9 // any port works: ownAddr never sends to it
)

type Server struct {
	store *store.Store
	arp   *arp.NeighbourTable
	udp   *dns.Client
	tcp   *dns.Client
	cache *cache
	stats *counters
	// slots holds one token per upstream lookup in progress, up to maxInflight.
	slots chan struct{}
	// tlsProxy is whether the TLS proxy runs; without it HTTPS services resolve to the device.
	tlsProxy bool
}

func New(db *store.Store, neigh *arp.NeighbourTable, tlsProxy bool) *Server {
	return &Server{
		store:    db,
		arp:      neigh,
		tlsProxy: tlsProxy,
		udp:      &dns.Client{Net: "udp"}, // the context's deadline bounds each exchange
		tcp:      &dns.Client{Net: "tcp"},
		cache:    newCache(),
		stats:    newCounters(),
		slots:    make(chan struct{}, maxInflight),
	}
}

func (srv *Server) ServeDNS(writer dns.ResponseWriter, req *dns.Msg) {
	// miekg/dns handlers get no context; bound the whole answer instead.
	ctx, cancel := context.WithTimeout(context.Background(), resolveTimeout)
	defer cancel()

	resp := toClient(req, srv.respond(ctx, req, addrOf(writer.RemoteAddr())))

	if _, udp := writer.RemoteAddr().(*net.UDPAddr); udp {
		size := dns.MinMsgSize
		if opt := req.IsEdns0(); opt != nil {
			size = int(opt.UDPSize())
		}

		resp.Truncate(size)
	}

	_ = writer.WriteMsg(resp)
}

func (srv *Server) respond(ctx context.Context, req *dns.Msg, client netip.Addr) *dns.Msg {
	if len(req.Question) != 1 {
		resp := new(dns.Msg)
		resp.SetRcode(req, dns.RcodeFormatError)

		return resp
	}

	if req.Opcode != dns.OpcodeQuery { // NOTIFY: dns-home is no secondary server
		resp := new(dns.Msg)
		resp.SetRcode(req, dns.RcodeNotImplemented)

		return resp
	}

	state := srv.store.Snapshot()
	if resp := srv.answerLocal(ctx, req, state, client); resp != nil {
		return resp
	}

	return srv.resolve(ctx, req, state.Upstreams)
}

// resolve answers an external name from the cache, from a lookup already in progress for
// the same question, or by leading a new one.
func (srv *Server) resolve(ctx context.Context, req *dns.Msg, upstreams []string) *dns.Msg {
	start := time.Now()
	resp, fromPi := srv.lookup(ctx, req, upstreams)
	srv.stats.external(time.Since(start), fromPi)

	return resp
}

// lookup is resolve without the counting. It also returns whether the answer came from the
// Pi: the cache, or a lookup another query led.
func (srv *Server) lookup(ctx context.Context, req *dns.Msg, upstreams []string) (*dns.Msg, bool) {
	key := keyOf(req)
	hit, lookup, leader := srv.cache.begin(key, strings.Join(upstreams, ","))

	switch {
	case leader:
		return srv.answer(req, srv.lead(ctx, req, upstreams, key, lookup)), false
	case hit != nil:
		return srv.answer(req, hit), true
	}

	select {
	case <-lookup.done:
		return srv.answer(req, lookup.result), true
	case <-ctx.Done():
		return servfail(req), true
	}
}

// lead runs the upstream lookup that every identical query waits for. It has its own
// deadline, so a client that leaves doesn't cancel it for the others.
func (srv *Server) lead(ctx context.Context, req *dns.Msg, upstreams []string, key cacheKey, lookup *flight) *entry {
	select {
	case srv.slots <- struct{}{}:
		defer func() { <-srv.slots }()
	default:
		slog.Warn(i18n.T("dns: too many upstream lookups at once"))

		return srv.cache.finish(key, lookup, nil)
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resolveTimeout)
	defer cancel()

	resp, err := srv.race(ctx, req, upstreams)
	if err != nil {
		slog.Warn(i18n.T("dns: no upstream answered"), "error", err)
	}

	return srv.cache.finish(key, lookup, resp)
}

func (srv *Server) answer(req *dns.Msg, stored *entry) *dns.Msg {
	if stored == nil {
		return servfail(req)
	}

	resp := srv.cache.reply(stored)
	if resp == nil {
		return servfail(req)
	}

	return resp
}

// answerLocal answers registered device names (NAME.<domain> or NAME), anything else under
// the local domain, bare single-label names and reverse lookups of registered devices.
// It returns nil when the query must be forwarded.
func (srv *Server) answerLocal(ctx context.Context, req *dns.Msg, state store.State, client netip.Addr) *dns.Msg {
	question := req.Question[0]
	domain := dns.Fqdn(state.Domain)

	if question.Qtype == dns.TypePTR {
		return srv.answerPTR(req, state, domain)
	}

	qname := strings.ToLower(question.Name)

	if dev, found := state.Lookup(qname); found {
		resp := reply(req)

		// Not found: registered by MAC but not currently on the network.
		if addr, found := srv.addrFor(ctx, dev, client); found {
			resp.Answer = append(resp.Answer, addressRecords(question, addr)...)
		}

		return withSOA(resp, qname, domain)
	}

	label, local := localLabel(qname, domain)
	if !local {
		return nil
	}

	resp := reply(req)

	switch {
	case label != "": // the zone apex exists, with only its SOA; anything else is unknown
		resp.Rcode = dns.RcodeNameError
	case question.Qtype == dns.TypeSOA || question.Qtype == dns.TypeANY:
		resp.Answer = append(resp.Answer, soa(domain))
	}

	return withSOA(resp, qname, domain)
}

// withSOA adds zone's SOA to an answer with no records for a name in zone, so clients
// cache the negative answer for negativeTTL seconds only (RFC 2308).
func withSOA(resp *dns.Msg, qname, zone string) *dns.Msg {
	if len(resp.Answer) == 0 && dns.IsSubDomain(zone, qname) {
		resp.Ns = append(resp.Ns, soa(zone))
	}

	return resp
}

// soa is dns-home's SOA for zone, named as RFC 6303 does.
func soa(zone string) *dns.SOA {
	return &dns.SOA{
		Hdr:     dns.RR_Header{Name: zone, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: negativeTTL},
		Ns:      "localhost.",
		Mbox:    "nobody.invalid.",
		Refresh: 3600,
		Retry:   1200,
		Expire:  604800,
		Minttl:  negativeTTL,
	}
}

// addrFor returns the address to answer for dev. A device with a port is served by the
// HTTP proxy, or the TLS proxy when it's on, so its name resolves to this host's own
// address as seen by the client.
func (srv *Server) addrFor(ctx context.Context, dev store.Device, client netip.Addr) (netip.Addr, bool) {
	if dev.Port != 0 && (!dev.TLS || srv.tlsProxy) {
		return ownAddr(ctx, client)
	}

	return dev.Addr(srv.arp.Lookup)
}

// ownAddr returns this host's address on the route to client. Connecting a UDP socket
// picks the route without sending anything.
func ownAddr(ctx context.Context, client netip.Addr) (netip.Addr, bool) {
	if !client.IsValid() {
		return netip.Addr{}, false
	}

	var dialer net.Dialer

	conn, err := dialer.DialContext(ctx, "udp", netip.AddrPortFrom(client, routePort).String())
	if err != nil {
		return netip.Addr{}, false
	}

	defer func() { _ = conn.Close() }()

	addr := addrOf(conn.LocalAddr())

	return addr, addr.IsValid()
}

func addrOf(addr net.Addr) netip.Addr {
	addrPort, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.Addr{}
	}

	return addrPort.Addr().Unmap()
}

// localLabel returns the device label a query name refers to, and whether the name is local at all.
func localLabel(qname, domain string) (string, bool) {
	switch {
	case qname == domain:
		return "", true
	case strings.HasSuffix(qname, "."+domain):
		return strings.TrimSuffix(qname, "."+domain), true
	case dns.CountLabel(qname) == 1:
		return strings.TrimSuffix(qname, "."), true
	default:
		return "", false
	}
}

// addressRecords returns the A or AAAA record for addr if the question asks for that type.
func addressRecords(question dns.Question, addr netip.Addr) []dns.RR {
	wantsA := question.Qtype == dns.TypeA || question.Qtype == dns.TypeANY
	wantsAAAA := question.Qtype == dns.TypeAAAA || question.Qtype == dns.TypeANY

	switch {
	case addr.Is4() && wantsA:
		return []dns.RR{&dns.A{Hdr: header(question.Name, dns.TypeA), A: addr.AsSlice()}}
	case addr.Is6() && wantsAAAA:
		return []dns.RR{&dns.AAAA{Hdr: header(question.Name, dns.TypeAAAA), AAAA: addr.AsSlice()}}
	default:
		return nil
	}
}

func (srv *Server) answerPTR(req *dns.Msg, state store.State, domain string) *dns.Msg {
	question := req.Question[0]

	target, isIPv4 := parsePTR(strings.ToLower(question.Name))
	if !isIPv4 {
		return nil
	}

	for _, dev := range state.Devices {
		if dev.Port != 0 { // a service on the device, not the device itself
			continue
		}

		if addr, found := dev.Addr(srv.arp.Lookup); found && addr == target {
			resp := reply(req)
			resp.Answer = append(resp.Answer, &dns.PTR{Hdr: header(question.Name, dns.TypePTR), Ptr: dev.Name + "." + domain})

			return resp
		}
	}

	zone, private := reverseZone(target)
	if !private { // public addresses are the internet's to answer
		return nil
	}

	resp := reply(req)
	resp.Rcode = dns.RcodeNameError
	resp.Ns = append(resp.Ns, soa(zone))

	return resp
}

// reverseZone returns the RFC 6303 reverse zone of a private, loopback or link-local IPv4
// address. Those names only mean something on this network, so they're never forwarded.
func reverseZone(addr netip.Addr) (string, bool) {
	octets := addr.As4()

	switch {
	case addr.IsLoopback():
		return "127.in-addr.arpa.", true
	case octets[0] == 10:
		return "10.in-addr.arpa.", true
	case addr.IsPrivate() || addr.IsLinkLocalUnicast(): // 172.16/12, 192.168/16, 169.254/16
		return fmt.Sprintf("%d.%d.in-addr.arpa.", octets[1], octets[0]), true
	default:
		return "", false
	}
}

func servfail(req *dns.Msg) *dns.Msg {
	resp := new(dns.Msg)
	resp.SetRcode(req, dns.RcodeServerFailure)

	return resp
}

func reply(req *dns.Msg) *dns.Msg {
	resp := new(dns.Msg)
	resp.SetReply(req)
	resp.Authoritative = true
	resp.RecursionAvailable = true

	return resp
}

func header(name string, rrType uint16) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: rrType, Class: dns.ClassINET, Ttl: localTTL}
}

// parsePTR turns "20.1.168.192.in-addr.arpa." into 192.168.1.20.
func parsePTR(qname string) (netip.Addr, bool) {
	rest, isReverse := strings.CutSuffix(qname, ".in-addr.arpa.")
	if !isReverse {
		return netip.Addr{}, false
	}

	parts := strings.Split(rest, ".")
	if len(parts) != ipv4Labels {
		return netip.Addr{}, false
	}

	slices.Reverse(parts)
	addr, err := netip.ParseAddr(strings.Join(parts, "."))

	return addr, err == nil
}
