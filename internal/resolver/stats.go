package resolver

import (
	"sync"
	"time"
)

const (
	slowQuery          = time.Second            // an external query a person would notice
	slowUpstream       = 500 * time.Millisecond // typical latency that makes an upstream Slow
	notRespondingAfter = 3                      // failures in a row that make an upstream Not responding
	newestWeight       = 4                      // the newest answer time moves Typical by 1/newestWeight of the gap
)

// Stats is what the resolver has seen since it started. It lives in memory only and holds
// no names or client addresses.
type Stats struct {
	Since     time.Time
	External  uint64 // queries for names that aren't local
	Slow      uint64 // external queries that took over slowQuery
	FromPi    uint64 // external queries answered without their own upstream lookup
	Hedged    uint64 // upstream lookups that also asked a second upstream
	Lookups   uint64 // upstream lookups
	Upstreams []UpstreamStats
}

// UpstreamStats is one upstream's record, in the order of the current upstream list.
type UpstreamStats struct {
	Addr     string
	Answered uint64
	Failed   uint64
	Typical  time.Duration // moving average of its answer times

	FailingInARow int // failures since its last answer
}

func (up UpstreamStats) NotResponding() bool {
	return up.FailingInARow >= notRespondingAfter
}

func (up UpstreamStats) IsSlow() bool {
	return up.Typical > slowUpstream
}

// counters collects Stats. ponytail: one mutex for everything, fine at a home's query rate.
type counters struct {
	mu        sync.Mutex
	totals    Stats
	upstreams map[string]*UpstreamStats
}

func newCounters() *counters {
	return &counters{
		totals:    Stats{Since: time.Now()},
		upstreams: make(map[string]*UpstreamStats),
	}
}

// external records one external query that took took, answered by the Pi or not.
func (cnt *counters) external(took time.Duration, fromPi bool) {
	cnt.mu.Lock()
	defer cnt.mu.Unlock()

	cnt.totals.External++

	if took > slowQuery {
		cnt.totals.Slow++
	}

	if fromPi {
		cnt.totals.FromPi++
	}
}

// lookup records one upstream lookup, and whether it asked more than one upstream.
func (cnt *counters) lookup(hedged bool) {
	cnt.mu.Lock()
	defer cnt.mu.Unlock()

	cnt.totals.Lookups++

	if hedged {
		cnt.totals.Hedged++
	}
}

// answered records a reply from addr that took took.
func (cnt *counters) answered(addr string, took time.Duration) {
	cnt.mu.Lock()
	defer cnt.mu.Unlock()

	rec := cnt.upstream(addr)
	rec.Answered++
	rec.FailingInARow = 0

	if rec.Typical == 0 {
		rec.Typical = took
	} else {
		rec.Typical += (took - rec.Typical) / newestWeight
	}
}

// failed records that addr gave no usable reply.
func (cnt *counters) failed(addr string) {
	cnt.mu.Lock()
	defer cnt.mu.Unlock()

	rec := cnt.upstream(addr)
	rec.Failed++
	rec.FailingInARow++
}

func (cnt *counters) upstream(addr string) *UpstreamStats {
	rec, found := cnt.upstreams[addr]
	if !found {
		rec = &UpstreamStats{Addr: addr}
		cnt.upstreams[addr] = rec
	}

	return rec
}

// snapshot returns a copy, with upstreams in the order of addrs.
func (cnt *counters) snapshot(addrs []string) Stats {
	cnt.mu.Lock()
	defer cnt.mu.Unlock()

	stats := cnt.totals
	stats.Upstreams = make([]UpstreamStats, 0, len(addrs))

	for _, addr := range addrs {
		rec := UpstreamStats{Addr: addr}
		if found, ok := cnt.upstreams[addr]; ok {
			rec = *found
		}

		stats.Upstreams = append(stats.Upstreams, rec)
	}

	return stats
}

// Stats returns what the resolver has seen since it started.
func (srv *Server) Stats() Stats {
	return srv.stats.snapshot(srv.store.Snapshot().Upstreams)
}
