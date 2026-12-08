package resolver

import (
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
)

func TestMeasure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		handler     dns.HandlerFunc
		wantSamples int
		maxTook     time.Duration
	}{
		{
			name:        "answers",
			handler:     answering("192.0.2.1"),
			wantSamples: LookupsPerAddr,
			maxTook:     time.Second,
		},
		{
			name:        "nxdomain_counts_as_answer",
			handler:     failing(dns.RcodeNameError),
			wantSamples: LookupsPerAddr,
			maxTook:     time.Second,
		},
		{
			name:    "servfail_is_left_out",
			handler: failing(dns.RcodeServerFailure),
			maxTook: time.Second,
		},
		{
			name:    "silent_server",
			handler: silent,
			maxTook: measureDeadline + 500*time.Millisecond,
		},
		{
			name: "parallel",
			handler: func(writer dns.ResponseWriter, req *dns.Msg) {
				time.Sleep(300 * time.Millisecond)
				answerA(writer, req)
			},
			wantSamples: LookupsPerAddr,
			maxTook:     900 * time.Millisecond, // 5 in a row would take 1.5 s
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			addr := startDNS(t, test.handler)

			start := time.Now()
			samples := Measure(t.Context(), []string{addr})
			took := time.Since(start)

			assert.Len(t, samples[addr], test.wantSamples)
			assert.Less(t, took, test.maxTook)

			for _, sample := range samples[addr] {
				assert.Positive(t, sample)
			}
		})
	}
}

func TestMeasureNames(t *testing.T) {
	t.Parallel()

	names := measureNames()
	assert.Len(t, names, LookupsPerAddr)

	seen := map[string]bool{}
	for _, name := range names {
		assert.False(t, seen[name], name)
		assert.True(t, strings.HasSuffix(name, ".com.") || strings.HasSuffix(name, ".org."), name)
		assert.True(t, dns.IsFqdn(name), name)

		seen[name] = true
	}
}
