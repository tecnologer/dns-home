package discover

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
)

const (
	// dhcpAddr is where clients broadcast DHCP requests. Binding it needs CAP_NET_BIND_SERVICE,
	// which the service already has for port 53. We only read: nothing is ever sent.
	// ponytail: no flag; add --dhcp-addr if a DHCP server on this machine needs the port.
	dhcpAddr = ":67"

	maxDHCPPacket   = 1500
	bootRequest     = 1
	ethernetHW      = 1
	ethernetHWLen   = 6
	chaddrOffset    = 28
	cookieOffset    = 236
	optionsOffset   = 240
	optPad          = 0
	optHostname     = 12
	optMessageType  = 53
	optEnd          = 255
	msgDiscover     = 1
	msgRequest      = 3
	optHeaderLength = 2
)

// listenDHCP records the hostname (option 12) that devices send when they ask the router for
// an address, until ctx ends. If addr can't be bound, it logs once and DHCP names are off.
func (disc *Discoverer) listenDHCP(ctx context.Context, addr string) {
	conn, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp4", addr)
	if err != nil {
		slog.Warn(i18n.T("discover: not reading DHCP hostnames; discovered devices are named over mDNS only"), "error", err)
		return
	}

	disc.readDHCP(ctx, conn)
}

// readDHCP records the hostnames in the DHCP requests read from conn until ctx ends, then
// closes it.
func (disc *Discoverer) readDHCP(ctx context.Context, conn net.PacketConn) {
	go func() {
		<-ctx.Done()

		_ = conn.Close()
	}()

	buf := make([]byte, maxDHCPPacket)

	for {
		size, _, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn(i18n.T("discover: reading DHCP requests stopped"), "error", err)
			}

			return
		}

		mac, name, found := parseDHCP(buf[:size])
		if found {
			disc.setDHCPName(mac, name, time.Now())
		}
	}
}

// parseDHCP returns the client MAC and hostname of a DHCPDISCOVER or DHCPREQUEST that carries
// a hostname.
func parseDHCP(pkt []byte) (string, string, bool) {
	if len(pkt) < optionsOffset || pkt[0] != bootRequest || pkt[1] != ethernetHW || pkt[2] != ethernetHWLen ||
		!bytes.Equal(pkt[cookieOffset:optionsOffset], []byte{0x63, 0x82, 0x53, 0x63}) {
		return "", "", false
	}

	msgType, name := dhcpOptions(pkt[optionsOffset:])
	if (msgType != msgDiscover && msgType != msgRequest) || name == "" {
		return "", "", false
	}

	mac := net.HardwareAddr(pkt[chaddrOffset : chaddrOffset+ethernetHWLen])

	return mac.String(), name, true
}

// dhcpOptions returns the message type and hostname options; a malformed option ends the walk.
func dhcpOptions(opts []byte) (byte, string) {
	var (
		msgType byte
		name    string
	)

	for len(opts) > 0 && opts[0] != optEnd {
		if opts[0] == optPad {
			opts = opts[1:]

			continue
		}

		if len(opts) < optHeaderLength || int(opts[1]) > len(opts)-optHeaderLength {
			break
		}

		code, value := opts[0], opts[optHeaderLength:optHeaderLength+int(opts[1])]
		opts = opts[optHeaderLength+len(value):]

		switch {
		case code == optMessageType && len(value) == 1:
			msgType = value[0]
		case code == optHostname:
			name = string(bytes.TrimRight(value, "\x00"))
		}
	}

	return msgType, name
}
