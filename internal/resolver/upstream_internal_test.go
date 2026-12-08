package resolver

import (
	"context"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

const clientID = 4242

func TestForwardUsesOwnQueryID(t *testing.T) {
	t.Parallel()

	seen := make(chan uint16, 2)
	addr := startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		seen <- req.Id

		answerA(writer, req)
	})

	for _, name := range []string{"example.com.", "example.org."} { // two names: the cache answers a repeat
		req := clientQuery()
		req.Question[0].Name = name

		resp := query(t, addr, req)
		assert.Equal(t, uint16(clientID), resp.Id, "the client gets its own ID back")
	}

	first, second := <-seen, <-seen
	assert.False(t, first == clientID && second == clientID, "the upstream must not see the client's ID")
}

func TestForwardAcceptsMatchingReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mangle func(resp *dns.Msg)
	}{
		{
			name:   "same_question",
			mangle: func(*dns.Msg) {},
		},
		{
			name:   "name_case_differs",
			mangle: func(resp *dns.Msg) { resp.Question[0].Name = "EXAMPLE.com." },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resp := query(t, startMangler(t, test.mangle), clientQuery())
			require.Equal(t, "NOERROR", dns.RcodeToString[resp.Rcode])
			assert.Equal(t, "9.9.9.9", firstAnswer(t, resp))
			assert.Equal(t, "example.com.", resp.Question[0].Name, "the client gets its own question back")
		})
	}
}

func TestForwardRejectsMismatchedReply(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mangle func(resp *dns.Msg)
	}{
		{
			name:   "other_name",
			mangle: func(resp *dns.Msg) { resp.Question[0].Name = "evil.com." },
		},
		{
			name:   "other_type",
			mangle: func(resp *dns.Msg) { resp.Question[0].Qtype = dns.TypeAAAA },
		},
		{
			name:   "other_class",
			mangle: func(resp *dns.Msg) { resp.Question[0].Qclass = dns.ClassCHAOS },
		},
		{
			name:   "no_question",
			mangle: func(resp *dns.Msg) { resp.Question = nil },
		},
		{
			name:   "not_a_response",
			mangle: func(resp *dns.Msg) { resp.Response = false },
		},
		{
			name:   "other_opcode",
			mangle: func(resp *dns.Msg) { resp.Opcode = dns.OpcodeStatus },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			resp := query(t, startMangler(t, test.mangle), clientQuery())
			require.Equal(t, "SERVFAIL", dns.RcodeToString[resp.Rcode])
			assert.Empty(t, resp.Answer)
		})
	}
}

func TestForwardRewritesEDNS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		client func(req *dns.Msg)
		wantDO bool
		wantCD bool
	}{
		{
			name:   "client_without_edns",
			client: func(*dns.Msg) {},
		},
		{
			name: "client_options_dropped_flags_kept",
			client: func(req *dns.Msg) {
				req.CheckingDisabled = true
				req.SetEdns0(4096, true)
				opt := req.IsEdns0()
				opt.Option = append(opt.Option,
					&dns.EDNS0_COOKIE{Code: dns.EDNS0COOKIE, Cookie: "0102030405060708"},
					&dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: net.ParseIP("203.0.113.0").To4()},
					&dns.EDNS0_PADDING{Padding: make([]byte, 8)},
				)
			},
			wantDO: true,
			wantCD: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			seen := make(chan *dns.Msg, 1)
			addr := startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
				seen <- req.Copy()

				answerA(writer, req)
			})

			req := clientQuery()
			test.client(req)
			query(t, addr, req)

			upstream := <-seen
			opt := upstream.IsEdns0()
			require.NotNil(t, opt, "the upstream always gets dns-home's own OPT")
			assert.Equal(t, uint16(1232), opt.UDPSize())
			assert.Empty(t, opt.Option)
			assert.Equal(t, test.wantDO, opt.Do())
			assert.Equal(t, test.wantCD, upstream.CheckingDisabled)
		})
	}
}

func TestForwardRebuildsClientOPT(t *testing.T) {
	t.Parallel()

	addr := startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		resp := aReply(req, "9.9.9.9")
		resp.SetEdns0(4096, true)
		opt := resp.IsEdns0()
		opt.Option = append(opt.Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID, Nsid: "6e73"})
		_ = writer.WriteMsg(resp)
	})

	t.Run("client_without_edns", func(t *testing.T) {
		t.Parallel()

		resp := query(t, addr, clientQuery())
		assert.Nil(t, resp.IsEdns0())
		assert.Equal(t, "9.9.9.9", firstAnswer(t, resp))
	})

	t.Run("client_with_edns", func(t *testing.T) {
		t.Parallel()

		req := clientQuery()
		req.SetEdns0(4096, false)

		resp := query(t, addr, req)
		opt := resp.IsEdns0()
		require.NotNil(t, opt)
		assert.Equal(t, uint16(1232), opt.UDPSize())
		assert.Empty(t, opt.Option, "the upstream's options never reach the client")
		assert.False(t, opt.Do(), "DO echoes the client's")
		assert.Equal(t, 1, countOPT(resp))
	})
}

func TestForwardTruncatedRetriesTCP(t *testing.T) {
	t.Parallel()

	addr := startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		if _, udp := writer.RemoteAddr().(*net.UDPAddr); udp {
			resp := new(dns.Msg)
			resp.SetReply(req)
			resp.Truncated = true
			_ = writer.WriteMsg(resp)

			return
		}

		answerA(writer, req)
	})

	req := clientQuery()
	req.SetEdns0(4096, false)

	resp := query(t, addr, req)
	assert.False(t, resp.Truncated)
	assert.Equal(t, "9.9.9.9", firstAnswer(t, resp))
}

func TestForwardHedges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		upstreams []dns.HandlerFunc
		rcode     int
		answer    string
	}{
		{
			name:      "primary_answers",
			upstreams: []dns.HandlerFunc{answering("1.1.1.1"), answering("2.2.2.2")},
			rcode:     dns.RcodeSuccess,
			answer:    "1.1.1.1",
		},
		{
			name:      "silent_primary_hedged",
			upstreams: []dns.HandlerFunc{silent, answering("2.2.2.2")},
			rcode:     dns.RcodeSuccess,
			answer:    "2.2.2.2",
		},
		{
			name:      "nxdomain_wins",
			upstreams: []dns.HandlerFunc{failing(dns.RcodeNameError), answering("2.2.2.2")},
			rcode:     dns.RcodeNameError,
		},
		{
			name:      "servfail_tries_next",
			upstreams: []dns.HandlerFunc{failing(dns.RcodeServerFailure), answering("2.2.2.2")},
			rcode:     dns.RcodeSuccess,
			answer:    "2.2.2.2",
		},
		{
			name:      "no_winner_returns_first_reply",
			upstreams: []dns.HandlerFunc{failing(dns.RcodeRefused), silent},
			rcode:     dns.RcodeRefused,
		},
		{
			name:      "all_silent_servfail",
			upstreams: []dns.HandlerFunc{silent, silent},
			rcode:     dns.RcodeServerFailure,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			addr := startForwarder(t, test.upstreams...)

			start := time.Now()
			resp := query(t, addr, clientQuery())
			elapsed := time.Since(start)

			require.Equal(t, dns.RcodeToString[test.rcode], dns.RcodeToString[resp.Rcode])
			assert.Equal(t, test.answer, firstAnswer(t, resp))
			// Asking in turn took 2 s per silent upstream; the whole lookup now has 1.5 s.
			assert.Less(t, elapsed, 1700*time.Millisecond)
		})
	}
}

func TestForwardSilentPrimaryCostsLittle(t *testing.T) {
	t.Parallel()

	addr := startForwarder(t, silent, answering("2.2.2.2"))

	start := time.Now()
	resp := query(t, addr, clientQuery())
	elapsed := time.Since(start)

	assert.Equal(t, "2.2.2.2", firstAnswer(t, resp))
	assert.Less(t, elapsed, time.Second, "about one hedge delay, not a timeout")
}

func TestExchangeStopsWhenCancelled(t *testing.T) {
	t.Parallel()

	srv := New(testStore(t, t.TempDir()), arp.New(os.DevNull), true)
	upstream := startDNS(t, dns.HandlerFunc(silent))

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	_, err := srv.exchange(ctx, clientQuery(), upstream)
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second, "a cancelled attempt must not wait for its read timeout")
}

func TestNotifyNotForwarded(t *testing.T) {
	t.Parallel()

	var count atomic.Int32

	req := clientQuery()
	req.Opcode = dns.OpcodeNotify

	resp := query(t, startForwarder(t, counting(&count, answering("1.1.1.1"))), req)
	assert.Equal(t, "NOTIMP", dns.RcodeToString[resp.Rcode], "dns-home is no secondary server")
	assert.Zero(t, count.Load())
}

// silent is an upstream that never answers.
func silent(dns.ResponseWriter, *dns.Msg) {}

// answering is an upstream that answers ip.
func answering(ip string) dns.HandlerFunc {
	return func(writer dns.ResponseWriter, req *dns.Msg) {
		_ = writer.WriteMsg(aReply(req, ip))
	}
}

// failing is an upstream that answers rcode with no records.
func failing(rcode int) dns.HandlerFunc {
	return func(writer dns.ResponseWriter, req *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetRcode(req, rcode)
		_ = writer.WriteMsg(resp)
	}
}

// startForwarder starts a resolver with no devices whose upstreams run handlers, in order.
func startForwarder(t *testing.T, handlers ...dns.HandlerFunc) string {
	t.Helper()

	return startDNS(t, newForwarder(t, handlers...))
}

// newForwarder is startForwarder without starting the resolver.
func newForwarder(t *testing.T, handlers ...dns.HandlerFunc) *Server {
	t.Helper()

	upstreams := make([]string, 0, len(handlers))
	for _, handler := range handlers {
		upstreams = append(upstreams, startDNS(t, handler))
	}

	states := testStore(t, t.TempDir())
	require.NoError(t, states.Update(func(state *store.State) error {
		state.Upstreams = upstreams
		return nil
	}))

	return New(states, arp.New(os.DevNull), true)
}

// startMangler starts a resolver whose upstream answers 9.9.9.9 after mangle changes the reply.
func startMangler(t *testing.T, mangle func(resp *dns.Msg)) string {
	t.Helper()

	return startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		resp := aReply(req, "9.9.9.9")
		mangle(resp)
		_ = writer.WriteMsg(resp)
	})
}

func clientQuery() *dns.Msg {
	req := new(dns.Msg)
	req.SetQuestion("example.com.", dns.TypeA)
	req.Id = clientID

	return req
}

func query(t *testing.T, addr string, req *dns.Msg) *dns.Msg {
	t.Helper()

	client := &dns.Client{}
	resp, _, err := client.ExchangeContext(t.Context(), req, addr)
	require.NoError(t, err)

	return resp
}

// aReply answers req with ip.
func aReply(req *dns.Msg, ip string) *dns.Msg {
	resp := new(dns.Msg)
	resp.SetReply(req)
	resp.Answer = append(resp.Answer, &dns.A{Hdr: header(req.Question[0].Name, dns.TypeA), A: net.ParseIP(ip)})

	return resp
}

func answerA(writer dns.ResponseWriter, req *dns.Msg) {
	_ = writer.WriteMsg(aReply(req, "9.9.9.9"))
}

func countOPT(resp *dns.Msg) int {
	count := 0

	for _, record := range resp.Extra {
		if record.Header().Rrtype == dns.TypeOPT {
			count++
		}
	}

	return count
}
