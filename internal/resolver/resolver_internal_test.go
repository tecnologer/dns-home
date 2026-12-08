package resolver

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

// arpFixture has laptop (aa:bb:cc:dd:ee:ff) online at 192.168.1.20.
const arpFixture = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.20     0x1         0x2         AA:BB:CC:DD:EE:FF     *        eth0
`

type dnsCase struct {
	name   string
	qname  string
	qtype  uint16
	rcode  int
	answer string // "" = no answer records
}

func TestServerByIP(t *testing.T) {
	t.Parallel()

	runDNSCases(t, startResolver(t, true), []dnsCase{
		{
			name:   "fixed_ip",
			qname:  "nas.home.arpa.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "192.168.1.10",
		},
		{
			name:   "case_insensitive",
			qname:  "NAS.Home.Arpa.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "192.168.1.10",
		},
		{
			name:   "bare_name",
			qname:  "nas.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "192.168.1.10",
		},
		{
			name:   "ipv6_device",
			qname:  "v6box.home.arpa.",
			qtype:  dns.TypeAAAA,
			rcode:  dns.RcodeSuccess,
			answer: "fd00::5",
		},
		{
			name:  "a_query_for_ipv6_device",
			qname: "v6box.home.arpa.",
			qtype: dns.TypeA,
			rcode: dns.RcodeSuccess,
		},
		{
			name:  "aaaa_query_for_ipv4_device",
			qname: "nas.home.arpa.",
			qtype: dns.TypeAAAA,
			rcode: dns.RcodeSuccess,
		},
		{
			name:   "any_query_for_ipv4_device",
			qname:  "nas.home.arpa.",
			qtype:  dns.TypeANY,
			rcode:  dns.RcodeSuccess,
			answer: "192.168.1.10",
		},
		{
			name:   "any_query_for_ipv6_device",
			qname:  "v6box.home.arpa.",
			qtype:  dns.TypeANY,
			rcode:  dns.RcodeSuccess,
			answer: "fd00::5",
		},
	})
}

func TestServerLocalAnswersAreAuthoritative(t *testing.T) {
	t.Parallel()

	req := new(dns.Msg)
	req.SetQuestion("nas.home.arpa.", dns.TypeA)

	client := &dns.Client{}
	resp, _, err := client.ExchangeContext(t.Context(), req, startResolver(t, true))
	require.NoError(t, err)
	assert.True(t, resp.Authoritative, "dns-home owns the local domain")
	assert.True(t, resp.RecursionAvailable, "dns-home forwards everything else")
}

func TestOwnAddrWithoutClient(t *testing.T) {
	t.Parallel()

	addr, found := ownAddr(t.Context(), netip.Addr{})
	assert.False(t, found)
	assert.False(t, addr.IsValid())
}

func TestServerByMAC(t *testing.T) {
	t.Parallel()

	runDNSCases(t, startResolver(t, true), []dnsCase{
		{
			name:   "mac_in_arp_table",
			qname:  "laptop.home.arpa.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "192.168.1.20",
		},
		{
			name:  "mac_offline",
			qname: "phone.home.arpa.",
			qtype: dns.TypeA,
			rcode: dns.RcodeSuccess,
		},
		{
			name:   "reverse_lookup",
			qname:  "20.1.168.192.in-addr.arpa.",
			qtype:  dns.TypePTR,
			rcode:  dns.RcodeSuccess,
			answer: "laptop.home.arpa.",
		},
	})
}

func TestServerService(t *testing.T) {
	t.Parallel()

	// A device with a port resolves to this host, as seen from the client (127.0.0.1 here).
	runDNSCases(t, startResolver(t, true), []dnsCase{
		{
			name:   "service_with_domain",
			qname:  "moonraker.nas.home.arpa.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "127.0.0.1",
		},
		{
			name:   "service_without_domain",
			qname:  "Moonraker.NAS.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "127.0.0.1",
		},
		{
			name:   "reverse_lookup_names_the_device",
			qname:  "10.1.168.192.in-addr.arpa.",
			qtype:  dns.TypePTR,
			rcode:  dns.RcodeSuccess,
			answer: "nas.home.arpa.",
		},
		{
			name:  "unknown_service",
			qname: "fluidd.nas.home.arpa.",
			qtype: dns.TypeA,
			rcode: dns.RcodeNameError,
		},
	})
}

func TestServerHTTPSService(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		tlsProxy bool
		answer   string
	}{
		{
			name:     "tls_proxy_on_resolves_to_this_host",
			tlsProxy: true,
			answer:   "127.0.0.1",
		},
		{
			name:     "tls_proxy_off_resolves_to_the_device",
			tlsProxy: false,
			answer:   "192.168.1.10",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			runDNSCases(t, startResolver(t, test.tlsProxy), []dnsCase{
				{
					name:   "https_service",
					qname:  "web.nas.home.arpa.",
					qtype:  dns.TypeA,
					rcode:  dns.RcodeSuccess,
					answer: test.answer,
				},
			})
		})
	}
}

func TestServerNotFound(t *testing.T) {
	t.Parallel()

	runDNSCases(t, startResolver(t, true), []dnsCase{
		{
			name:  "zone_apex",
			qname: "home.arpa.",
			qtype: dns.TypeA,
			rcode: dns.RcodeSuccess,
		},
		{
			name:  "unknown_local_name",
			qname: "nope.home.arpa.",
			qtype: dns.TypeA,
			rcode: dns.RcodeNameError,
		},
		{
			name:  "unknown_bare_name",
			qname: "nope.",
			qtype: dns.TypeA,
			rcode: dns.RcodeNameError,
		},
	})
}

func TestServerForward(t *testing.T) {
	t.Parallel()

	runDNSCases(t, startResolver(t, true), []dnsCase{
		{
			name:   "forwarded",
			qname:  "example.com.",
			qtype:  dns.TypeA,
			rcode:  dns.RcodeSuccess,
			answer: "9.9.9.9",
		},
		{
			name:   "unknown_reverse_forwarded",
			qname:  "1.1.1.1.in-addr.arpa.",
			qtype:  dns.TypePTR,
			rcode:  dns.RcodeSuccess,
			answer: "9.9.9.9",
		},
	})
}

func TestServerUpstreamDown(t *testing.T) {
	t.Parallel()

	states := testStore(t, t.TempDir())
	require.NoError(t, states.Update(func(state *store.State) error {
		state.Upstreams = []string{"127.0.0.1:1"} // nothing listens here
		return nil
	}))

	addr := startDNS(t, New(states, arp.New(os.DevNull), true))

	runDNSCases(t, addr, []dnsCase{
		{
			name:  "servfail",
			qname: "example.com.",
			qtype: dns.TypeA,
			rcode: dns.RcodeServerFailure,
		},
	})
}

func TestParsePTR(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		qname     string
		want      netip.Addr
		wantValid bool
	}{
		{
			name:      "valid_ipv4",
			qname:     "20.1.168.192.in-addr.arpa.",
			want:      netip.MustParseAddr("192.168.1.20"),
			wantValid: true,
		},
		{
			name:  "not_reverse_zone",
			qname: "example.com.",
		},
		{
			name:  "too_few_labels",
			qname: "1.168.192.in-addr.arpa.",
		},
		{
			name:  "not_a_number",
			qname: "x.1.168.192.in-addr.arpa.",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, valid := parsePTR(test.qname)
			require.Equal(t, test.wantValid, valid)
			assert.Equal(t, test.want, got)
		})
	}
}

// startResolver starts a resolver with test devices, the ARP fixture and a stub upstream answering 9.9.9.9.
func startResolver(t *testing.T, tlsProxy bool) string {
	t.Helper()

	upstream := startDNS(t, dns.HandlerFunc(func(writer dns.ResponseWriter, req *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = append(resp.Answer, &dns.A{Hdr: header(req.Question[0].Name, dns.TypeA), A: net.ParseIP("9.9.9.9")})
		_ = writer.WriteMsg(resp)
	}))

	dir := t.TempDir()
	arpPath := filepath.Join(dir, "arp")
	require.NoError(t, os.WriteFile(arpPath, []byte(arpFixture), 0o600))

	states := testStore(t, dir)
	require.NoError(t, states.Update(func(state *store.State) error {
		state.Upstreams = []string{upstream}
		state.Devices = []store.Device{
			{Name: "moonraker.nas", IP: "192.168.1.10", Port: 7125}, // before nas: PTR must skip it
			{Name: "nas", IP: "192.168.1.10", Services: []store.Service{{Name: "web", Port: 8443, Protocol: store.ProtoHTTPS}}},
			{Name: "laptop", MAC: "aa:bb:cc:dd:ee:ff"}, // present in arpFixture
			{Name: "phone", MAC: "de:ad:be:ef:00:01"},  // not on the network
			{Name: "v6box", IP: "fd00::5"},
		}

		return nil
	}))

	return startDNS(t, New(states, arp.New(arpPath), tlsProxy))
}

func runDNSCases(t *testing.T, addr string, cases []dnsCase) {
	t.Helper()

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			req := new(dns.Msg)
			req.SetQuestion(test.qname, test.qtype)

			client := &dns.Client{}
			resp, _, err := client.ExchangeContext(t.Context(), req, addr)
			require.NoError(t, err)
			require.Equal(t, dns.RcodeToString[test.rcode], dns.RcodeToString[resp.Rcode])
			assert.Equal(t, test.answer, firstAnswer(t, resp))
		})
	}
}

func startDNS(t *testing.T, handler dns.Handler) string {
	t.Helper()

	var listener net.ListenConfig

	conn, err := listener.ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	require.NoError(t, err)

	// TCP on the same port, for truncated UDP replies.
	tcp, err := listener.Listen(t.Context(), "tcp", conn.LocalAddr().String())
	require.NoError(t, err)

	serve(t, &dns.Server{PacketConn: conn, Handler: handler})
	serve(t, &dns.Server{Listener: tcp, Handler: handler})

	return conn.LocalAddr().String()
}

func serve(t *testing.T, srv *dns.Server) {
	t.Helper()

	started := make(chan struct{})
	srv.NotifyStartedFunc = func() { close(started) }

	go func() { _ = srv.ActivateAndServe() }()

	t.Cleanup(func() { _ = srv.Shutdown() })
	<-started
}

func testStore(t *testing.T, dir string) *store.Store {
	t.Helper()

	states, err := store.Open(filepath.Join(dir, "state.json"))
	require.NoError(t, err)

	return states
}

func firstAnswer(t *testing.T, resp *dns.Msg) string {
	t.Helper()

	if len(resp.Answer) == 0 {
		return ""
	}

	switch record := resp.Answer[0].(type) {
	case *dns.A:
		return record.A.String()
	case *dns.AAAA:
		return record.AAAA.String()
	case *dns.PTR:
		return record.Ptr
	default:
		return record.String()
	}
}
