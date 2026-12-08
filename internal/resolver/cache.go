package resolver

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

const (
	maxEntries     = 4096
	maxEntryBytes  = 4096 // with maxEntries, bounds the cache to 16 MiB
	maxTTL         = time.Hour
	maxNegativeTTL = 5 * time.Minute
)

// cacheKey is what makes two queries the same question to an upstream.
type cacheKey struct {
	name   string // lowercase
	qtype  uint16
	qclass uint16
	do     bool
	cd     bool
}

// entry is an upstream reply, packed so nobody can change it, and when it arrived.
type entry struct {
	packed []byte
	stored time.Time
	ttl    time.Duration
}

// flight is one upstream lookup that identical queries wait for. A nil result means it
// failed.
type flight struct {
	done   chan struct{}
	result *entry
}

// cache holds upstream replies and the lookups in progress. Local names never enter it.
type cache struct {
	mu        sync.Mutex
	entries   map[cacheKey]*entry
	inflight  map[cacheKey]*flight
	upstreams string // the list the entries came from
	now       func() time.Time
}

func newCache() *cache {
	return &cache{
		entries:  make(map[cacheKey]*entry),
		inflight: make(map[cacheKey]*flight),
		now:      time.Now,
	}
}

func keyOf(req *dns.Msg) cacheKey {
	question := req.Question[0]

	return cacheKey{
		name:   strings.ToLower(question.Name),
		qtype:  question.Qtype,
		qclass: question.Qclass,
		do:     clientDO(req),
		cd:     req.CheckingDisabled,
	}
}

// begin returns, in one critical section, a fresh entry for key; or a lookup already in
// progress to wait for; or a new one the caller leads and must finish. A changed
// upstream list empties the cache first.
func (cch *cache) begin(key cacheKey, upstreams string) (*entry, *flight, bool) {
	cch.mu.Lock()
	defer cch.mu.Unlock()

	if upstreams != cch.upstreams {
		clear(cch.entries)
		cch.upstreams = upstreams
	}

	if found, ok := cch.entries[key]; ok && cch.now().Before(found.stored.Add(found.ttl)) {
		return found, nil, false
	}

	if waiting, ok := cch.inflight[key]; ok {
		return nil, waiting, false
	}

	lead := &flight{done: make(chan struct{})}
	cch.inflight[key] = lead

	return nil, lead, true
}

// finish ends the lookup for key with resp (nil when it failed), stores it if it may be
// reused, and wakes everyone waiting for it.
func (cch *cache) finish(key cacheKey, lookup *flight, resp *dns.Msg) *entry {
	result := cch.entryFor(resp)

	cch.mu.Lock()
	defer cch.mu.Unlock()

	delete(cch.inflight, key)

	if result != nil && result.ttl > 0 {
		if len(cch.entries) >= maxEntries {
			cch.evict()
		}

		cch.entries[key] = result
	}

	lookup.result = result
	close(lookup.done)

	return result
}

// entryFor packs resp. Its ttl is 0 when it must not be reused.
func (cch *cache) entryFor(resp *dns.Msg) *entry {
	if resp == nil {
		return nil
	}

	packed, err := resp.Pack()
	if err != nil {
		return nil
	}

	return &entry{packed: packed, stored: cch.now(), ttl: ttlFor(resp, len(packed))}
}

// evict makes room: expired entries first, then any one.
// ponytail: scans every entry on each insert while the cache is full of fresh entries;
// use an LRU list if a Pi ever shows it in a CPU profile.
func (cch *cache) evict() {
	now := cch.now()

	for key, old := range cch.entries {
		if !now.Before(old.stored.Add(old.ttl)) {
			delete(cch.entries, key)
		}
	}

	for key := range cch.entries {
		if len(cch.entries) < maxEntries {
			return
		}

		delete(cch.entries, key)
	}
}

// reply rebuilds the stored message, with each TTL lowered by its age in the cache.
func (cch *cache) reply(stored *entry) *dns.Msg {
	resp := new(dns.Msg)

	err := resp.Unpack(stored.packed)
	if err != nil {
		return nil
	}

	age := uint32(cch.now().Sub(stored.stored).Seconds())

	for _, record := range records(resp) {
		header := record.Header()
		header.Ttl -= min(age, header.Ttl)
	}

	return resp
}

// ttlFor returns how long resp, packed into size bytes, may be reused; 0 means never.
// Positive answers keep their lowest TTL, negative ones with an SOA the lower of its TTL
// and MINIMUM (RFC 2308), each capped.
func ttlFor(resp *dns.Msg, size int) time.Duration {
	switch {
	case resp.Truncated || size > maxEntryBytes:
	case resp.Rcode == dns.RcodeSuccess && len(resp.Answer) > 0:
		return min(seconds(lowestTTL(records(resp))), maxTTL)
	case resp.Rcode == dns.RcodeSuccess || resp.Rcode == dns.RcodeNameError:
		return min(soaTTL(resp), maxNegativeTTL)
	}

	return 0
}

func soaTTL(resp *dns.Msg) time.Duration {
	for _, record := range resp.Ns {
		if soa, isSOA := record.(*dns.SOA); isSOA {
			return seconds(min(soa.Hdr.Ttl, soa.Minttl))
		}
	}

	return 0 // no SOA: RFC 2308 says don't cache it
}

func seconds(ttl uint32) time.Duration {
	return time.Duration(ttl) * time.Second
}

func lowestTTL(rrs []dns.RR) uint32 {
	return slices.MinFunc(rrs, func(one, other dns.RR) int {
		return cmp.Compare(one.Header().Ttl, other.Header().Ttl)
	}).Header().Ttl
}

// records returns every record of resp that has a real TTL: all but the OPT.
func records(resp *dns.Msg) []dns.RR {
	return slices.Concat(resp.Answer, resp.Ns, slices.DeleteFunc(slices.Clone(resp.Extra), isOPT))
}
