package resolver

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/miekg/dns"
)

const (
	measureQueryTimeout = 2 * time.Second
	measureDeadline     = 2500 * time.Millisecond
	freshLookups        = 3 // never-visited names: the provider resolves them cold
	freshNameChars      = 16

	// LookupsPerAddr is how many lookups Measure sends to each address.
	LookupsPerAddr = 5
)

type sample struct {
	addr string
	took time.Duration
	ok   bool
}

// Measure sends a few popular and never-visited lookups to every address (IP:port), all in
// parallel, and returns each address's answer times once all answer or the deadline passes.
// NXDOMAIN counts as an answer; failed lookups are left out.
func Measure(ctx context.Context, addrs []string) map[string][]time.Duration {
	ctx, cancel := context.WithTimeout(ctx, measureDeadline)
	defer cancel()

	client := &dns.Client{Net: "udp", Timeout: measureQueryTimeout}
	results := make(chan sample, len(addrs)*LookupsPerAddr) // buffered: senders never block

	for _, addr := range addrs {
		for _, name := range measureNames() {
			go func() {
				took, ok := queryOnce(ctx, client, addr, name)
				results <- sample{addr: addr, took: took, ok: ok}
			}()
		}
	}

	samples := make(map[string][]time.Duration, len(addrs))

	for range cap(results) {
		select {
		case result := <-results:
			if result.ok {
				samples[result.addr] = append(samples[result.addr], result.took)
			}
		case <-ctx.Done():
			return samples
		}
	}

	return samples
}

func queryOnce(ctx context.Context, client *dns.Client, addr, name string) (time.Duration, bool) {
	query := new(dns.Msg).SetQuestion(name, dns.TypeA)

	resp, took, err := client.ExchangeContext(ctx, query, addr)
	if err != nil {
		return 0, false
	}

	return took, resp.Rcode == dns.RcodeSuccess || resp.Rcode == dns.RcodeNameError
}

// measureNames returns the names for one address: two popular ones, likely in the
// provider's cache, and freshLookups made up ones that can't be.
func measureNames() []string {
	popular := []string{"www.wikipedia.org.", "www.google.com."}

	names := make([]string, 0, len(popular)+freshLookups)
	names = append(names, popular...)

	for range freshLookups {
		names = append(names, freshName())
	}

	return names
}

func freshName() string {
	return rand.Text()[:freshNameChars] + ".com."
}
