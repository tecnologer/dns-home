# Upstream selection strategy and transport for a small home DNS forwarder

Consulted 2026-12-07. Versions/dates seen: AdguardTeam/dnsproxy master (README says Go 1.26+, ~987 commits); CoreDNS forward plugin README on master; Blocky docs "latest"; miekg/dns v1.1.74 (published 2 Dec 2026, client.go on master; the README says v2 now lives at codeberg.org/miekg/dns and v1 gets only specific fixes); dnsmasq man page (current on thekelleys.org.uk); Unbound docs (nlnetlabs, "latest"). coredns.io didn't resolve, so the CoreDNS facts come from the GitHub README. The CACM page for "The Tail at Scale" returned 403, so those numbers come from secondary summaries.

Baseline from the brief (the user's own measurements, not sourced): 8.8.8.8 median 31 ms, max 83 ms; 9.9.9.9 median 59 ms, max 67 ms; 1.1.1.1 median 99 ms, max 191 ms; ISP forwarder ~3 s. Today: serial UDP with a 2 s timeout per upstream. Over Wi-Fi about 1 in 30 packets was lost, so each loss costs 2 s.

## Strategies used by existing forwarders (and what they do on timeout)

### Takeaway
Two families exist. One races upstreams: dnsproxy `parallel`, dnsmasq `--all-servers`, and Blocky `parallel_best`, which races 2 of N. The other picks one upstream and fails over after a timeout: CoreDNS, Blocky `strict`/`random`, dnsproxy `load_balance`, dnsmasq's default, and Unbound. Every failover design inherits its per-attempt timeout as the stall: 2 s in CoreDNS and Blocky, 1 s in dnsmasq's opt-in fast retry. Only racing designs, or Unbound-style adaptive RTO, hide a lost packet in about one RTT.

### Cited findings
**AdGuard dnsproxy**
- Upstream modes are `load_balance` (default), `parallel` and `fastest_addr`. `parallel` sends each query to all upstreams at once. `fastest_addr` returns only the fastest of the IPs that came back and "makes sense to run it with multiple upstream servers only". — [dnsproxy README](https://github.com/AdguardTeam/dnsproxy)
- How `load_balance` works in the source:
  - Each upstream gets a weight of 1 / (mean RTT). The mean is a plain cumulative average with no decay, so it isn't an EWMA.
  - The order is drawn by weighted random sampling (`sampleuv.NewWeighted`). On error it moves to the next upstream in that order.
  - A failed exchange is recorded as an RTT equal to `defaultTimeout`, which lowers that upstream's weight.
  - An upstream with no stats gets weight 1, far above any measured weight, so new upstreams are tried first.
  - With a single upstream it neither retries nor updates RTT.
  - If all upstreams fail it returns the error "all upstreams failed".
  - [dnsproxy proxy/exchange.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/exchange.go)
- `ExchangeParallel`:
  - It returns the first reply whose Rcode is not SERVFAIL ("A SERVFAIL response is not considered successful").
  - It keeps the first SERVFAIL and returns it only if every other upstream also fails or SERVFAILs.
  - It waits for all upstreams only in that all-fail case.
  - NXDOMAIN and REFUSED count as successful answers. The code checks only for SERVFAIL.
  - [dnsproxy upstream/parallel.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/upstream/parallel.go)
- The upstream `Timeout` option's comment says it's "the default upstream timeout", that it's also used for bootstrap, and that "Zero value disables the timeout". The library sets no default; the caller supplies it. — [dnsproxy upstream/upstream.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/upstream/upstream.go)

**CoreDNS `forward`**
- `policy` is `random` (default), `round_robin` or `sequential`.
- Health checks run every 0.5 s by default while an upstream is unhealthy. `max_fails` defaults to 2.
- Cached connections `expire` after 10 s.
- `read_timeout` defaults to 2 s per upstream. The README also says "The read timeout is static at 2s", which it doesn't reconcile with the option.
- `failover` retries the next upstream on the RCODEs you list (e.g. SERVFAIL, REFUSED). NOERROR can't be listed. When every upstream has been tried, the last response is returned.
- If all upstreams are unhealthy, it tries a random one anyway, unless `failfast_all_unhealthy_upstreams` is set, in which case it returns SERVFAIL immediately.
- `max_concurrent` sheds load with REFUSED, and the README budgets about 2 KB per concurrent query.
- DoT and DoH need at least TLS 1.2; DoQ uses TLS 1.3.
- [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)

**Blocky**
- `parallel_best` is the default. It "picks 2 random (weighted) resolvers… for each query" and "returns the answer from the fastest one".
- Resolvers that "failed to answer within the last hour" are less likely to be picked. With 10 upstreams, each gets about 20% of queries.
- `random` picks one weighted resolver and, if it fails, sends the query to a second.
- `strict` tries them in configured order.
- The default `upstreams.timeout` is 2 s.
- `upstreams.init.strategy` defaults to `blocking`, which tests upstreams before serving.
- [Blocky configuration docs](https://0xerr0r.github.io/blocky/latest/configuration/)

**dnsmasq**
- By default it sends each query to one server and "tries to favour servers that are known to be up".
- `--all-servers` sends every query to all servers and returns the first reply.
- `--strict-order` follows resolv.conf order.
- `--fast-dns-retry` makes dnsmasq do its own retries. They start after 1000 ms by default, back off exponentially, and continue for 10000 ms by default. Without it, "dnsmasq relies on DNS clients to do retries; it does not generate timeouts itself."
- `dns-forward-max` defaults to 150.
- [dnsmasq man page](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)
- Re-test timing is compile-time: `FORWARD_TEST 50` queries and `FORWARD_TIME 20` seconds, after which it races all servers again to pick the fastest. — [Simon Kelley, dnsmasq-discuss 2019](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2019q4/013616.html)
- Older posts cite 10 s instead of 20 s. — [2018 post](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2018q2/012255.html), [Pi-hole thread](https://discourse.pi-hole.net/t/the-way-dnsmasq-choses-its-favor-forward-destination/8647)
- Per that Pi-hole thread, a SERVFAIL or REFUSED reply, or a client retry, also triggers re-probing all servers. — [Pi-hole thread](https://discourse.pi-hole.net/t/the-way-dnsmasq-choses-its-favor-forward-destination/8647)

**Unbound** (selection among authoritative servers, as documented)
- RTT and timeout data are kept per IP in the infra cache, with `infra-ttl` defaulting to 15 min.
- It picks the fastest server, choosing randomly among servers within a 400 ms RTT band.
- An unknown IP is assumed to have a 376 ms timeout, so new servers fall inside the band.
- Each timeout doubles that server's timeout.
- At 12 s it enters probing mode. At 120 s the server is blocked for one `infra-ttl`.
- [Unbound timeout/server-selection doc](https://unbound.docs.nlnetlabs.nl/en/latest/reference/history/info-timeout-server-selection.html)

**systemd-resolved**
- `DNS=` queries go "to one of the listed DNS servers". `FallbackDNS=` is used only when no other server is known.
- `DNSOverTLS=` defaults to "no". "opportunistic" falls back to plaintext if the server doesn't support TLS.
- The server-switching and timeout details are in systemd-resolved.service(8), which I didn't fetch.
- [resolved.conf(5)](https://www.freedesktop.org/software/systemd/man/latest/resolved.conf.html)

**dnscrypt-proxy** (related)
- It ranks resolvers by an initial RTT estimate and updates them with an EWMA.
- It offers `p2`/`wp2` ("power of two": pick the better of two random candidates by RTT and success rate). — [dnscrypt-proxy load-balancing wiki (third-party mirror)](https://github-wiki-see.page/m/DNSCrypt/dnscrypt-proxy/wiki/Load-Balancing-Options)

### Inferences
- dns-home today behaves like CoreDNS/Blocky `strict` with a 2 s read timeout. That matches the industry default, which explains the 2 s stall. All the 2 s defaults assume the client will retry; home stubs often wait 5 s before they do.
- Unbound's design, applied to forwarders, shows that a per-upstream adaptive timeout is the proven way to avoid fixed multi-second stalls: start around 376 ms, double on timeout, and decay back. A home forwarder only needs a simplified form, such as an RTT-based timeout with a floor.
- dnsproxy's cumulative-mean weighting never forgets, so an upstream that was slow last week stays down-weighted. An EWMA or a sliding window, as in dnscrypt-proxy, adapts better.

### Gaps
- I didn't confirm dnsproxy's CLI default `--timeout`. From memory it's 10 s, unverified, and the README fetch didn't show it.
- I didn't confirm systemd-resolved's exact per-attempt timeout or its server-switch rules, because the service(8) page wasn't fetched.
- I didn't fetch Unbound's forward-zone behaviour. I'm assuming forwarders go through the same infra-cache RTT selection, but that's unverified.

## Hedging, recommended timeouts and the extra upstream load

### Takeaway
The cheapest fix is a hedge. Send to the fastest upstream first. If no answer arrives within about 2–3× its typical RTT, send the same query to the second upstream, and take the first acceptable answer. Keep an overall deadline of about 1.5–2 s, then SERVFAIL. Racing every query costs N× load, which is irrelevant at home scale but unnecessary. A hedge adds only a few percent.

### Cited findings
- "The Tail at Scale" (Dean & Barroso, CACM 2013) defers the secondary request until the first has been outstanding longer than the 95th-percentile expected latency. Secondary sources say this limits extra load to about 5% while sharply cutting the tail. — [Acolyer summary](https://blog.acolyer.org/2015/01/15/the-tail-at-scale/)
- The paper's Google BigTable benchmark: hedging after 10 ms cut tail latency from 1,800 ms to 74 ms with about 2% more requests. Secondary summaries disagree on whether that tail was p99 or p99.9, and the primary was blocked (403). — [Acolyer summary](https://blog.acolyer.org/2015/01/15/the-tail-at-scale/), [warrenqi summary](https://warrenqi.github.io/2020/03/28/tail-at-scale.html)
- Blocky's default of racing 2 weighted upstreams (`parallel_best`) is an industry precedent for 2× load as the default home choice. — [Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/)
- dnsmasq's opt-in retry starts at 1000 ms and backs off exponentially for up to 10 s. — [dnsmasq man page](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)
- Unbound's initial timeout for an unknown server is 376 ms. — [Unbound doc](https://unbound.docs.nlnetlabs.nl/en/latest/reference/history/info-timeout-server-selection.html)

### Inferences (estimates, derived from the brief's measurements)
- **Hedge delay.** With 8.8.8.8 at median 31 ms and max 83 ms, a hedge at about 100–150 ms fires for well under 5% of queries (essentially only real losses). After a loss, the user waits about 150 ms plus 9.9.9.9's ~60 ms, roughly 200–250 ms, instead of 2 s.
  - An adaptive delay is better. One option is the primary's p95 or EWMA RTT × 3, clamped to 50–300 ms.
  - An Unbound-like fixed start of about 376 ms for upstreams with no history is also reasonable.
- **Overall deadline.** Use about 1.5–2 s. Within it, resend once to the primary at about 500 ms, since lost UDP is usually independent. After the deadline, SERVFAIL fast rather than let the client's own 5 s stub timeout fire.
- **Load.**
  - Full parallel to N upstreams = N× queries. Blocky-style 2-of-N = 2×. A hedge at p95 ≈ 1.05×.
  - For 10–40 home devices (an estimated few thousand to a few tens of thousands of queries a day after caching), even 2× is negligible for public anycast resolvers and for the Pi. Hedging is preferred mainly for politeness and to keep RTT statistics clean.
- **Wi-Fi loss.** At about 1 loss in 30 (~3.3%), a fixed 2 s timeout adds an expected ~67 ms to the mean and a 2 s p97 tail. A 150 ms hedge cuts the expected penalty to about 5–8 ms and the tail to about 250 ms. A wired link for the Pi removes most of the cause.
- **Upstream set.**
  - The ISP forwarder (~3 s) should never be in the race.
  - 1.1.1.1 (median 99 ms from this site) is worth keeping only as a third, rarely used fallback.
  - Order by measured RTT, not by configuration.

### Gaps
- I didn't verify the exact numbers in the primary Tail-at-Scale paper (CACM returned 403).
- I found no published study of hedge delays specifically for DNS forwarders. The values above are estimates.

## Treating SERVFAIL, REFUSED, FORMERR and NXDOMAIN while another upstream is pending

### Takeaway
Treat NXDOMAIN and NOERROR (including an empty NODATA answer) as final answers and return them immediately. Treat SERVFAIL and REFUSED as "this upstream failed": keep waiting for, or immediately hedge to, the other upstream. Return the SERVFAIL only if everyone fails. Treat FORMERR as an upstream or EDNS problem: don't return it to the client while another upstream may still succeed.

### Cited findings
- dnsproxy `parallel` treats only SERVFAIL as unsuccessful, so NXDOMAIN wins the race. It keeps the first SERVFAIL as a last resort. — [dnsproxy parallel.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/upstream/parallel.go)
- CoreDNS fails over only on the RCODEs you configure, typically SERVFAIL and REFUSED. NOERROR can't be listed, and when every upstream has been tried it returns the last response. — [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)
- dnsmasq goes back to querying all servers on SERVFAIL or REFUSED. — [Pi-hole thread](https://discourse.pi-hole.net/t/the-way-dnsmasq-choses-its-favor-forward-destination/8647)

### Inferences
- When one SERVFAIL arrives while the hedge hasn't fired yet, the forwarder should fire the hedge immediately rather than wait out the delay.
- SERVFAIL from big public resolvers is often a DNSSEC validation failure for that name. The other resolver may return the same thing, so cap the wait at the overall deadline.
- NXDOMAIN from a validating public resolver is authoritative enough for home use. Racing past it would only help against a lying resolver, which is out of scope.
- A truncated (TC=1) UDP reply means "retry this upstream over TCP", not failure. That's the current behaviour, and it's fine.

### Gaps
- I didn't check how dnsproxy or CoreDNS handle FORMERR specifically. The advice above is an inference.

## Transport: UDP vs TCP reuse vs DoT vs DoH vs DoQ

### Takeaway
On a clean wired link, warm UDP is the fastest and simplest. Persistent TCP or DoT to the same anycast resolver costs only the RTT once the connection is warm, but a cold connection adds handshakes (TCP + TLS 1.3 ≈ 2 extra RTTs). Encrypted transports measured without connection reuse are 100 ms to 1 s slower and fail more often.

If the goal is purely latency on this Pi, the recommendation is:
- Keep UDP with hedging and retransmit as the primary path.
- If adding an encrypted transport, use DoT with one long-lived, pipelined connection per upstream, with UDP as fallback.
- DoH over HTTP/2 is acceptable via the Go stdlib.
- DoQ needs a third-party QUIC library and isn't worth it here.

### Cited findings
**RFCs**
- RFC 7766 (DNS over TCP):
  - Clients and servers SHOULD reuse connections, and clients SHOULD pipeline without waiting for replies.
  - Servers SHOULD process queries concurrently, and clients MUST handle out-of-order responses, matching them by message ID and question.
  - The server idle timeout is "on the order of seconds"; no specific value is given.
  - TCP Fast Open can save up to one RTT on reconnect.
  - [RFC 7766](https://www.rfc-editor.org/rfc/rfc7766.html)
- RFC 7858 §3.4 (DoT): clients SHOULD reuse a single TCP/TLS connection for multiple queries, and both sides should keep idle connections open for some time. — [RFC 7858](https://www.rfc-editor.org/rfc/rfc7858.txt)
- RFC 8484 (DoH): "HTTP/2 is the minimum RECOMMENDED version of HTTP for use with DoH". — [RFC 8484](https://www.rfc-editor.org/rfc/rfc8484.txt)
- I cited RFC 8310 (DoT strict vs opportunistic usage profiles) and RFC 9250 (DoQ: UDP port 853, one query per QUIC stream, 0-RTT possible) from knowledge and didn't re-fetch them this session. — [RFC 8310](https://www.rfc-editor.org/rfc/rfc8310.html), [RFC 9250](https://www.rfc-editor.org/rfc/rfc9250.html)

**Böttger et al., IMC 2019** ("An Empirical Study of the Cost of DNS-over-HTTPS")
- On a local testbed, UDP, TLS and HTTP/2 all resolved in 1–10 ms. The first TLS/HTTP/2 query was slower because of session setup.
- A DoH exchange costs about 30× the bytes and 15× the packets of UDP, or about 4× with a persistent connection (Google and Cloudflare).
- In the head-of-line test (1 in 25 queries delayed by 1 s), TLS and HTTP/1.1 delayed the queries that followed. UDP and HTTP/2 didn't.
- Impact on Firefox onload was marginal.
- [APNIC blog by the author](https://blog.apnic.net/2019/12/06/is-new-always-better-udp-vs-doh/), [arXiv 1909.06192](https://arxiv.org/abs/1909.06192)

**Hounsel et al., WWW 2020** ("Comparing the Effects of DNS, DoT, and DoH on Web Performance")
- Encrypted lookups are generally slower than Do53.
- On lossy networks, pages sometimes loaded faster with DoT or DoH because of TCP retransmission. As network quality fell, Do53 was fastest and DoH up to about 1 s slower.
- DoH page loads failed more often.
- These come from search summaries of the preprint; I didn't fetch the full PDF. — [arXiv 1907.08089](https://arxiv.org/abs/1907.08089)

**Doan, Tsareva & Bajpai, PAM 2021** (3.2k RIPE Atlas home probes)
- Do53 medians were about 10–30 ms for most resolvers.
- DoT was more than 100 ms slower for nearly all data points (100 ms to about 1 s), mostly from handshakes, because Atlas doesn't reuse connections.
- Failure rates were 22.9% for DoT against 7.9% for Do53 overall. Google and Cloudflare DoT were only about 0.5 points worse than their Do53.
- The APNIC summary's DoT baseline numbers look internally inconsistent.
- [APNIC summary](https://blog.apnic.net/2021/04/13/measuring-dns-over-tls-from-the-edge/), [paper PDF](https://home.cit.tum.de/~doan/2021-pam-paper.pdf)

**miekg/dns (v1.1.74)**
- `Client.Net` accepts "tcp-tls" for DoT, with `TLSConfig *tls.Config`. `DialWithTLS` and `DialTimeoutWithTLS` exist.
- `ExchangeWithConn`/`ExchangeWithConnContext` reuse an existing `*Conn`.
- The package default `dnsTimeout` is 2 s, used for dial, read and write when unset.
- There's no DoH. v2 is moving to codeberg.org/miekg/dns.
- [client.go](https://raw.githubusercontent.com/miekg/dns/master/client.go), [pkg.go.dev](https://pkg.go.dev/github.com/miekg/dns)
- CoreDNS's forward plugin, built on miekg/dns, supports DoT, DoH and DoQ upstreams and caches connections for 10 s by default. That's a working reference design. — [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)

### Inferences
- **Cold vs warm** (estimate, using 8.8.8.8 at ~31 ms):
  - Warm UDP ≈ 31 ms. Warm DoT/TCP ≈ 31 ms plus a little per-message TLS overhead.
  - Cold TCP ≈ 62 ms. Cold TLS 1.3 ≈ 93 ms; TLS 1.2 adds one more RTT.
  - Without keeping connections open (e.g. a 10 s idle expiry with sparse home traffic), many queries would pay the cold cost. A long idle timeout, or a keepalive query, matters more than the choice of transport.
  - Servers may close idle connections themselves; Google and Cloudflare do after some tens of seconds (unverified). So the client must handle the close and reconnect without failing the in-flight query.
- **Loss on TCP/DoT.** A lost segment is retransmitted by the kernel after the RTO. Linux's minimum RTO is 200 ms (from general knowledge, not fetched). That's far better than a 2 s DNS timeout but worse than a 150 ms hedge.
- **Head-of-line blocking.** One persistent pipelined connection carries all queries, so a single loss stalls every query in flight on it (the Böttger finding, applied to TCP). With 40 devices this is acceptable, and racing over UDP to a second upstream still covers it.
- **Go stdlib.**
  - `crypto/tls` plus miekg/dns covers DoT.
  - `net/http` negotiates HTTP/2 automatically over TLS, so DoH needs no new dependency: POST or GET of `application/dns-message`, with the response unpacked by miekg/dns.
  - The Go stdlib has no QUIC/HTTP3 client as of the versions seen, so DoQ would need quic-go. This is from knowledge and should be verified against Go 1.26 release notes.
- **Pi cost** (estimate): one or two persistent TLS connections and a few hundred queries an hour are negligible on any Pi. TLS 1.3 handshakes with ECDHE are single-digit milliseconds of CPU even on a Pi Zero-class ARM. The goroutine and buffer memory is in the tens of KB, against the CoreDNS guide of about 2 KB per concurrent query.
- Privacy is secondary, so DoT/DoH's main benefit here is reliability over TCP on lossy Wi-Fi (Hounsel), not speed. On wired Ethernet, UDP with hedging is the fastest.

### Gaps
- I found no recent (2024–2026) published benchmark of warm DoT/DoH latency to Google or Quad9 from home vantage points. The best numbers are pre-2022 and measured without connection reuse.
- I didn't verify Google's or Quad9's DoT/DoH server-side idle timeouts.
- I didn't verify whether Go 1.26's stdlib has added QUIC.

## Geography, anycast and periodic re-measurement

### Takeaway
All candidate public resolvers are anycast. Which one is fastest depends on the site's routing to the nearest PoP, not on brand: from this Pi, 8.8.8.8 wins and 1.1.1.1 loses, unlike in many global rankings. So rank by local measurement and keep re-measuring cheaply from live traffic, not by assumption.

### Cited findings
- RIPE Atlas shows the same resolver ranging from 10 ms to over 300 ms Do53 median depending on region (Google 10.2–23.4 ms; some resolvers up to 339 ms). — [APNIC summary of Doan et al.](https://blog.apnic.net/2021/04/13/measuring-dns-over-tls-from-the-edge/)
- dnsmasq re-races all servers every 50 queries or 20 s. — [Kelley 2019](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2019q4/013616.html)
- Blocky penalises upstreams that failed in the last hour. — [Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/)
- Unbound ages RTT data after 15 min `infra-ttl`. — [Unbound doc](https://unbound.docs.nlnetlabs.nl/en/latest/reference/history/info-timeout-server-selection.html)
- dnsproxy learns passively from real query RTTs, with failures counted as a timeout-length RTT. — [dnsproxy exchange.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/exchange.go)
- CoreDNS probes only unhealthy upstreams, every 0.5 s. — [CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)

### Inferences (recommended values, estimates)
- **Passive measurement.** Record the RTT of every upstream answer in an EWMA (alpha ≈ 0.1–0.2) and count a timeout as a large sample. Hedges and races give free samples of the secondary.
- **Active probe.** A light probe keeps statistics fresh for rarely used upstreams: one query (e.g. the root `.` NS, as CoreDNS health checks do) to each non-primary upstream every 30–60 s, or a dnsmasq-style "race everything once every ~50 queries or ~20 s".
- **Decay.** Age out failure penalties after about 15 min, like Unbound's infra-ttl, so a recovered upstream comes back.
- **Re-pick the primary** when another upstream's EWMA is consistently lower by a margin (e.g. more than 20% or 10 ms), to avoid flapping. Unbound's 400 ms band is too coarse for 30–100 ms forwarders.
- **Upstream list for this site.** 8.8.8.8 / 8.8.4.4 primary, 9.9.9.9 secondary, 1.1.1.1 tertiary, ISP never. Including both anycast IPs of the same operator gives a cheap path-diverse retry, but correlated failure is likely.

### Gaps
- I found no source quantifying how often anycast PoP assignment changes for home ISPs, so I can't say how often re-measurement is strictly needed. 30–60 s probing is a conservative estimate.
