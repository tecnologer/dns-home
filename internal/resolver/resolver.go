package resolver

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	localTTL       = 60
	forwardTimeout = 5 * time.Second
	udpTimeout     = 2 * time.Second
	tcpTimeout     = 3 * time.Second
	ipv4Labels     = 4
	routePort      = 9 // any port works: ownAddr never sends to it
)

type Server struct {
	store *store.Store
	arp   *arp.NeighbourTable
	udp   *dns.Client
	tcp   *dns.Client
	// tlsProxy is whether the TLS proxy runs; without it HTTPS services resolve to the device.
	tlsProxy bool
}

func New(db *store.Store, neigh *arp.NeighbourTable, tlsProxy bool) *Server {
	return &Server{
		store:    db,
		arp:      neigh,
		tlsProxy: tlsProxy,
		udp:      &dns.Client{Net: "udp", Timeout: udpTimeout},
		tcp:      &dns.Client{Net: "tcp", Timeout: tcpTimeout},
	}
}

func (srv *Server) ServeDNS(writer dns.ResponseWriter, req *dns.Msg) {
	// miekg/dns handlers get no context; bound the whole answer instead.
	ctx, cancel := context.WithTimeout(context.Background(), forwardTimeout)
	defer cancel()

	resp := srv.respond(ctx, req, addrOf(writer.RemoteAddr()))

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

	state := srv.store.Snapshot()
	if resp := srv.answerLocal(ctx, req, state, client); resp != nil {
		return resp
	}

	return srv.forward(ctx, req, state.Upstreams)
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

		return resp
	}

	label, local := localLabel(qname, domain)
	if !local {
		return nil
	}

	resp := reply(req)
	if label != "" { // the zone apex exists, with no records; anything else is unknown
		resp.Rcode = dns.RcodeNameError
	}

	return resp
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

	return nil
}

func (srv *Server) forward(ctx context.Context, req *dns.Msg, upstreams []string) *dns.Msg {
	for _, upstream := range upstreams {
		resp, _, err := srv.udp.ExchangeContext(ctx, req, upstream)
		if err == nil && resp.Truncated {
			resp, _, err = srv.tcp.ExchangeContext(ctx, req, upstream)
		}

		if err == nil {
			return resp
		}

		slog.Warn("dns: upstream failed", "upstream", upstream, "error", err)
	}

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
