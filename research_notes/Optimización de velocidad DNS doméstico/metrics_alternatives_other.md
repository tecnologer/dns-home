# Measurement, external caching resolvers, and other performance techniques for a small home DNS forwarder

Consulted 2026-12-07. Versions seen: dnsperf 2.16.0 (2026-08-05), dnspyre v3.12.0 (2026-08-08), flamethrower (now in the DNS-OARC GitHub org, last push 2026-11-13, not archived), miekg/dns v1.1.74 (2026-12-02, v1 is maintenance-only), systemd 262 man pages, dnsmasq 2.93 changelog, CoreDNS cache plugin docs (current). "[Estimate]" marks my own reasoning, not a sourced figure.

## Measurement: which metrics matter, what other home resolvers expose, and how to benchmark

### Takeaway
A home forwarder needs only a handful of counters: total queries/QPS, local vs forwarded vs NXDOMAIN, SERVFAIL and upstream timeouts, per-upstream latency (an average plus p50/p95/p99), and the cache hit ratio once a cache exists. All of these fit in memory and can be shown on the existing web UI, with no Prometheus and no SD writes. For benchmarking, use dnspyre or flamethrower from a LAN machine with a realistic query list. Measure cold and warm runs separately and report percentiles, not means.

### Cited Findings
**What comparable products expose**
- Blocky exports Prometheus metrics: query totals, request-duration histograms, response counters by type, a cache-entries gauge, cache hit and miss counters, and prefetch counters (prefetches performed, hits served from prefetch). — [Blocky Prometheus/Grafana docs](https://0xerr0r.github.io/blocky/main/prometheus_grafana)
- CoreDNS's cache plugin exports cache hits by type, cache requests (misses are deprecated and should be derived as requests minus hits), entries, prefetches, drops, served-stale and evictions. — [CoreDNS cache plugin](https://coredns.io/plugins/cache/)
- AdGuard Home added per-upstream response counts and average upstream processing time to its web UI (changelog item #1453). Community exporters expose an "average upstream response time" in ms. — [AdGuard Home CHANGELOG](https://www.github.com/AdguardTeam/AdGuardHome/blob/ce9bb588ed7b8f5f63ca707d9ca1a0bd039afca1/CHANGELOG.md); [Grafana dashboard 21403](https://grafana.com/grafana/dashboards/21403)
- Users report AdGuard Home average upstream times of about 21–47 ms. These are anecdotes, not benchmarks. — [GL.iNet forum](https://forum.gl-inet.com/t/what-is-a-good-average-upstream-response-time/62430)
- Pi-hole's dashboard centres on total queries, blocked queries and percentage blocked, top clients and top domains. — [Pi-hole book: reading statistics](https://littlebirdelectronics.com.au/books/the-pi-hole-book/reading-and-interpreting-statistics)

**Benchmark tools**
- dnsperf measures latency and throughput with a self-paced query load, which simulates network conditions. resperf raises the query rate steadily to find where a caching resolver's response rate falls off. DNS-OARC has maintained both since 2019 (they started at Nominum/Akamai). The latest dnsperf is 2.16.0 (2026-08-05). dnsperf is multithreaded, and each client needs two cores. — [DNS-OARC dnsperf page](https://www.dns-oarc.net/tools/dnsperf)
- dnspyre (a fork and rewrite of dnstrace) is a CLI benchmark that covers UDP, TCP, DoT, DoH and DoQ and any query type. It takes concurrency, a fixed duration and probability-weighted query lists, and draws histograms, boxplots and latency-over-time plots (PNG/SVG/PDF). — [dnspyre GitHub](https://github.com/Tantalor93/dnspyre). Latest release is v3.12.0 (2026-08-08), per the GitHub API.
- flamethrower is "a DNS performance and functional testing utility supporting UDP, TCP, DoT and DoH". It now lives under DNS-OARC (it was originally NS1's) and was active in Nov 2026. — [GitHub DNS-OARC/flamethrower](https://github.com/DNS-OARC/flamethrower)

**Typical home volume**
- I found no reliable per-household or per-device average. Pi-hole's own posts and forums give outliers instead: a router making 50–80k queries/day, a TP-Link router hitting NTP names 140k times/day, a printer sending 34M in a day, and a SmartThings hub averaging 82 queries/hour. — [Pi-hole "What really happens on your network" series](https://pi-hole.net/?p=20379); [Pi-hole discourse: How much traffic can Pi-hole handle](https://discourse.pi-hole.net/t/how-much-traffic-can-pi-hole-handle/3342)
- A single Android phone produced nearly 1000 requests/day to one Google location endpoint. — [lunarwatcher blog](https://lunarwatcher.github.io/posts/2020/05/17/what-i-learned-after-using-pihole-for-a-week.html)

### Inferences
- [Estimate] 10–40 devices at a few thousand to tens of thousands of queries/day each comes to roughly 50k–500k queries/day. That averages about 1–6 QPS, with bursts of tens to low hundreds of QPS (page loads, phones waking up). One misbehaving IoT device can dominate the total. Throughput is therefore not the bottleneck; latency is. Each forwarded uncached query costs a full upstream RTT, typically 10–50 ms. A local cache hit costs well under 1 ms.
- Minimal metric set, kept in memory (atomic counters plus a small fixed-size latency ring or histogram per upstream, reset on restart, never written to disk):
  1. Queries by outcome: local answer, local NXDOMAIN, forwarded, cache hit, SERVFAIL returned, upstream timeout.
  2. Per-upstream: request count, error/timeout count, and latency p50/p95/p99 over the last N samples.
  3. Cache hit ratio (hits divided by hits plus forwards). On home networks this is commonly well above 50% after warm-up. [Estimate; no rigorous home dataset found]
  4. Top clients and top names, optional. They are the cheapest way to spot a chatty IoT device.
- Methodology: build a query list from the household's real top names (export from the UI or from a week of logs). Run dnspyre or flamethrower from a wired LAN client, not on the Pi itself, so the load generator doesn't compete for CPU. Do a cold run (restart the service first), then a warm run, and compare p50/p95/p99 and the error count. Run the same list against the ISP resolver and directly against the chosen public upstream as baselines. A dig/kdig loop measuring "Query time" works for spot checks. dnsperf/resperf are overkill for finding a saturation point that a home will never reach, but resperf can confirm headroom on a Pi Zero/1.
- namebench is long dead; dnspyre and flamethrower are its practical successors for comparing upstreams. [Estimate: no 2026 source checked for namebench status]

### Gaps
- No representative dataset of queries per device per day or of home cache hit ratios. The only published figures are anecdotes.
- I did not verify the Pi-hole v6 REST API's exact statistics endpoints, so they are left out.
- I didn't confirm which percentiles dnspyre reports (the README didn't say). It is believed to print latency percentiles, but run it to confirm.

## External alternative: a local caching resolver (Unbound, dnsmasq, CoreDNS, etc.) on 127.0.0.1:5335 as the sole upstream

### Takeaway
The "Pi-hole + Unbound" pattern is well documented and light. Unbound runs on 127.0.0.1:5335 with one thread and a few MB of cache. In recursive mode it gains privacy (no single provider sees every query), but cold lookups get slower (up to a second or more with DNSSEC). It also adds a second package, config and failure point to a project whose selling point is "one binary". A small built-in cache gives most of the latency win at home scale. An external resolver is worth it mainly if you want recursion/DNSSEC validation or serve-stale/prefetch without writing them.

### Cited Findings
- Pi-hole's official guide installs Unbound with the distro package manager, binds it to 127.0.0.1 port 5335, and sets Pi-hole's only custom upstream to 127.0.0.1#5335. Recommended settings: prefetch on, one thread ("sufficient for most small networks"), a 1 MB receive buffer (so-rcvbuf), an EDNS buffer size of 1232 to avoid fragmentation, DNSSEC-stripped hardening, and private-address ranges. — [Pi-hole docs: unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- The same guide warns that first lookups of new domains in recursive mode "may take up to a second (or even more if you're also using DNSSEC)", and that later lookups under the same TLD usually finish in under 0.1 s. — [Pi-hole docs: unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- Its privacy argument: with recursion, no single upstream provider sees all lookups (for example, Google only sees queries for Google's own zones). — [Pi-hole docs: unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- Maintenance pitfalls from the guide:
  - On Debian Bullseye and later, unbound-resolvconf.service writes "nameserver 127.0.0.1" without the port into resolv.conf and must be disabled.
  - The 1 MB receive buffer needs net.core.rmem_max raised by sysctl, or the kernel won't grant it.
  - Some ISPs or routers intercept port 53, and CG-NAT can drop TCP DNS, which breaks recursion.
  - [Pi-hole docs: unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- Unbound's tuning docs say real memory use tends to be about 2–2.5× the configured cache sizes because of malloc overhead. They also recommend an rrset cache about twice the message cache. — [Unbound docs: Performance tuning](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html)
- The default RRset cache is 4 MB. This figure comes from a Netgate TNSR doc, a secondary source. Low-RAM OpenWrt configs go as low as a 100k message cache with one slab. — [Netgate TNSR cache tuning](https://docs.netgate.com/tnsr/en/latest/dns/tuning-cache.html); [OpenWrt forum](https://forum.openwrt.org/t/unbound-dns-resolver-process-gradually-consumes-ram-until-none-left-stops-resolving/20660)
- Reports of Unbound OOM on a 2 GB Pi involve large RPZ/blocklists, not default caches. — [IPFire community](https://community.ipfire.org/t/high-memory-consumption-dns-proxy-server/15646)
- dnsmasq caches 150 names by default ("huge cache size impacts performance"). It supports max-cache-ttl, a min-cache-ttl limited to one hour, and use-stale-cache (serves expired data while refreshing). By default it answers from hosts/config/DHCP with TTL 0, "meaning that the requester should not itself cache the information". — [dnsmasq man page](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html); current release line 2.93 per the [CHANGELOG](https://thekelleys.org.uk/dnsmasq/CHANGELOG)
- CoreDNS cache defaults: 9,984 entries (256 shards), success TTL capped at 3600 s and denial at 1800 s. Prefetch triggers when TTL drops below 10% for popular names. serve_stale serves expired entries for up to 1 h with TTL 0. — [CoreDNS cache plugin](https://coredns.io/plugins/cache/)
- AdGuard Home has a byte-sized cache (cache_size) and "optimistic caching" (serving expired entries). The expired-answer TTL changed from 60 s to 10 s in v0.108.0-b.5. — [DeepWiki: AdGuard Home cache system](https://deepwiki.com/AdguardTeam/AdGuardHome/3.3-dns-cache-system) (secondary); [Pi-hole discourse: optimistic caching](https://discourse.pi-hole.net/t/optimistic-caching-what-is-it/56761)

### Inferences
- [Estimate] Unbound with default caches and one thread sits at roughly 10–30 MB RSS on a Pi, and CPU at home QPS is negligible. Both fit easily in 1–4 GB.
- Port conflicts: the Go binary owns :53, so the external resolver must use a loopback-only alternate port (5335 by convention). systemd-resolved's stub on 127.0.0.53:53 is a separate issue the installer already handles. dnsmasq is often preinstalled or pulled in by other packages and binds :53 on all interfaces by default. Running it as the backend needs a non-default port and an interface-binding config.
- Forwarding mode (Unbound forwarding to a public resolver over DoT) keeps the low cold-lookup latency of big anycast resolvers and adds a cache, encryption and serve-stale. Recursive mode trades cold-lookup latency (hundreds of ms to 1 s+) for privacy and independence. For perceived speed at home, forwarding plus cache wins. For privacy, recursion wins.
- When to build the cache into the Go binary instead:
  - Single-binary/no-dependency is a hard requirement.
  - The workload is small enough that a bounded map with TTL expiry (a few thousand entries, a few MB) captures most of the benefit.
  - You want metrics such as hit ratio in your own UI.
  - Local answers never touch the cache, so UI edits stay immediate as long as local names are resolved before the cache is consulted.
- When the external resolver wins: you want DNSSEC validation, recursion, aggressive NSEC (RFC 8198), prefetch and serve-stale battle-tested without writing them. You also get a mature implementation that handles truncation/TCP fallback, 0x20 and many edge cases.
- Resilience: a local Unbound as the *sole* upstream is a new single point of failure. If it crashes, all forwarding fails. A safer design keeps a public upstream as a fallback (sequential or on timeout). [Estimate]
- A hybrid is possible: an optional "upstream" flag pointing at 127.0.0.1:5335 needs no code change beyond what upstream configuration already does. The project can document the pattern without shipping it.

### Gaps
- No measured Unbound RSS/CPU numbers on a Pi 3/4/5 in a primary source. The 10–30 MB figure is my estimate.
- No sourced latency comparison of a cold recursive vs a forwarded query from a home connection, beyond Pi-hole's "up to a second".
- Knot Resolver and AdGuard dnsproxy weren't researched in depth. Both are viable but bring their own config and packaging.

## Other techniques

### Takeaway
At home scale the important levers are client-visible: answer A and AAAA for local names together and quickly (an empty AAAA immediately, never a timeout), choose sensible local TTLs, and add a small upstream cache with serve-stale for resilience. Server internals (SO_REUSEPORT, socket buffers, GOMEMLIMIT, deep-copy vs atomic snapshot) are micro-optimisations at 1–100 QPS. Swapping the per-query deep copy for an atomically swapped immutable snapshot is still cheap and also simplifies reasoning. ECS and aggressive NSEC are not relevant to a non-validating home forwarder. Ad blocking speeds pages up as a side effect, but it changes the product scope.

### Cited Findings
**A/AAAA in parallel (Happy Eyeballs)**
- RFC 8305 (Happy Eyeballs v2) tells clients to send the AAAA query first and the A query immediately after, and not to wait for both before connecting. If A arrives first, the client waits a short "resolution delay" for AAAA (recommended 50 ms). A negative AAAA (NOERROR with no data), or no AAAA by the end of that delay, lets the client proceed. — [RFC 8305](https://www.rfc-editor.org/rfc/rfc8305)
- A Happy Eyeballs v3 draft keeps AAAA-first and adds an SVCB/HTTPS query just before AAAA and A. — [draft-pauly-happy-happyeyeballs-v3-00](https://www.ietf.org/archive/id/draft-pauly-happy-happyeyeballs-v3-00.html)

**Client-side caching (TTL floors and caps)**
- systemd-resolved (v262): caching is on by default, but responses from host-local servers aren't cached unless CacheFromLocalhost is set. StaleRetentionSec (default 0, since v254) can serve stale records after TTL, but only after trying upstream first. The man page documents no TTL cap. — [resolved.conf(5)](https://www.freedesktop.org/software/systemd/man/latest/resolved.conf.html)
- Android's DnsResolver module (an APEX since Android 10) keeps a system-wide cache shared by apps and uses the smallest TTL among the answer records. — [AOSP DnsResolver](https://source.android.com/docs/core/ota/modular-system/dns-resolver); [AOSP res_cache.cpp](https://android.googlesource.com/platform/packages/modules/DnsResolver/+/refs/heads/android14-platform-release/res_cache.cpp)
- macOS mDNSResponder caches answers and doesn't update the TTL it reports when answering from cache. Apple DTS says there is no documented way to change cache duration. — [Apple developer forums](https://developer.apple.com/forums/thread/836991)
- A dated (2018, updated 2019) measurement article reports these client behaviours:
  - mDNSResponder: minimum TTL about 15 s (other research suggests 12.5 s), maximum about 48 days, async refresh when under 15% of TTL remains.
  - Chrome: ignores TTL, caching a fixed 1 min.
  - Firefox: about 2 min off Windows.
  - Android: 2 s.
  - systemd-resolved: maximum 2 h.
  - Windows: honours TTL, maximum about a day or two.
  - Its Android "ignores TTL" claim conflicts with the AOSP source above, so treat the whole table as possibly stale. — [ctrl.blog: DNS client TTL](https://www.ctrl.blog/entry/dns-client-ttl.html)
- Windows DNS Client: the documented maximum positive cache TTL is 86,400 s (MaxCacheTtl / MaxCacheEntryTtlLimit). Sources conflict on the negative-cache default (300 s vs 900 s), and they are Windows 2000/2003-era docs. — [Microsoft docs (Win2000)](https://learn.microsoft.com/en-us/previous-versions/windows/it-pro/windows-2000-server/cc959517(v=technet.10)); [ITPro Today](https://itprotoday.com/microsoft-windows/controlling-positive-and-negative-caching)
- dnsmasq answers local and DHCP names with TTL 0 by default, so clients don't cache them, "the correct thing to do in almost all situations". — [dnsmasq man page](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)

**Socket and runtime tuning**
- miekg/dns Server has ReusePort ("set the SO_REUSEPORT socket option, allowing multiple listeners to be bound to a single address… only supported on certain GOOSes and when using ListenAndServe") and ReuseAddr. — [miekg/dns server.go](https://github.com/miekg/dns/blob/master/server.go)
- miekg/dns v1 is in maintenance mode. The README says "DNS version 2 is now available at codeberg.org/miekg/dns. The version here will only see specific fixes… At some point this repo will be archived". v1.1.74 was published 2026-12-02. — [pkg.go.dev miekg/dns](https://pkg.go.dev/github.com/miekg/dns)
- Pi-hole's Unbound guide recommends a 1 MB SO_RCVBUF for traffic spikes. The kernel only grants it if net.core.rmem_max is raised. — [Pi-hole docs: unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- Go's GC guide:
  - Doubling GOGC doubles heap overhead and roughly halves GC CPU.
  - GOMEMLIMIT (Go 1.19+) is a soft limit. A wrong setting slows the program "at most by 2x", and GC CPU is capped at about 50%. Leave 5–10% headroom.
  - Use it when the program is the main consumer of its memory. Don't use it to dodge OOM when already near the environment limit, and don't combine GOGC=off with a limit when memory is shared with other programs.
  - [Go GC guide](https://go.dev/doc/gc-guide)
- sync/atomic provides a generic typed atomic pointer (Go 1.19+). It enables "build a new immutable value, then swap the pointer" publication with lock-free reads. — [sync/atomic docs](https://pkg.go.dev/sync/atomic)

**Aggressive NSEC (RFC 8198)**
- Aggressive NSEC lets a *validating* resolver use cached, DNSSEC-validated NSEC/NSEC3 records to synthesize NXDOMAIN/NODATA (and wildcard answers) without asking authoritative servers. The RFC says using them without validation "may create serious security issues". It recommends capping negative TTLs at 10,800 s. The benefits are lower latency, less load and some mitigation of random-subdomain attacks. — [RFC 8198](https://www.rfc-editor.org/rfc/rfc8198)

**EDNS Client Subnet (RFC 7871)**
- RFC 7871 recommends ECS be off by default in all nameserver software. Where it is used, it recommends truncating to /24 (IPv4) and /56 (IPv6). It warns that the client's network "becomes visible to all servers involved" and that cache fragmentation means "the resulting drop in cache hits is very likely to defeat most latency benefits". Stubs MAY send source prefix length 0 to opt out. — [RFC 7871](https://www.rfc-editor.org/rfc/rfc7871)

### Inferences
- **A and AAAA together.** Modern clients send both at once for every name. For local names whose devices have no IPv6, return an immediate NOERROR with no data (plus SOA in authority for negative caching) for AAAA. Do the same for HTTPS/SVCB type-65 queries, which iOS/macOS and Chrome send. A slow or forwarded AAAA for a local name adds up to the 50 ms resolution delay, or worse. The project already returns NXDOMAIN for unknown local names and empty NOERROR for offline MAC devices, which is good. Check that the same holds for AAAA and HTTPS of *existing* names. [Estimate on HTTPS-query prevalence; well known, not sourced here]
- **Minimal responses.** For local answers, include only the answer section. Skip authority/additional except the SOA on negative answers. Responses stay small, well under the 1232-byte EDNS safe size, so truncation and TCP retry never happen. For forwarded answers, pass through the upstream response unchanged. [Estimate]
- **Local TTLs.** The current fixed 60 s is a reasonable middle ground. Most client caches honour TTL above their floor (mDNSResponder about 15 s, Chrome a fixed 60 s regardless). Options:
  - Static-IP devices could use a longer TTL (5–15 min) to cut repeat queries. The cost is that UI edits take up to one TTL to reach clients that already cached the old answer; the server itself stays immediate.
  - MAC/DHCP devices should stay short (30–60 s) because their IP can change.
  - Web-service names that resolve to dns-home itself can be long, because that address rarely changes.
  - dnsmasq's TTL-0 default puts freshness first, at the cost of a query every time. Since local answers take microseconds, that cost is tiny on a LAN.
  - "UI edits immediate" can never be guaranteed for clients that already cached an answer. Only the TTL bounds staleness, so keep it at 60 s or less if immediacy matters more than query count. [Estimate]
- **Negative TTL for local NXDOMAIN.** Use a short SOA minimum (for example 5–30 s) so a newly registered device becomes resolvable quickly on clients that cached the NXDOMAIN. Windows caches negative answers for 5–15 min by default, capped by the SOA TTL. [Estimate; based on the Windows figures above]
- **SO_REUSEPORT / multiple listeners.** It only helps when one UDP socket's read loop saturates a core, which means tens of thousands of QPS. At home it does nothing, and it can hide a second stale process holding the port. Skip it.
- **SO_RCVBUF.** The default Linux buffer (about 200 KB) holds over a thousand small queries. At home QPS, bursts never come close. Raising it only matters if drops show up as UDP receive errors in /proc/net/snmp. Skip it unless measured. [Estimate]
- **GOMEMLIMIT/GOGC.** A forwarder with no cache has a tiny live heap (a few MB), so GC cost is negligible. With a cache, set the cache's entry cap rather than tuning the GC. An optional soft limit of about 64–128 MB is harmless on a 1 GB Pi. Per the Go guide, it is fine when the program is the box's main tenant, and the worst case is slowdown, not a crash. GOGC changes aren't worth it. Systemd's MemoryMax gives a hard ceiling for the whole process. [Estimate]
- **Per-query deep copy → atomic snapshot.** Deep-copying 10–40 devices with services is maybe a few µs and a few KB of garbage per query. That is negligible next to a 10–50 ms upstream RTT, and even next to local-answer syscalls. [Estimate] Publishing an immutable snapshot through an atomic pointer has these properties:
  - It removes the allocation per query.
  - It keeps UI edits immediate, because the store swaps the pointer after every successful save.
  - It needs discipline: the snapshot must never be mutated after publication, and writers keep their copy-modify-save-swap order.
  - It is a correctness and simplicity win more than a speed win. Do it if the code touches the store anyway; it isn't urgent.
- **Aggressive NSEC (RFC 8198).** Not applicable. dns-home doesn't validate DNSSEC, and the RFC requires validation. It also matters most for recursive resolvers. If an upstream like Unbound or a public resolver does it, the home forwarder benefits passively.
- **ECS.** Don't add ECS. The home LAN's prefixes are private anyway, and the public egress IP is already visible to the upstream. For extra privacy, the forwarder could strip any ECS option clients send or send prefix length 0. Big public resolvers handle ECS policy themselves (some never send it). [Estimate on individual resolver policies; not verified here]
- **Upstream resilience techniques.**
  - Several upstreams, chosen by measured latency or raced in parallel (send to two, take the first answer).
  - A short per-try timeout (about 1–1.5 s) with fallback.
  - TCP retry on truncation.
  - Serve-stale (return an expired cache entry with a small TTL while refreshing, as CoreDNS serve_stale, dnsmasq use-stale-cache and AdGuard "optimistic caching" do). This hides upstream outages and cold misses on popular names.
  - Prefetch of popular names near expiry (as CoreDNS, Unbound and Blocky do).
  - Collapse identical in-flight queries into one upstream request (golang.org/x/sync singleflight).
  - All of these need only memory, no SD writes. [Estimate; the CoreDNS/dnsmasq/AdGuard behaviours are sourced above]
- **Ad blocking as a speed-up.** Blocking ad and tracker domains at DNS (answering with 0.0.0.0 or NXDOMAIN locally) removes those lookups and the subsequent connections. Pi-hole users often see 20–50% of queries blocked (one anecdote reports 65% at 350k/day), which can make pages load visibly faster. It adds list downloads, memory for lists (tens of MB for large lists) and false-positive support load, so it is a scope decision rather than an optimisation. — [Pi-hole discourse: 47% blocked](https://discourse.pi-hole.net/t/is-47-blocked-queries-normal-and-normal-for-constant-calls-home-by-unused-services/49065); [Pi-hole blog series](https://pi-hole.net/?p=20379)
- **Dependency note.** miekg/dns v1 is maintenance-only and moving to v2 on Codeberg. That is no performance issue now, but plan a migration before the v1 repo is archived.

### Gaps
- No current (2025–2026) primary source on macOS/iOS minimum TTL or Windows 10/11 negative-cache defaults. The figures come from older docs and a 2018 blog.
- No measured cost of the per-query deep copy for this codebase. A Go benchmark of Snapshot() would settle it.
- I didn't verify how often clients send HTTPS (type 65) queries for LAN names, or how each OS reacts to a slow reply to them.
- No primary source checked for public resolvers' ECS policies (Cloudflare, Quad9, Google).
