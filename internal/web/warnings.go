package web

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
	"golang.org/x/net/publicsuffix"
)

// dnsWarnings returns every warning about a saved domain and upstream list.
func dnsWarnings(domain string, upstreams []string) []string {
	warnings := upstreamWarnings(upstreams)
	if warning := domainWarning(domain); warning != "" {
		warnings = append([]string{warning}, warnings...)
	}

	return warnings
}

// upstreamWarnings returns what may go wrong with upstreams, a list that already passed
// store.NormalizeUpstreams. Warnings never block saving. Addresses of no known provider
// warn only when they look like a router: there's no telling what else they do.
func upstreamWarnings(upstreams []string) []string {
	var warnings []string

	if first, other, mixed := mixedPolicies(upstreams); mixed {
		warnings = append(warnings, fmt.Sprintf(
			i18n.T("%s and %s filter differently, so a site may open or be blocked depending on which one answers first. "+
				"Use two addresses of one provider."), first.Name, other.Name))
	}

	for _, upstream := range upstreams {
		addrPort, err := netip.ParseAddrPort(upstream)
		if err == nil && addrPort.Addr().IsPrivate() {
			warnings = append(warnings, fmt.Sprintf(
				i18n.T("%s looks like a router. Routers are usually slow DNS forwarders; a public provider answers faster."),
				addrPort.Addr()))
		}
	}

	return warnings
}

// mixedPolicies returns two known providers in upstreams that block different things.
func mixedPolicies(upstreams []string) (store.UpstreamPreset, store.UpstreamPreset, bool) {
	var known []store.UpstreamPreset

	for _, upstream := range upstreams {
		if preset, found := providerOf(upstream); found {
			known = append(known, preset)
		}
	}

	for _, other := range known {
		if other.Blocks != known[0].Blocks {
			return known[0], other, true
		}
	}

	return store.UpstreamPreset{}, store.UpstreamPreset{}, false
}

func providerOf(upstream string) (store.UpstreamPreset, bool) {
	for _, preset := range store.UpstreamPresets() {
		if slices.Contains(preset.Upstreams, upstream) {
			return preset, true
		}
	}

	return store.UpstreamPreset{}, false
}

// domainWarning returns why domain may cause trouble, or "". It never blocks saving.
func domainWarning(domain string) string {
	switch {
	case domain == "local" || strings.HasSuffix(domain, ".local"):
		return i18n.T(".local is used by Apple devices, printers and smart speakers to find each other (Bonjour/mDNS). " +
			"Using it here can break that, and Macs may not resolve your names. home.arpa avoids the problem.")
	case domain == store.DefaultDomain || strings.HasSuffix(domain, "."+store.DefaultDomain):
		return ""
	}

	if _, icann := publicsuffix.PublicSuffix(domain); icann {
		return domain + i18n.T(" is a real internet domain. From this network, names under it will be answered by "+
			"dns-home instead of the real site, and browsers may require HTTPS for some of them.")
	}

	return ""
}
