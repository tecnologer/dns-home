package resolver

import (
	"fmt"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatsCountsExternalQueries(t *testing.T) {
	t.Parallel()

	srv := newForwarder(t, answering("1.1.1.1"))
	addr := startDNS(t, srv)

	for _, name := range []string{"one.com.", "two.com.", "three.com.", "one.com."} {
		query(t, addr, named(name))
	}

	query(t, addr, named("nope.home.arpa.")) // local: not an external query

	stats := srv.Stats()
	assert.Equal(t, uint64(4), stats.External)
	assert.Equal(t, uint64(1), stats.FromPi, "the repeat came from the cache")
	assert.Zero(t, stats.Hedged)
	assert.Zero(t, stats.Slow)
	assert.WithinDuration(t, time.Now(), stats.Since, time.Minute)

	require.Len(t, stats.Upstreams, 1)
	upstream := stats.Upstreams[0]
	assert.Equal(t, srv.store.Snapshot().Upstreams[0], upstream.Addr)
	assert.Equal(t, uint64(3), upstream.Answered)
	assert.Zero(t, upstream.Failed)
	assert.Positive(t, upstream.Typical)
	assert.False(t, upstream.NotResponding())
	assert.False(t, upstream.IsSlow())
}

func TestStatsDeadPrimary(t *testing.T) {
	t.Parallel()

	srv := newForwarder(t, silent, answering("2.2.2.2"))
	addr := startDNS(t, srv)

	for index := range 5 {
		query(t, addr, named(fmt.Sprintf("n%d.com.", index)))
	}

	stats := srv.Stats()
	assert.Equal(t, uint64(5), stats.Hedged, "every lookup had to ask the second upstream")

	require.Len(t, stats.Upstreams, 2)
	assert.Equal(t, uint64(5), stats.Upstreams[0].Failed, "outrun by a later upstream counts as a failure")
	assert.True(t, stats.Upstreams[0].NotResponding())
	assert.Equal(t, uint64(5), stats.Upstreams[1].Answered)
	assert.Zero(t, stats.Upstreams[1].Failed)
	assert.False(t, stats.Upstreams[1].NotResponding())
}

func TestStatsSlowUpstream(t *testing.T) {
	t.Parallel()

	srv := newForwarder(t, func(writer dns.ResponseWriter, req *dns.Msg) {
		time.Sleep(1100 * time.Millisecond)
		answering("1.1.1.1")(writer, req)
	})
	addr := startDNS(t, srv)

	query(t, addr, clientQuery())

	stats := srv.Stats()
	assert.Equal(t, uint64(1), stats.Slow, "over a second")
	assert.True(t, stats.Upstreams[0].IsSlow())
}

func TestUpstreamStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		upstream          UpstreamStats
		wantNotResponding bool
		wantSlow          bool
	}{
		{
			name:     "healthy",
			upstream: UpstreamStats{Answered: 10, Typical: 40 * time.Millisecond},
		},
		{
			name:     "no_attempts_yet",
			upstream: UpstreamStats{},
		},
		{
			name:     "just_over_half_a_second",
			upstream: UpstreamStats{Answered: 1, Typical: 501 * time.Millisecond},
			wantSlow: true,
		},
		{
			name:     "exactly_half_a_second",
			upstream: UpstreamStats{Answered: 1, Typical: 500 * time.Millisecond},
		},
		{
			name:              "recent_failures",
			upstream:          UpstreamStats{Answered: 10, Failed: 3, FailingInARow: 3},
			wantNotResponding: true,
		},
		{
			name:     "a_few_failures_then_answers",
			upstream: UpstreamStats{Answered: 10, Failed: 2, FailingInARow: 2},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.wantNotResponding, test.upstream.NotResponding())
			assert.Equal(t, test.wantSlow, test.upstream.IsSlow())
		})
	}
}

func named(name string) *dns.Msg {
	req := clientQuery()
	req.Question[0].Name = name

	return req
}
