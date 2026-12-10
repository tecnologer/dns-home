# Go libraries and safety protections for a caching DNS forwarder (dns-home)

Consulted 2026-12-07. GitHub figures come from the public GitHub REST API (`api.github.com/repos/<repo>` and `/releases/latest`) queried that day. go.mod files were read from each repo's default branch the same day. Reference sources (CoreDNS master, AdguardTeam/dnsproxy master, 0xERR0R/blocky main, miekg/dns master) were downloaded and grepped the same day. "Estimate" or "inference" marks anything not directly sourced.

## 1. Go cache libraries vs a mutex-protected map (~10k entries)

### Takeaway
Every candidate is mature, CGO-free and permissively licensed. None is needed at this scale. Ten thousand DNS answers with a mutex-protected map plus per-entry expiry and a size cap is trivial work for a Pi. If a library is wanted anyway, maypok86/otter v2 is the cleanest choice: per-entry expiry, no runtime dependencies, active development. hashicorp/golang-lru/v2 `expirable` has only one TTL for the whole cache, which doesn't fit DNS, where every answer has its own TTL.

### Cited Findings
Comparison table (stars, license, last activity and latest release from the GitHub API on 2026-12-07; dependencies from go.mod):

| Library | Stars | License | Latest release | Non-test deps in go.mod | Per-entry TTL |
|---|---|---|---|---|---|
| hashicorp/golang-lru/v2 | 5,147 | MPL-2.0 | v2.0.7 (2023-09-29); repo still pushed 2026-11-22 | none (go 1.19) | No: `expirable.NewLRU(size, onEvict, ttl)` takes one TTL for the whole cache; a cleanup goroutine "runs indefinitely" |
| dgraph-io/ristretto/v2 | 7,017 | Apache-2.0 | v2.4.2 (2026-07-07) | cespare/xxhash, dgryski/go-farm, dustin/go-humanize, golang.org/x/sys | Yes (`SetWithTTL`), but Sets are asynchronous and may be dropped |
| maypok86/otter/v2 | 2,722 | Apache-2.0 | v2.4.0 (2026-10-19); pushed 2026-12-02 | none (testify only, for tests) | Yes, via `ExpiryCalculator` (expire after write or after access) |
| Yiling-J/theine-go | 381 | MIT | v0.6.3 (2026-11-04) | zeebo/xxh3 (with klauspost/cpuid), golang.org/x/sync, golang.org/x/sys | Yes (hierarchical timer wheel) |
| jellydator/ttlcache/v3 | 1,320 | MIT | v3.4.1 (2026-06-22) | golang.org/x/sync (goleak/testify are for tests); requires go 1.26 | Yes, per item or cache-wide; by default `Get` extends expiry, which can be disabled |

Sources: [golang-lru expirable source](https://github.com/hashicorp/golang-lru/blob/main/expirable/expirable_lru.go), [golang-lru go.mod](https://github.com/hashicorp/golang-lru/blob/main/go.mod), [ristretto](https://github.com/dgraph-io/ristretto), [otter](https://github.com/maypok86/otter), [theine-go](https://github.com/Yiling-J/theine-go), [ttlcache](https://github.com/jellydator/ttlcache).

- Ristretto's `Set` doc: "If it returns false, then the Set was dropped... If it returns true, there's still a chance it could be dropped by the policy". The README example calls `cache.Wait()` "to wait for value to pass through buffers". The defaults are tuned for large caches (the example uses `MaxCost: 1<<30`, 1 GB). — [ristretto cache.go](https://github.com/dgraph-io/ristretto/blob/main/cache.go), [README](https://github.com/dgraph-io/ristretto/blob/main/README.md)
- Otter's README advertises adaptive W-TinyLFU, "Among the lowest memory overheads", and an optional "Asynchronously refresh when the first stale request for an entry occurs". It says unused features cost "near-zero memory overhead" thanks to node code generation. — [otter README](https://github.com/maypok86/otter)
- Theine is "inspired by Caffeine". Its README says policy events are sent "asynchronously via channels/buffers", and that an older sync.Pool design had a race "within the policy", removed in v0.6.0. — [theine README](https://github.com/Yiling-J/theine-go)
- Reference forwarders don't use any of the above for their response cache. CoreDNS uses its own sharded cache: default 9,984 entries per cache, 256 shards, minimum 1,024. — [CoreDNS cache README](https://github.com/coredns/coredns/blob/master/plugin/cache/README.md). dnsproxy depends on bluele/gcache and patrickmn/go-cache and keeps packed message bytes in a byte cache. — [dnsproxy go.mod](https://github.com/AdguardTeam/dnsproxy/blob/master/go.mod), [proxy/cache.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/cache.go). Blocky uses its own `0xERR0R/expiration-cache`. — [blocky go.mod](https://github.com/0xERR0R/blocky/blob/main/go.mod)
- Blocky's `caching.maxItemsCount` defaults to 0 (unlimited) and is a "soft limit... Useful on systems with limited amount of RAM". — [blocky configuration.md](https://github.com/0xERR0R/blocky/blob/main/docs/configuration.md)

### Inferences
- (Estimate) A cached DNS answer is a few hundred bytes to about 1.5 KB, whether packed (wire format) or as a parsed `dns.Msg`. Ten thousand entries are therefore about 5–20 MB, comfortable even on a 1 GB Pi. W-TinyLFU's hit-ratio gains matter when the cache is much smaller than the working set. A home LAN of 10–40 devices probably touches a few thousand names a day, which fits entirely.
- (Inference) Contention isn't a concern: a home LAN produces tens of queries per second at peak, and a single `sync.Mutex` handles millions of operations per second. A plain map with an expiry timestamp per entry, plus a cap that evicts expired entries (or any entry) once it is full, covers the need with no dependency. That matches the team's stdlib preference.
- (Inference) If a dependency is chosen anyway, otter v2 is the best fit: zero runtime dependencies, per-entry expiry, maintained. Ristretto's dropped Sets would surprise a test suite ("I just set it, why is it missing?"). golang-lru expirable's single TTL is a mismatch. ttlcache's default of extending expiry on Get is wrong for DNS and has to be disabled. ttlcache v3.4.1 also requires go 1.26.
- (Inference) Store the packed wire bytes plus the insertion time, and rewrite TTLs on the way out. That avoids sharing mutable `*dns.Msg` objects across goroutines, the same approach dnsproxy uses.

### Gaps
- No independent memory-per-entry benchmarks on ARM for these libraries; the figures above are estimates.
- Didn't verify otter's minimum Go version beyond its go.mod (`go 1.24.0`).

## 2. Ready-made DNS caches on miekg/dns that can be imported

### Takeaway
There's no small, standalone importable DNS-cache package. The CoreDNS cache is a plugin wired to the CoreDNS plugin chain and `request` packages. dnsproxy's cache is unexported inside the `proxy` package, and importing dnsproxy pulls in quic-go, dnscrypt, gonum and others. Blocky is an application, not a library. Importing any of them is far heavier than writing a few hundred lines. Read them as references instead; all three are Apache-2.0.

### Cited Findings
- CoreDNS: Apache-2.0, 14,491 stars, latest release v1.15.0 (2026-10-21). The cache plugin (`plugin/cache`) is built as a CoreDNS plugin: it caches by keying on qname and type and the DO and CD bits, and it skips truncated messages, errors, zone transfers and dynamic updates ("We don't store truncated responses."). — [GitHub API](https://api.github.com/repos/coredns/coredns), [plugin/cache/cache.go](https://github.com/coredns/coredns/blob/master/plugin/cache/cache.go)
- CoreDNS cache defaults: max TTL 3600s for success and 1800s for denial, min TTL 5s, prefetch off, serve_stale off. Queries with different CD bits are cached separately, and a DO response can serve non-DO clients with the DNSSEC records stripped. — [CoreDNS cache README](https://github.com/coredns/coredns/blob/master/plugin/cache/README.md)
- AdguardTeam/dnsproxy: Apache-2.0, 3,427 stars, v0.87.1 released 2026-12-07. Its go.mod requires miekg/dns v1.1.73, quic-go, AdguardTeam/dnscrypt, golibs, gonum, golang.org/x/net and more, with a long indirect list. The cache type (`cache`, `msgToKey`, `respToItem`) is unexported in package `proxy`. — [go.mod](https://github.com/AdguardTeam/dnsproxy/blob/master/go.mod), [proxy/cache.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/cache.go)
- dnsproxy's cache key is the DO flag, QTYPE, QCLASS and the lowercased QNAME, with an ECS-subnet variant. TTLs are clamped between configured min and max values, and an answer whose computed TTL is 0 isn't cached. — [proxy/cache.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/cache.go)
- 0xERR0R/blocky: Apache-2.0, 7,301 stars, v0.38.0 released 2026-12-04, requires miekg/dns v1.1.74. Its go.mod pulls in gorm, pgx, MySQL, redis, prometheus, testcontainers and more. Its cache only stores a response when it isn't truncated, isn't CD, and its question matches the request. — [go.mod](https://github.com/0xERR0R/blocky/blob/main/go.mod), [resolver/caching_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/caching_resolver.go)

### Inferences
- (Inference) Importing CoreDNS or dnsproxy for one cache would multiply dns-home's dependency graph and binary size. Blocky isn't meant as a library. Writing the cache in-house is the right call, copying their rules: don't cache TC, don't cache SERVFAIL/REFUSED/FORMERR, key on lowercased name plus type, class and DO (and CD if passed through), clamp TTLs, and decrement TTLs on read.
- (Inference) Apache-2.0 allows copying small functions with attribution, but the ideas are simple enough to reimplement without copying.

### Gaps
- Didn't survey smaller GitHub projects that might offer a reusable "miekg/dns cache" package. Nothing well known turned up in the sources consulted.

## 3. Status of miekg/dns (v1) and its successor codeberg.org/miekg/dns (v2)

### Takeaway
github.com/miekg/dns v1 is in maintenance mode and will eventually be archived, though it still gets fix releases (v1.1.74 on 2026-12-02). v2 lives at codeberg.org/miekg/dns. It is pre-1.0 (v0.6.x), BSD-3-Clause, context-based, and plans no stable v1.0 before about 2028. Staying on v1 for this change is fine; migrating to v2 is a separate decision.

### Cited Findings
- v1 README: "The version here will only see specific fixes and nothing else" and "At some point this repo will be archived". It also says "DNS version 2 is now available at https://codeberg.org/miekg/dns" and that it "should be 2x faster across the board". — [github.com/miekg/dns](https://github.com/miekg/dns)
- Recent v1 releases: v1.1.74 (2026-12-02), v1.1.73 (2026-08-19), v1.1.72 (2026-01-22), v1.1.70 (2026-01-09). — [pkg.go.dev versions](https://pkg.go.dev/github.com/miekg/dns?tab=versions)
- v2 (codeberg.org/miekg/dns): v0.6.153 published 2026-12-02, BSD-3-Clause. It has an `rdata` sub-package, EDNS0 options in a separate `Msg.Pseudo` section, a context-first API (`Exchange(ctx, m, "udp", addr)`), and sub-packages such as `dnsutil` and `dnstest`. The README calls it "young (< v1.0.0)" with room for breaking changes, plans v1.0.0 "In a year or two (2028?)", and leaves "Stable version" unchecked. — [pkg.go.dev codeberg.org/miekg/dns](https://pkg.go.dev/codeberg.org/miekg/dns)
- Debian packages v2 as `golang-codeberg-miekg-dns` and describes it as the successor. — [Debian tracker](https://tracker.debian.org/pkg/golang-codeberg-miekg-dns)
- The major reference projects (CoreDNS, dnsproxy at v1.1.73, blocky at v1.1.74) were all still on v1 as of 2026-12-07. — [dnsproxy go.mod](https://github.com/AdguardTeam/dnsproxy/blob/master/go.mod), [blocky go.mod](https://github.com/0xERR0R/blocky/blob/main/go.mod)

### Inferences
- (Inference) No urgency: v1 still gets fixes and the whole ecosystem still uses it. Keep the cache and forwarder code isolated from miekg-specific types where cheap (for example, store packed wire bytes), so a later v2 migration touches fewer places.
- (Inference) Adopting v2 now means accepting API churn (pre-1.0). For a small project that prefers stability, waiting is reasonable.

### Gaps
- Didn't read v2's `README-v1-to-v2.md` migration guide in full.
- No official v1 archival date found.

## 4. Request coalescing (singleflight)

### Takeaway
Coalescing identical in-flight queries is worth adding. It saves upstream traffic, and it is a defense in its own right: RFC 5452's "birthday" concern is several outstanding identical queries multiplying a spoofer's chances. dnsproxy enables it by default for exactly that reason. `golang.org/x/sync/singleflight` (an x/ module, a reasonable dependency) or a small map of channels behind a mutex both work. The pitfall is sharing one `*dns.Msg` among waiters: each waiter must get its own copy with its own client ID.

### Cited Findings
- dnsproxy's config documents `PendingRequests` as "used to mitigate the cache poisoning attacks by tracking identical requests and returning the same response for them, performing a single lookup. If nil, it will be enabled by default." — [proxy/config.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/config.go)
- dnsproxy's implementation (`proxy/pending.go`) keys on the same cache key (DO, type, class, lowercased name, plus ECS subnet if present) and uses `LoadOrStore` with a `finish` channel. When the leader finishes, it stores `Res.Copy()`. Each waiter then builds `origDNSCtx.Res.Copy().SetReply(dctx.Req)`: a fresh copy re-headed with the waiter's own ID and question. The error is shared too. — [proxy/pending.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/pending.go)
- dnsproxy uses `golang.org/x/sync/singleflight` only in its upstream-hostname bootstrap resolver (`upstream/cachingresolver.go`), not for DNS queries. — [upstream/cachingresolver.go](https://github.com/AdguardTeam/dnsproxy/blob/master/upstream/cachingresolver.go)
- CoreDNS vendors its own `plugin/pkg/singleflight` (a copy of the Go singleflight), but grepping the forward and cache plugins found no use of it, so CoreDNS doesn't coalesce forwarded queries. — [plugin/pkg/singleflight](https://github.com/coredns/coredns/tree/master/plugin/pkg/singleflight)
- Grepping blocky's `resolver/` package found no singleflight or pending-request coalescing. Its connection pool multiplexes up to 200 in-flight queries per TCP/DoT connection (`connPoolMaxInFlight = 200`, "Unbound's default"), which isn't coalescing. — [resolver/upstream_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/upstream_resolver.go)
- RFC 5452 section 9.1 lists what must match: addresses, ports, ID, query name, class and type. Its spoofing math gives the attacker a new window each time the TTL expires, so more concurrent outstanding queries for the same name widen the window. — [RFC 5452](https://www.rfc-editor.org/rfc/rfc5452.txt)

### Inferences
- Pitfalls and recommendations (inference, informed by dnsproxy):
  - Key: the same key as the cache (lowercased qname, qtype, qclass, DO, and CD if forwarded). Never include the client's message ID.
  - Never hand the same `*dns.Msg` to several clients. miekg/dns `WriteMsg` packs the message, and the server may set the ID and truncation per client, so give each waiter a copy (or unpack from shared bytes) and set its ID from its own request.
  - Don't propagate the leader's cancellation. With `singleflight.Do`, if the leader's context is the client's request context and that client times out, every waiter fails. Run the upstream call under a context tied to the forwarder's own timeout, or use `DoChan` with per-waiter select.
  - Errors are shared. A SERVFAIL or timeout for the leader reaches all waiters, which is acceptable, but don't cache it.
  - Remove the in-flight entry when done, which singleflight does, and before or with populating the cache, so there's no window where a later query neither hits the cache nor joins the flight. (Minor.)
- (Inference) Is `golang.org/x/sync` already in dns-home's dependency graph? Check go.mod. If it isn't, a mutex-guarded map of in-flight entries, each with a done channel and a result, is about 30 lines of stdlib code, the pattern dnsproxy uses.

### Gaps
- Didn't check whether Unbound or other non-Go resolvers document coalescing defaults to compare.

## 5. Concurrency limits for forwarding

### Takeaway
Cap in-flight upstream queries with a buffered-channel semaphore. Over the cap, answer REFUSED or SERVFAIL rather than queueing without bound. CoreDNS's `max_concurrent` is opt-in (default 0 = unlimited) and answers REFUSED when exceeded. For a home Pi, a cap of a few hundred is ample (estimate).

### Cited Findings
- CoreDNS forward: "Any new query that would raise the number of concurrent queries above the MAX will result in a REFUSED response". This rejection does not count as an upstream health failure. — [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)
- CoreDNS's source sets `maxConcurrent` only when `max_concurrent` is configured (it rejects negative values), and the check runs only when `f.maxConcurrent > 0`. So the default is unlimited. — [forward/setup.go](https://github.com/coredns/coredns/blob/master/plugin/forward/setup.go), [forward/forward.go](https://github.com/coredns/coredns/blob/master/plugin/forward/forward.go)
- Other CoreDNS forward defaults: policy `random` (also `round_robin`, `sequential`); health checks every 0.5s with `max_fails` 2; cached connections expire after 10s; with all upstreams unhealthy it tries a random one, unless `failfast_all_unhealthy_upstreams` is set, which returns SERVFAIL. — [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)
- Blocky's default upstream strategy `parallel_best` "picks 2 random (weighted) resolvers from the upstream group for each query and returns the answer from the fastest one", and down-weights upstreams that failed within the last hour. `random` asks one and falls back to a second; `strict` goes in order. — [blocky configuration.md](https://github.com/0xERR0R/blocky/blob/main/docs/configuration.md)

### Inferences
- (Inference) For "parallel upstream queries", blocky's racing two upstreams is the proven pattern. It doubles upstream traffic but bounds latency. Racing all upstreams multiplies traffic and gives each provider every query (a privacy cost). Racing two, then falling back to the rest, is a good middle ground.
- (Inference) The cap should count upstream exchanges, not client queries. With racing, one client query uses two slots. Coalescing and the cache cut the real load enough that a cap of about 100–500 (estimate) never triggers in normal home use but stops a misbehaving device or a reflection loop from exhausting goroutines and sockets.
- (Inference) Cancel the losing racer's exchange (pass a context) so its socket and slot are freed promptly.

### Gaps
- No published recommendation for a cap value at home scale; the numbers above are estimates.

## 6. Cache-poisoning defenses for a forwarder

### Takeaway
miekg/dns v1 gives a random ID only if you call `SetQuestion`/`Id()`, and it ignores replies with a mismatched ID on UDP. It never checks the question section. A forwarder that passes the client's message straight to `Exchange` reuses the client's ID. So dns-home must (a) set a fresh `dns.Id()` on every upstream query and restore the client's ID on the reply, (b) check that the reply's question (name case-insensitively, type, class) matches before caching or returning it, as CoreDNS and blocky do, and (c) not cache TC, error or malformed replies. A forwarder to well-known public resolvers is a much smaller target than a recursive resolver: it follows no referrals, so bailiwick checks matter less, but off-path UDP spoofing is still possible.

### Cited Findings
- miekg/dns v1 `id()` reads 16 bits from `crypto/rand` (it panics if the read fails). `SetQuestion` sets `dns.Id = Id()`. — [msg.go](https://github.com/miekg/dns/blob/master/msg.go), [defaults.go](https://github.com/miekg/dns/blob/master/defaults.go)
- `ExchangeWithConnContext` on a packet connection loops reading until `r.Id == m.Id`: "Ignore replies with mismatched IDs because they might be responses to earlier queries that timed out". On TCP a mismatch returns `ErrId`. The code has no question-section check. — [client.go](https://github.com/miekg/dns/blob/master/client.go)
- `Client.Exchange` dials a new connection per call ("Exchange... will always use new connections") and "does not retry a failed query, nor will it fall back to TCP in case of truncation". — [client.go](https://github.com/miekg/dns/blob/master/client.go)
- CoreDNS's proxy saves the client's ID, sets `state.Req.Id = dns.Id()` for the upstream exchange, and restores `ret.Id = originId` afterwards. — [plugin/pkg/proxy/connect.go](https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go)
- CoreDNS forward checks `state.Match(ret)` and returns FORMERR to the client on a mismatch. `Match` requires exactly one question, the QR (Response) bit set, a lowercased name equal to the request's, and equal qtype and qclass. CoreDNS's cache also refuses to store a response that fails `Match`. — [forward/forward.go](https://github.com/coredns/coredns/blob/master/plugin/forward/forward.go), [request/request.go](https://github.com/coredns/coredns/blob/master/request/request.go), [cache/cache.go](https://github.com/coredns/coredns/blob/master/plugin/cache/cache.go)
- Blocky's `responseMatchesRequest` compares question count and each question's type, class and name (`strings.EqualFold`). When a UDP reply's question doesn't match, blocky retries over TCP. — [resolver/caching_resolver.go and upstream_resolver.go](https://github.com/0xERR0R/blocky/tree/main/resolver)
- RFC 5452 §9.1: the resolver MUST match source and destination address, port, query ID, query name, class and type, and "A mismatch and the response MUST be considered invalid." §9.2: it MUST use an unpredictable source port from as large a range as practicable, different source ports for simultaneous outstanding queries, and an unpredictable query ID over the full 0–65535 range. — [RFC 5452](https://www.rfc-editor.org/rfc/rfc5452.txt)

### Inferences
- (Inference) Source ports: since `Exchange` dials a fresh connected UDP socket each time, the kernel assigns an ephemeral port per query, and Linux randomizes ephemeral ports (RFC 6056-style). A connected UDP socket also makes the kernel drop datagrams from any other source address or port, which satisfies the address and port matching of §9.1. Reusing one long-lived UDP socket for all queries (a connection pool) would weaken this, so keep per-query sockets for plain UDP.
- (Inference) Never forward the client's ID upstream. A LAN client's IDs may be predictable, and RFC 5452 requires an unpredictable ID. Copy the request (`msg.Copy()`), set `Id = dns.Id()`, and restore the client's ID on the reply.
- (Inference) Question matching: compare the name case-insensitively, type and class, exactly one question, and the QR bit set. On a mismatch, treat the reply as invalid: don't cache it; try the next upstream or retry over TCP as blocky does.
- (Inference) 0x20 (random query-name case) adds entropy but needs a case-preserving upstream. Public resolvers generally preserve case, but CoreDNS and blocky both compare case-insensitively and don't use 0x20. For a forwarder, 0x20 is optional hardening with a known compatibility risk; skip it unless it is cheap to test.
- (Inference) Out-of-bailiwick records: a forwarder trusts its recursive upstream, which already did bailiwick checks. Still, cache the whole response only under the question key (what CoreDNS and dnsproxy do). Never insert individual additional or authority records as answers for other names. That closes the Kaminsky-style vector where a forged response plants glue for another name.
- (Inference) Kaminsky risk for a forwarder vs a recursive resolver: a recursive resolver talks to many authoritatives over plain UDP and follows referrals, so the attack surface (and the value of injecting NS and glue) is large. A forwarder talks to two or three fixed upstreams. An off-path attacker has to guess the upstream IP (easy), the source port and the ID, and win the race against a fast public resolver. Random ports and IDs plus coalescing keep that impractical. Upstreams over DoT/DoH would remove the issue entirely; that's out of scope here.
- (Inference) Also: never forward or cache queries for the local domain or the PTR zone (dns-home already returns NXDOMAIN locally). Cap the TTL (CoreDNS uses 3600s for success and 1800s for denial) so a poisoned entry ages out. Floor very low TTLs (CoreDNS's minimum is 5s) to limit upstream amplification.

### Gaps
- Didn't verify which Linux ephemeral-port selection algorithm runs on Raspberry Pi OS kernels. It's widely documented as randomized, but no primary source was fetched here.
- No public data found on how many of the major public resolvers preserve 0x20 case.

## 7. EDNS0 handling, truncation and TCP fallback

### Takeaway
Advertise EDNS0 with a 1232-byte buffer to upstreams regardless of the client's request (DNS Flag Day 2020; blocky does exactly this). Keep the client's DO bit (and CD, if it is passed through). Strip the OPT record from the reply if the client didn't send EDNS0. Never cache the OPT RR or truncated responses. On TC, retry over TCP. When serving from cache, truncate per client according to the client's own buffer (or 512 bytes without EDNS) and set TC.

### Cited Findings
- DNS Flag Day 2020: the default EDNS buffer "should reflect the minimum safe size which is 1232" bytes, because that "will avoid fragmentation on nearly all current" networks. Responses that don't fit should fall back from UDP to TCP, so TCP/53 must work. — [dnsflagday.net/2020](https://www.dnsflagday.net/2020/)
- RFC 6891: "EDNS is a hop-by-hop extension to DNS", negotiated between each pair of hosts. "OPT RRs MUST NOT be cached, forwarded, or stored in or loaded from master files", and "The OPT record MUST NOT be cached." — [RFC 6891](https://www.rfc-editor.org/rfc/rfc6891.txt)
- Blocky's `upstreamUDPBufferFloor = 1232` is advertised to plain-DNS upstreams "independent of what the client requested", so that "A shared-cache miss can then fetch the full answer over UDP instead of falling back to TCP". It raises the size on a copy of the request (so "the caller's shared request... is never mutated"), keeps the client's DO bit, and removes the OPT from the reply if the client didn't send EDNS0 ("don't leak the resulting OPT record back"). On TC it retries over TCP and keeps the TCP reply only if it matches the question; it also retries SERVFAIL over TCP. — [blocky resolver/upstream_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/upstream_resolver.go)
- CoreDNS's proxy sets the upstream UDP buffer to `max(client size, 512)`, mirroring the client. When a UDP read fails because of an oversize message, it returns an empty response with TC set. CoreDNS forward retries over TCP on truncation only when `prefer_udp` is set (the TCP-client case); otherwise a UDP client gets the TC reply and retries over TCP itself. — [plugin/pkg/proxy/connect.go](https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go), [forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)
- dnsproxy sets `SetUDPSize(4096)` in a helper and reads the client's size into `dctx.udpSize`. — [proxy/helpers.go, proxy/dnscontext.go](https://github.com/AdguardTeam/dnsproxy/tree/master/proxy)
- miekg/dns: messages without an OPT RR "fallback to the historic limit of 512 bytes". The UDP read buffer is sized from the request's OPT `UDPSize()` when it is at least `MinMsgSize` (512). — [client.go](https://github.com/miekg/dns/blob/master/client.go)
- Caching across DO and CD: CoreDNS caches CD separately, lets a DO entry replace a non-DO one, and serves DO entries to non-DO clients with the DNSSEC RRs stripped. dnsproxy puts the DO bit in the key. Blocky doesn't cache CD responses. — [CoreDNS cache README](https://github.com/coredns/coredns/blob/master/plugin/cache/README.md), [dnsproxy cache.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/cache.go), [blocky caching_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/caching_resolver.go)
- CoreDNS doesn't store truncated responses; blocky doesn't either. — [CoreDNS cache.go](https://github.com/coredns/coredns/blob/master/plugin/cache/cache.go), [blocky caching_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/caching_resolver.go)

### Inferences
- Recommended rules for dns-home (inference, synthesized from the above):
  1. Build the upstream query from a copy of the client's question with a fresh ID, OPT size 1232, and the client's DO bit (and CD bit if passing it through). Don't forward the client's other EDNS options, such as cookies or ECS. EDNS is hop-by-hop.
  2. If the UDP reply has TC set, retry over TCP (dns-home already does) and cache only the full TCP reply, never the TC one.
  3. The cache key includes the DO bit. The simplest approach is DO in the key, as dnsproxy does, rather than CoreDNS's strip-on-read. Either don't forward CD (and so never cache CD answers, like blocky) or put it in the key.
  4. Store the reply without its OPT record (RFC 6891). On the way out, rebuild OPT from the client's own request: echo the client's size or the server's, the DO bit, nothing if the client sent no EDNS. Let miekg/dns `Msg.Truncate(size)` fit the reply to the client's buffer (512 without EDNS) for UDP clients, which sets TC.
  5. Cache only NOERROR (positive or NODATA) and NXDOMAIN. Derive the negative TTL from the SOA minimum in the authority section (RFC 2308 behavior, which blocky and CoreDNS follow). Don't cache SERVFAIL, REFUSED or FORMERR, or cache them only very briefly.
  6. On a cache hit, subtract the elapsed time from every RR TTL. Expire when it reaches 0. Clamp TTLs to a minimum and maximum (CoreDNS: 5s and 3600s).

### Gaps
- Didn't measure whether the Pi's LAN path or its common upstreams (1.1.1.1, 8.8.8.8, 9.9.9.9) ever need more than 1232 bytes for common record types. Flag Day guidance says TCP fallback covers it.
- Didn't verify the exact behavior of miekg/dns `Msg.Truncate` on v1.1.74 in this session; it has long been in v1, but its edge cases weren't re-read.
