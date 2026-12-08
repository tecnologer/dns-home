package resolver

import (
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/store"
)

func TestTTLForPositive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		resp *dns.Msg
		size int
		want time.Duration
	}{
		{
			name: "lowest_ttl",
			resp: withAnswers(dns.RcodeSuccess, aRecord(300), aRecord(60)),
			want: time.Minute,
		},
		{
			name: "capped_at_an_hour",
			resp: withAnswers(dns.RcodeSuccess, aRecord(86400)),
			want: time.Hour,
		},
		{
			name: "opt_is_no_ttl",
			resp: withExtra(withAnswers(dns.RcodeSuccess, aRecord(300)), optRecord()),
			want: 5 * time.Minute,
		},
		{
			name: "exactly_max_size_stored",
			resp: withAnswers(dns.RcodeSuccess, aRecord(300)),
			size: maxEntryBytes,
			want: 5 * time.Minute,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, ttlFor(test.resp, test.size))
		})
	}
}

func TestTTLForNotStored(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		resp *dns.Msg
		size int
	}{
		{
			name: "ttl_zero_not_stored",
			resp: withAnswers(dns.RcodeSuccess, aRecord(300), aRecord(0)),
		},
		{
			name: "truncated_not_stored",
			resp: truncated(withAnswers(dns.RcodeSuccess, aRecord(300))),
		},
		{
			name: "too_big_not_stored",
			resp: withAnswers(dns.RcodeSuccess, aRecord(300)),
			size: maxEntryBytes + 1,
		},
		{
			name: "servfail_not_stored",
			resp: withAnswers(dns.RcodeServerFailure),
		},
		{
			name: "servfail_with_records_not_stored",
			resp: withAnswers(dns.RcodeServerFailure, aRecord(300)),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Zero(t, ttlFor(test.resp, test.size))
		})
	}
}

func TestTTLForNegative(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		resp *dns.Msg
		want time.Duration
	}{
		{
			name: "nxdomain_uses_soa_minimum",
			resp: withNs(withAnswers(dns.RcodeNameError), soaRecord(900, 120)),
			want: 2 * time.Minute,
		},
		{
			name: "nodata_uses_soa_minimum",
			resp: withNs(withAnswers(dns.RcodeSuccess), soaRecord(300, 120)),
			want: 2 * time.Minute,
		},
		{
			name: "capped_at_five_minutes",
			resp: withNs(withAnswers(dns.RcodeNameError), soaRecord(3600, 3600)),
			want: 5 * time.Minute,
		},
		{
			name: "uses_soa_ttl_when_lower",
			resp: withNs(withAnswers(dns.RcodeNameError), soaRecord(30, 120)),
			want: 30 * time.Second,
		},
		{
			name: "without_soa_not_stored",
			resp: withAnswers(dns.RcodeNameError),
		},
		{
			name: "soa_ttl_zero_not_stored",
			resp: withNs(withAnswers(dns.RcodeNameError), soaRecord(0, 120)),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, ttlFor(test.resp, 0))
		})
	}
}

func TestCacheAnswersRepeats(t *testing.T) {
	t.Parallel()

	var count atomic.Int32

	srv := newForwarder(t, counting(&count, answering("1.1.1.1")))
	clock := fakeClock(srv)
	addr := startDNS(t, srv)

	first := query(t, addr, clientQuery())

	clock.advance(10 * time.Second)

	second := query(t, addr, clientQuery())

	assert.Equal(t, int32(1), count.Load(), "the second answer comes from the cache")
	assert.Equal(t, "1.1.1.1", firstAnswer(t, second))
	assert.Equal(t, first.Answer[0].Header().Ttl-10, second.Answer[0].Header().Ttl)
	assert.Equal(t, uint16(clientID), second.Id)

	clock.advance(time.Minute)
	query(t, addr, clientQuery())
	assert.Equal(t, int32(2), count.Load(), "an expired entry is asked again")
}

func TestCacheNeverReuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		upstream dns.HandlerFunc
	}{
		{
			name: "ttl_zero",
			upstream: func(writer dns.ResponseWriter, req *dns.Msg) {
				resp := aReply(req, "1.1.1.1")
				resp.Answer[0].Header().Ttl = 0
				_ = writer.WriteMsg(resp)
			},
		},
		{
			name:     "servfail",
			upstream: failing(dns.RcodeServerFailure),
		},
		{
			name:     "nxdomain_without_soa",
			upstream: failing(dns.RcodeNameError),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var count atomic.Int32

			addr := startForwarder(t, counting(&count, test.upstream))
			query(t, addr, clientQuery())
			query(t, addr, clientQuery())

			assert.Equal(t, int32(2), count.Load())
		})
	}
}

func TestCacheNegativeAAAADoesNotHideA(t *testing.T) {
	t.Parallel()

	addr := startForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		if req.Question[0].Qtype == dns.TypeAAAA {
			resp := new(dns.Msg)
			resp.SetReply(req)
			resp.Ns = append(resp.Ns, soaRecord(300, 300))
			_ = writer.WriteMsg(resp)

			return
		}

		answering("1.1.1.1")(writer, req)
	})

	aaaa := clientQuery()
	aaaa.Question[0].Qtype = dns.TypeAAAA
	query(t, addr, aaaa)

	assert.Equal(t, "1.1.1.1", firstAnswer(t, query(t, addr, clientQuery())))
}

func TestCacheCoalescesIdenticalQueries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		upstream dns.HandlerFunc
		rcode    int
	}{
		{
			name:     "noerror",
			upstream: answering("1.1.1.1"),
			rcode:    dns.RcodeSuccess,
		},
		{
			name:     "nxdomain",
			upstream: failing(dns.RcodeNameError),
			rcode:    dns.RcodeNameError,
		},
		{
			name:     "servfail",
			upstream: failing(dns.RcodeServerFailure),
			rcode:    dns.RcodeServerFailure,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var count atomic.Int32

			release := make(chan struct{})
			addr := startForwarder(t, counting(&count, func(writer dns.ResponseWriter, req *dns.Msg) {
				<-release
				test.upstream(writer, req)
			}))

			time.AfterFunc(300*time.Millisecond, func() { close(release) })

			for _, resp := range concurrentQueries(t, addr, 20) {
				assert.Equal(t, dns.RcodeToString[test.rcode], dns.RcodeToString[resp.Rcode])
			}

			assert.Equal(t, int32(1), count.Load(), "20 identical queries reach the upstream once")
		})
	}
}

func TestCacheFlushedWhenUpstreamsChange(t *testing.T) {
	t.Parallel()

	var count atomic.Int32

	upstream := startDNS(t, counting(&count, answering("1.1.1.1")))
	states := testStore(t, t.TempDir())
	setUpstreams(t, states, upstream)
	addr := startDNS(t, New(states, arp.New(os.DevNull), true))

	query(t, addr, clientQuery())
	setUpstreams(t, states, upstream, startDNS(t, answering("2.2.2.2")))
	query(t, addr, clientQuery())

	assert.Equal(t, int32(2), count.Load())
}

func TestCacheNeverHoldsLocalNames(t *testing.T) {
	t.Parallel()

	states := testStore(t, t.TempDir())
	setDevice := func(ip string) {
		require.NoError(t, states.Update(func(state *store.State) error {
			state.Devices = []store.Device{{Name: "nas", IP: ip}}
			return nil
		}))
	}

	setDevice("192.168.1.10")

	addr := startDNS(t, New(states, arp.New(os.DevNull), true))

	req := clientQuery()
	req.Question[0].Name = "nas.home.arpa."

	query(t, addr, req)
	setDevice("192.168.1.11")

	assert.Equal(t, "192.168.1.11", firstAnswer(t, query(t, addr, req)), "an edit shows on the next query")
}

func TestCacheFullSlotsAnswerServfail(t *testing.T) {
	t.Parallel()

	srv := newForwarder(t, answering("1.1.1.1"))
	addr := startDNS(t, srv)

	query(t, addr, clientQuery()) // now cached

	for range cap(srv.slots) {
		srv.slots <- struct{}{}
	}

	other := clientQuery()
	other.Question[0].Name = "other.com."

	assert.Equal(t, "SERVFAIL", dns.RcodeToString[query(t, addr, other).Rcode], "no slot for a new upstream lookup")
	assert.Equal(t, "1.1.1.1", firstAnswer(t, query(t, addr, clientQuery())), "cache hits still answer")

	for range cap(srv.slots) {
		<-srv.slots
	}

	assert.Equal(t, "1.1.1.1", firstAnswer(t, query(t, addr, other)), "the SERVFAIL was not cached")
}

func TestCacheStaysBounded(t *testing.T) {
	t.Parallel()

	entries := newCache()
	resp := withAnswers(dns.RcodeSuccess, aRecord(300))

	for index := range maxEntries + 100 {
		key := cacheKey{name: fmt.Sprintf("n%d.example.", index)}
		_, flight, leader := entries.begin(key, "upstreams")
		require.True(t, leader)
		entries.finish(key, flight, resp)
		require.LessOrEqual(t, len(entries.entries), maxEntries)
	}

	assert.Len(t, entries.entries, maxEntries)
}

func TestCacheStoresOnlyReusable(t *testing.T) {
	t.Parallel()

	entries := newCache()
	key := cacheKey{name: "example.com."}

	_, flight, _ := entries.begin(key, "upstreams")
	result := entries.finish(key, flight, withAnswers(dns.RcodeServerFailure))

	require.NotNil(t, result, "waiting queries still get the reply")
	assert.Empty(t, entries.entries)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (clk *clock) advance(by time.Duration) {
	clk.mu.Lock()
	defer clk.mu.Unlock()

	clk.now = clk.now.Add(by)
}

// fakeClock makes srv's cache read a clock the test moves. Call it before starting srv.
func fakeClock(srv *Server) *clock {
	clk := &clock{now: time.Now()}
	srv.cache.now = func() time.Time {
		clk.mu.Lock()
		defer clk.mu.Unlock()

		return clk.now
	}

	return clk
}

func counting(count *atomic.Int32, handler dns.HandlerFunc) dns.HandlerFunc {
	return func(writer dns.ResponseWriter, req *dns.Msg) {
		count.Add(1)
		handler(writer, req)
	}
}

// concurrentQueries sends count copies of clientQuery at once, each with its own ID, and
// checks each reply carries that ID.
func concurrentQueries(t *testing.T, addr string, count int) []*dns.Msg {
	t.Helper()

	reqs := make([]*dns.Msg, count)
	resps := make([]*dns.Msg, count)
	errs := make([]error, count)

	var group sync.WaitGroup

	for index := range count {
		reqs[index] = clientQuery()
		reqs[index].Id = dns.Id()

		group.Go(func() {
			client := &dns.Client{}
			resps[index], _, errs[index] = client.ExchangeContext(t.Context(), reqs[index], addr)
		})
	}

	group.Wait()

	for index := range count {
		require.NoError(t, errs[index])
		assert.Equal(t, reqs[index].Id, resps[index].Id)
	}

	return resps
}

func setUpstreams(t *testing.T, states *store.Store, upstreams ...string) {
	t.Helper()

	require.NoError(t, states.Update(func(state *store.State) error {
		state.Upstreams = upstreams
		return nil
	}))
}

func withAnswers(rcode int, records ...dns.RR) *dns.Msg {
	resp := new(dns.Msg)
	resp.SetQuestion("example.com.", dns.TypeA)
	resp.Response = true
	resp.Rcode = rcode
	resp.Answer = records

	return resp
}

func withNs(resp *dns.Msg, record dns.RR) *dns.Msg {
	resp.Ns = append(resp.Ns, record)

	return resp
}

func withExtra(resp *dns.Msg, record dns.RR) *dns.Msg {
	resp.Extra = append(resp.Extra, record)

	return resp
}

func optRecord() *dns.OPT {
	opt := new(dns.OPT)
	opt.Hdr.Name = "."
	opt.Hdr.Rrtype = dns.TypeOPT
	opt.SetDo() // DO lives in the OPT's TTL field: 0x8000, far over 300

	return opt
}

func truncated(resp *dns.Msg) *dns.Msg {
	resp.Truncated = true

	return resp
}

func aRecord(ttl uint32) *dns.A {
	return &dns.A{
		Hdr: dns.RR_Header{Name: "example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl},
		A:   net.ParseIP("1.1.1.1"),
	}
}

func soaRecord(ttl, minimum uint32) *dns.SOA {
	return &dns.SOA{
		Hdr:    dns.RR_Header{Name: "com.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: ttl},
		Ns:     "a.gtld-servers.net.",
		Mbox:   "nstld.verisign-grs.com.",
		Minttl: minimum,
	}
}
