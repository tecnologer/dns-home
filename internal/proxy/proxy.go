// Package proxy forwards HTTP requests for devices registered with a port, so that
// http://moonraker.k1c.home.arpa reaches the device's address on that port, and TLS
// connections for HTTPS services by their server name (SNI), so https://NAME needs no port.
package proxy

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"

	"github.com/tecnologer/dns-home/internal/arp"
	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

// Proxy picks the device from the request's Host and forwards the request to it.
// HTTPS services are left to TLSProxy, which forwards them without decrypting.
type Proxy struct {
	store *store.Store
	arp   *arp.NeighbourTable
}

func New(db *store.Store, neigh *arp.NeighbourTable) *Proxy {
	return &Proxy{store: db, arp: neigh}
}

func (prx *Proxy) ServeHTTP(writer http.ResponseWriter, req *http.Request) {
	host := req.Host

	hostOnly, _, err := net.SplitHostPort(host)
	if err == nil {
		host = hostOnly
	}

	dev, found := prx.store.Snapshot().Lookup(host)
	if !found || dev.Port == 0 || dev.TLS { // TLS services go through the TLS proxy
		http.Error(writer, i18n.T("dns-home: no device with a port is called ")+host, http.StatusNotFound)
		return
	}

	addr, found := dev.Addr(prx.arp.Lookup)
	if !found {
		http.Error(writer, fmt.Sprintf(i18n.T("dns-home: %s is not on the network right now"), dev.Name), http.StatusBadGateway)
		return
	}

	target := &url.URL{Scheme: "http", Host: netip.AddrPortFrom(addr, dev.Port).String()}

	rev := &httputil.ReverseProxy{
		Rewrite: func(out *httputil.ProxyRequest) {
			out.SetURL(target)
			out.Out.Host = out.In.Host // keep the name the browser used: apps like Moonraker match it against Origin
			out.SetXForwarded()
		},
	}

	rev.ServeHTTP(writer, req)
}
