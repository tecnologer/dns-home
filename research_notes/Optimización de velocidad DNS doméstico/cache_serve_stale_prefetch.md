# DNS response caching, serve-stale and prefetch in reference resolvers/forwarders (for a home Go forwarder)

Consulted 2026-12-07. Versions/dates: CoreDNS `plugin/cache` README and `cache.go` on master (Dec 2026); Unbound docs "latest" (unbound.conf(5) and the "Serving Stale Data" topic; the page does not state a version, but it mentions 1.23.0 as the release where the client-timeout default changed); AdGuard dnsproxy `proxy/cache.go` and README on master; AdGuard Home `internal/home/config.go` on master plus the wiki Configuration page (it mentions v0.107.71 and v0.108.0-b.5); Blocky docs "latest" and `resolver/caching_resolver.go` on main; dnsmasq man page (thekelleys.org.uk, current); Knot Resolver 6.5.1 docs; RFC 8767, RFC 9520 (fetched); RFC 2308 and RFC 2181 (cited from the RFC text as I know it, not re-fetched this session; marked "[not re-fetched]").

Legend: **Sourced** = stated by the linked source. **Estimate** = my inference, labelled as such.

## 1. Cache design in the reference implementations (key, TTL, negative/SERVFAIL, eviction, size)

### Takeaway
Every implementation keys on lowercased QNAME, QTYPE and QCLASS. They differ only in how they handle the DNSSEC bits (DO or CD) and ECS. All of them store the minimum TTL of the response, clamp it, and rewrite TTLs on a hit to the time remaining. Negative answers follow RFC 2308 (SOA-derived TTL with a cap of 30–60 min). SERVFAIL is either not cached (Blocky) or cached for a few seconds (CoreDNS 5 s; RFC 9520 requires at least 1 s and at most 5 min). Default sizes are small, about 10k entries or 4 MiB, and are far more than a household needs.

### Cited Findings

**CoreDNS (cache plugin)**
- Key: an FNV-64 hash of the CD bit (one byte), QTYPE, QCLASS and QNAME. The caller lowercases the QNAME first. The DO bit is NOT in the key: it is stored on the item and checked at serve time. "Responses fetched with the DO bit can serve clients without DO, with DNSSEC records omitted", and different CD bits are cached separately. — [cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go), [README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)
- Not cached: truncated responses, empty question, Meta/Update/OtherError, and NXDOMAIN or NODATA without an SOA. — [cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go)
- TTL: the minimal TTL in the message is capped at the max (positive or negative), then clamped as min(max(msgTTL, minTTL), maxTTL). Defaults: max 3600 s for NOERROR, 1800 s for denial, min 5 s. The cap never extends a TTL ("a record with a 30s TTL stays cached for 30s even with cache 600"). — [README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)
- On a hit, the remaining TTL is returned unless `keepttl` is set, which returns the original TTL. `keepttl` is "not recommended for records CoreDNS does not own". — [README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)
- SERVFAIL is cached for 5 s by default, configurable up to 5 min, and 0 disables it. It goes into the denial cache. — [README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md), [cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go)
- Size and eviction: there are two caches (success and denial). Each has a default capacity of 9984 entries in 256 shards of 39, with a minimum of 1024. Eviction is random and per shard when that shard is full, so it can start before the whole cache is full. The docs are inconsistent: the `denial` text says LRU while the Capacity section says random. — [README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)

**AdGuard dnsproxy / AdGuard Home**
- Key: one byte for the DO flag, then QTYPE, QCLASS and the lowercased QNAME. CD is NOT in the key. When ECS is enabled, a separate cache adds the prefix length and the masked client IP. — [dnsproxy cache.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/cache.go)
- Storage is a byte-bounded cache (golibs `bytecache`). The size is in bytes: dnsproxy defaults to 64 KiB ([README](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/README.md)) and AdGuard Home to 4 MiB ([config.go](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go)). The eviction policy is not visible in cache.go.
- On a hit, the TTL is rewritten to the remaining lifetime for every RR. A TTL of 0 means the response is not cached. dnsproxy's `--cache-min-ttl` is "capped at 3600". — [cache.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/cache.go), [README](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/README.md)
- A `ServFailMaxCacheTTL` constant exists but is marked deprecated and "apparently unused". Whether negative answers and SERVFAIL are cached depends on `dnsmsg.CacheTTL`, which I did not inspect. — [cache.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/cache.go)

**Blocky**
- Key: QTYPE plus domain. Only single-question, recursive, IN-class, standard-opcode queries are cached. Truncated responses and those with CD set are not stored. ECS with a mask wider than one client bypasses the cache. — [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)
- TTL: the lifetime is the smallest answer TTL, clamped by `minTime` and `maxTime` (both default 0, meaning the upstream TTL is used). On a hit, every RR's TTL is decreased by the elapsed time, floored at 0. — [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go), [docs](https://0xerr0r.github.io/blocky/latest/configuration/)
- Negative: NXDOMAIN is cached for `cacheTimeNegative`, default 30m (a fixed value, not taken from the SOA). NODATA takes the negative-lifetime path. **SERVFAIL and other rcodes are not cached.** — [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go), [docs](https://0xerr0r.github.io/blocky/latest/configuration/)
- Store: `0xERR0R/expiration-cache` with a 5 s cleanup interval and sharding. `maxItemsCount` defaults to 0 (unlimited). The upstream timeout defaults to 2s. — [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go), [docs](https://0xerr0r.github.io/blocky/latest/configuration/)

**Unbound**
- There are separate message and RRset caches, both 4m (4 MB) by default. Slabs (a power of 2) reduce lock contention. — [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html)
- `cache-min-ttl` defaults to 0, with a warning that raising it makes cached data diverge from what the owner intended. `cache-max-ttl` defaults to 86400. `cache-max-negative-ttl` defaults to 3600 (taken from the SOA in the authority section). `cache-min-negative-ttl` defaults to 0. `neg-cache-size` (the aggressive NSEC cache) defaults to 1m. — [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html)
- `serve-original-ttl: no` by default. When set, it returns the original TTL instead of the decrementing one and disables min/max TTL enforcement. — [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html)
- Sizing guidance from the maintainers: give the rrset cache about twice the msg cache for "typical internet". — [unbound-users 2010](https://lists.nlnetlabs.nl/pipermail/unbound-users/2010-June/001212.html). I found no published bytes-per-entry figure.

**dnsmasq**
- `--cache-size` defaults to **150 names**, and 0 disables the cache. "Huge cache size impacts performance". `--min-cache-ttl` is limited to 3600 s unless dnsmasq is recompiled. `--max-cache-ttl` caps cache entries, while `--max-ttl` caps only the TTL sent to clients and keeps the true TTL in the cache. `--no-negcache` disables negative caching. `--neg-ttl` supplies a TTL for negative replies that lack an SOA. Local and hosts answers get TTL 0 by default (`--local-ttl`). — [dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)

**Knot Resolver 6.5.1**
- One file-backed (mmap) cache shared across workers. `size-max` defaults to 100M, "more than enough" for personal or small-office use. `ttl-min` defaults to 5s and `ttl-max` to 1d. By default the cache persists across restarts. The docs suggest tmpfs for a non-persistent cache, which matters for an SD card. — [Knot cache docs](https://www.knot-resolver.cz/documentation/latest/config-cache.html)

**RFCs**
- RFC 2308 [not re-fetched]: the negative TTL is the minimum of the SOA MINIMUM field and the SOA RR's TTL. It suggests a 1–3 h cap on negative TTLs and says server failures, if cached, must not be cached for more than 5 minutes (§7.1). — [RFC 2308](https://www.rfc-editor.org/rfc/rfc2308)
- RFC 2181 [not re-fetched]: all RRs in an RRset should have the same TTL, and if they differ the lowest should be used (§5.2). A TTL with the most significant bit set is treated as 0 (§8). — [RFC 2181](https://www.rfc-editor.org/rfc/rfc2181)
- RFC 9520 §3.2: resolvers MUST cache resolution failures, for at least 1 s and at most 5 min. They SHOULD back off for persistent failures (the example starts at 5 s with a 5-min cap) and SHOULD make the minimum configurable. Failures include SERVFAIL, REFUSED, timeouts, FORMERR and DNSSEC failures. NXDOMAIN and NODATA are not failures; they fall under RFC 2308. §3.1: do not retry the same server over the same transport more than twice. Typical timeouts are 3–30 s (non-normative). — [RFC 9520](https://www.rfc-editor.org/rfc/rfc9520.html)
- RFC 8767 §4: the recommended cap on TTLs from authorities is 604800 s (7 days). — [RFC 8767](https://www.rfc-editor.org/rfc/rfc8767.html)

### Inferences
- **Key for dns-home (Estimate/recommendation):** lowercased QNAME, QTYPE, QCLASS, plus the DO bit and the CD bit. dns-home forwards to validating public resolvers and does no validation itself. Keeping DO and CD in the key avoids serving a DNSSEC-stripped answer to a DO client, or a CD=1 answer (unvalidated, possibly bogus) to a CD=0 client. With 10–40 devices the doubling in entries is irrelevant. Skip ECS entirely: the public upstreams see the Pi's IP anyway.
- **What not to cache (following CoreDNS and Blocky):** truncated UDP responses (cache only the TCP retry result), messages with more than one question, non-QUERY opcodes, and negative responses without an SOA (or cache those briefly at a fixed TTL, as dnsmasq `--neg-ttl` does).
- **TTL (sourced pattern, recommended values are estimates):** store min(TTL across answer and authority RRs, excluding OPT). Clamp it to a minimum of 0–5 s (CoreDNS and Knot use 5 s; Unbound and Blocky use 0) and a maximum of 1 h (CoreDNS) to 1 d (Unbound, Knot). On a hit, subtract the elapsed seconds from every RR, keep TTLs of at least 1, and do not touch the OPT pseudo-RR. Rewrite the message ID to match the query, and restore the question's original case (0x20).
- **Negative caching:** use min(SOA TTL, SOA MINIMUM) capped at 30 min (CoreDNS 1800 s) to 1 h (Unbound 3600 s). A home LAN with many typos or ad-tracker NXDOMAINs benefits from this.
- **SERVFAIL, REFUSED and timeouts:** cache for 5 s by default (the CoreDNS default, within RFC 9520's 1 s–5 min range). Optionally back off up to 5 min. Don't overwrite a valid positive entry with a failure (CoreDNS `serve_stale_policy prefer_positive`).
- **Eviction:** random or sharded eviction (CoreDNS) is acceptable and simpler than LRU. With 10k entries in a household, eviction will rarely happen at all (see §2). A single map behind a mutex, plus lazy expiry on read and a periodic sweep (Blocky sweeps every 5 s), is enough at home query rates. An LRU adds code without measurable benefit at this scale (Estimate).
- **Memory (Estimate):** a packed DNS response is typically 50–512 bytes. With Go map, struct and key overhead, plan for roughly 0.5–1.5 KB per entry. 10,000 entries would then use about 5–15 MB, which is trivial on a 1–4 GB Pi. AdGuard Home's 4 MiB byte budget and Unbound's 4 MB + 4 MB defaults are in the same order.
- **Persistence:** keep the cache in memory only. Knot persists to disk by default, which conflicts with "no constant SD writes". Losing the cache on restart costs a few seconds of misses.

### Gaps
- I did not read dnsproxy's `dnsmsg.CacheTTL`, so dnsproxy's handling of negative and SERVFAIL caching and its min-TTL selection are unverified.
- I found no authoritative per-entry memory figure for any implementation. The ~1 KB figure is my own estimate.
- CoreDNS's docs contradict themselves on the denial cache's eviction policy (LRU vs random).
- The eviction policies of Blocky's expiration-cache and AdGuard's bytecache were not inspected.

## 2. Cache size and hit rate for a household

### Takeaway
I found no rigorous published dataset on home DNS cache hit rates. The single household data point available is about 7.5k unique names over two weeks. Default cache sizes (CoreDNS 10k entries, AdGuard Home 4 MiB, Knot's 100 MB called "more than enough" for small offices) are all well above a household's working set. Even dnsmasq's 150-name default is widely used on home routers.

### Cited Findings
- A two-week case study of one household (Pi-hole vs AdGuard Home) recorded about 580,000 queries and 7,461 unique domains. It used a single home's own logs and was not a controlled test. — [smarthomeperfected.com](https://www.smarthomeperfected.com/pi-hole-vs-adguard-home/)
- Pi-hole forum users say the hit rate depends heavily on client re-query patterns versus TTL. IoT polling can inflate it, while a client polling every 2 min against a 60 s TTL always misses. — [Pi-hole discourse](https://discourse.pi-hole.net/t/poor-dns-cache-utilisation-after-v5-upgrade/33084)
- There is community demand for prefetching popular domains to raise the cached share on Pi-hole. — [Pi-hole discourse](https://discourse.pi-hole.net/t/prefetch-popular-domains-to-improve-cached-response-frequency/34582?page=2)
- Knot Resolver docs: about 100 MB is "more than enough" for personal or small-office use. — [Knot cache docs](https://www.knot-resolver.cz/documentation/latest/config-cache.html)
- dnsmasq defaults to 150 names. — [dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)

### Inferences
- **Estimate:** 7.5k unique names in 14 days suggests a few hundred to roughly 2k unique names per day for 10–40 devices. Most of them have TTLs of 60–300 s, so the number of live (unexpired) entries at any moment is likely in the hundreds. A **cap of 10,000 entries** (CoreDNS default) or a **4 MiB budget** (AdGuard Home default) leaves at least 5x headroom. Even 2,000–5,000 entries would rarely evict anything.
- **Estimate:** the hit rate is bounded by TTLs, not by cache size. Many CDN and ad names have TTLs of 20–60 s. Serve-stale and prefetch (§3, §4) raise the effective hit rate much more than a bigger cache would.
- dns-home should expose a hit/miss counter (Blocky exports Prometheus hit and miss counters, per [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)) so the owner can measure their own rate instead of guessing.

### Gaps
- I found no peer-reviewed or vendor-published hit-rate figures for home or SOHO forwarders. Pi-hole shows a "cached vs forwarded" ratio per installation but does not publish aggregate numbers.
- I found no published distribution of unique names per day per household beyond the single case study above.

## 3. Serve-stale (RFC 8767) and its implementations

### Takeaway
RFC 8767 recommends a 30 s TTL on stale answers, a 1.8 s client response timer, a maximum stale age of 1–3 days, and a failure-recheck interval of 30 s (at most 5 min). There are two styles. "Immediate" or "optimistic" (dnsproxy, Unbound classic, CoreDNS `immediate`) always serves expired data at once and refreshes in the background. "Fallback" (RFC 8767 mode, Unbound ≥1.11 with client-timeout, CoreDNS `verify`) only serves stale data when upstream is slow or failing. For a forwarder whose upstreams answer in 30–80 ms, fallback mode gives most of the resilience with fewer stale answers.

### Cited Findings
- RFC 8767: stale RRs must have TTL > 0, RECOMMENDED 30 s (§4). The client response timer is 1.8 s, just under the common 2 s client timeout, and should be configurable (§5). The maximum stale timer is "between 1 and 3 days" (§5). The failure recheck runs no more often than every 30 s and should not exceed 5 min (§5, §6). The query resolution timer is around 10–30 s, and resolution continues after a stale answer is sent (§5, §7). — [RFC 8767](https://www.rfc-editor.org/rfc/rfc8767.html)
- RFC 8767 risks (§10, §7): more DNSSEC validation failures from expired signatures; stale negative answers delaying newly published DS and TLSA records; attackers keeping records alive after the authority disappears; fraudulent domain-validated certificates via stale addresses no longer in use; and stale CNAME/DNAME mixed with fresh data. — [RFC 8767](https://www.rfc-editor.org/rfc/rfc8767.html)
- **Unbound:** `serve-expired: no` by default. `serve-expired-ttl` defaults to 86400 (0 means no limit). `serve-expired-reply-ttl` defaults to 30 and is capped by the original TTL. `serve-expired-client-timeout` defaults to 1800 ms (the default since 1.23.0); 0 gives classic immediate mode. `serve-expired-ttl-reset: no`. — [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html), [Unbound serve-stale topic](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html)
- Unbound's guidance: RFC mode (client-timeout > 0) is "the safer default" because expired data is used only as a last resort. Classic mode gives a higher hit ratio and faster responses and works best with prefetch. Prefetch is not recommended with RFC mode. Before RFC 8767, stale replies used TTL 0. — [Unbound serve-stale topic](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html)
- **CoreDNS:** `serve_stale [DURATION] [immediate|verify ...]`. DURATION defaults to 1h and the mode to `immediate`. `verify` checks upstream first, which can add latency. VERIFY_TIMEOUT defaults to 0 (wait for the upstream's own timeout), and a positive value falls back to stale data when it expires. RESPONSE_TTL defaults to 0, while the README notes RFC 8767 recommends 30. FAILURE_RECHECK defaults to 0 (RFC: 30 s). `serve_stale_policy prefer_positive` returns a stale positive answer over a cached NXDOMAIN or SERVFAIL. — [CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)
- **AdGuard dnsproxy / AdGuard Home "optimistic cache":** serves an expired entry immediately with a short TTL and marks it for re-resolution. Entries are dropped after the max age. dnsproxy's README gives an answer TTL of 30s and a max age of 12h ([README](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/README.md)). AdGuard Home's config.go defaults are also 30 s and 12 h ([config.go](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go)). **Conflict:** the AdGuard Home wiki says the optimistic TTL is 10 s since v0.108.0-b.5, and 60 s before that ([wiki](https://github.com/AdguardTeam/AdGuardHome/wiki/Configuration)).
- **Blocky:** caching_resolver.go has no serve-stale. Expired entries are not returned. — [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)
- **dnsmasq:** `--use-stale-cache[=<max-expired>]` is off by default. The default limit is one day past expiry, and 0 means no limit. With it enabled the cache "becomes mostly least-recently-used" because expired data is no longer flushed. — [dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)
- **Knot Resolver:** `options/serve-stale: true` allows staleness up to one day, used after "roughly four seconds" of failing to reach servers. — [Knot serve-stale docs](https://www.knot-resolver.cz/documentation/latest/config-serve-stale.html)

### Inferences
- **Recommended values for dns-home (estimates based on the sources above):** use RFC fallback mode with a **client timer of about 1.8 s** (RFC 8767 and the Unbound default). The measured upstream maximum is about 83 ms, so in practice stale data is served only when upstreams are failing or unreachable (WAN down). Return stale answers with **TTL 30 s**, and never above the record's original TTL (Unbound behavior). Set the **max stale age to 1 day** (Unbound, Knot and dnsmasq defaults, and the low end of RFC 8767). Use a **failure recheck of 30 s**, which pairs naturally with the 5 s SERVFAIL cache.
- **Optional "immediate" mode (Estimate):** serving stale data immediately and refreshing in the background (dnsproxy optimistic, CoreDNS `immediate`) removes the 30–60 ms miss latency for every expired name. The cost is that the first client after expiry can receive outdated data, which matters for CDNs with low TTLs and for failover records. For a home LAN, a reasonable compromise is fallback mode by default with an opt-in flag for immediate mode. A narrow-window variant (serve stale immediately only if it expired less than about 1–5 min ago) is not in any of the sources reviewed; it would be a design choice.
- Stale data only exists if expired entries are kept. The eviction sweep must therefore keep entries until expiry + max-stale, which raises the live entry count. At about 2k unique names per day and a 1-day max-stale, that is still only a few thousand entries (Estimate).
- dns-home has no DNSSEC validation of its own, so the RFC 8767 DNSSEC risk applies to downstream validators only. That is low relevance at home (Estimate).

### Gaps
- The AdGuard default optimistic TTL is in conflict (10 s on the wiki vs 30 s in code and the dnsproxy README). The code and README are more likely current, but this is unverified.
- I did not read Knot's stale-answer TTL (the module source is linked but not fetched).

## 4. Prefetch

### Takeaway
Prefetch re-resolves popular entries shortly before they expire. Unbound refreshes on a hit within the last 10% of the TTL, at a cost of about 10% more upstream traffic. CoreDNS lets you set the popularity threshold, the window (1m) and the percentage (10% by default, range 10–90%). Blocky prefetches names queried at least 5 times within a 2h window. In a home setting the benefit is modest: it removes the occasional 30–80 ms miss on frequently used names.

### Cited Findings
- **Unbound:** `prefetch: no` by default. When enabled, cache hits in the last 10% of the TTL trigger a refresh, giving "about 10 percent more traffic". — [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html). It is recommended with classic serve-expired and not with RFC mode. — [Unbound serve-stale topic](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html)
- **CoreDNS:** `prefetch AMOUNT [[DURATION] [PERCENTAGE%]]`. An item is popular after AMOUNT queries with no gap of DURATION or more between them (DURATION defaults to 1m). The prefetch fires when the remaining TTL drops below PERCENTAGE (default 10%, range 10–90%) or 1 s before expiry. Concurrent requests trigger at most one background fetch. — [CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)
- **Blocky:** `prefetching: false` by default. `prefetchThreshold` defaults to 5 queries within `prefetchExpires` (2h). The docs table says 2h while the YAML reference comment says "default: 120", which conflicts. `prefetchMaxItemsCount` defaults to 0 (unlimited). The reload goes through the next resolver with the same cacheability checks. — [Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/), [caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)
- **dnsproxy and AdGuard Home** have no separate prefetch. The optimistic cache fills that role by refreshing after serving an expired entry. — [dnsproxy cache.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/cache.go)
- **dnsmasq:** no prefetch option appears in the man page sections reviewed. — [dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)

### Inferences
- **Recommendation (Estimate):** if dns-home implements prefetch, copy the Unbound and CoreDNS model. A hit that arrives when less than 10% of the original TTL remains (or less than 1 s, whichever is larger) triggers one background refresh, deduplicated per key. Only do this for entries with an original TTL of at least about 10 s, so very short-TTL names don't generate a stream of refreshes. Expect about 10% extra upstream queries (the Unbound figure). For a household of about 10–20k queries per day this is negligible.
- Prefetch on hit needs no popularity tracking: a name hit in its last 10% is popular by definition. That is simpler than Blocky's counter window and probably sufficient (Estimate).
- Prefetch and immediate serve-stale overlap. If immediate mode is implemented, prefetch adds little; if RFC fallback mode is used, prefetch is what keeps popular names warm. Pick one primary mechanism (Estimate, consistent with Unbound's guidance).
- Request coalescing (one in-flight upstream query per key, as CoreDNS does for prefetch) also helps on plain misses when several devices ask the same name at once.

### Gaps
- I found no published measurement of prefetch's hit-rate gain on small networks. The only quantified figure is the upstream-traffic overhead of about 10% (Unbound).

## 5. Published benchmarks of latency gains

### Takeaway
I found no rigorous, citable benchmark that isolates the latency gain from caching, prefetch or serve-stale for a home forwarder. The gain follows from first principles: a cache hit costs microseconds to under 1 ms of local work instead of the upstream RTT, which for dns-home is 31 ms median and 83 ms maximum to 8.8.8.8.

### Cited Findings
- Unbound states that classic serve-expired plus prefetch gives "a higher cache-hit ratio and faster client responses", but gives no numbers. — [Unbound serve-stale topic](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html)
- Pi-hole has a benchmark guide (methodology only, no published comparative numbers). — [Pi-hole benchmark docs](https://docs.pi-hole.net/guides/misc/benchmark/)
- A Pi-hole latency-stats tool exists for measuring per-installation upstream and cache latency, but no aggregate data is published. — [pihole-latency-stats](https://panoc.github.io/pihole-latency-stats)

### Inferences
- **Estimate:** on a Pi, a Go map lookup plus a message copy and TTL rewrite takes on the order of tens of microseconds. End-to-end LAN latency for a hit is therefore dominated by the network (about 1 ms on Wi-Fi). Each hit saves about 30–60 ms against the measured upstreams. Even a 50% hit rate halves the average forwarded latency.
- dns-home should measure this itself with `dig` timings before and after, and with hit and miss counters.

### Gaps
- There are no published before/after latency benchmarks for caching, prefetch or serve-stale on small or home resolvers in the sources found. Any numbers in a final report must be labelled as estimates or come from dns-home's own measurements.

## Summary of recommended starting parameters for dns-home (all estimates derived from the cited defaults)
- Key: lowercased QNAME, QTYPE, QCLASS, DO, CD. No ECS.
- Capacity: 10,000 entries (CoreDNS default), in memory only, with random or sharded eviction plus an expiry sweep.
- Positive TTL: min over RRs, clamped to [0–5 s, 3600 s] (CoreDNS). Decrement on hit, minimum 1.
- Negative TTL: min(SOA TTL, SOA MINIMUM), capped at 1800 s (CoreDNS) or 3600 s (Unbound). If there is no SOA, don't cache.
- SERVFAIL, REFUSED and timeouts: 5 s (CoreDNS default; RFC 9520 allows 1 s to 5 min). Never replace a positive entry.
- Serve-stale: RFC fallback mode. Client timer 1.8 s, stale reply TTL 30 s, max stale 1 day, failure recheck 30 s.
- Prefetch: optional. Trigger on a hit in the last 10% of the TTL (TTL ≥ 10 s), one in-flight refresh per key. About 10% extra upstream load.
- Local names (dns-home's own 60 s answers) bypass the cache entirely.
