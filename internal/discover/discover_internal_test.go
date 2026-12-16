package discover

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	pixelMAC  = "72:a8:82:a3:bb:01" // locally administered: a private Wi-Fi address
	vendorMAC = "00:11:22:33:44:55"
)

func TestParseDHCP(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		pkt      []byte
		wantMAC  string
		wantName string
		wantOK   bool
	}{
		{
			name:     "request_with_hostname",
			pkt:      dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro"),
			wantMAC:  pixelMAC,
			wantName: "Pixel-8-Pro",
			wantOK:   true,
		},
		{
			name: "no_hostname",
			pkt:  dhcpPacket(t, bootRequest, msgRequest, ""),
		},
		{
			name: "server_reply",
			pkt:  dhcpPacket(t, 2, msgRequest, "Pixel-8-Pro"),
		},
		{
			name: "truncated_header",
			pkt:  dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro")[:100],
		},
		{
			name: "option_overruns_packet",
			pkt:  dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro")[:optionsOffset+5],
		},
		{
			name: "not_ethernet",
			pkt:  withByte(t, dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro"), 1, 6),
		},
		{
			name: "not_a_6_byte_mac",
			pkt:  withByte(t, dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro"), 2, 8),
		},
		{
			name: "bad_magic_cookie",
			pkt:  withByte(t, dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro"), cookieOffset, 0),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			mac, name, found := parseDHCP(test.pkt)
			assert.Equal(t, test.wantOK, found)
			assert.Equal(t, test.wantMAC, mac)
			assert.Equal(t, test.wantName, name)
		})
	}
}

func TestParseDHCPOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		pkt      []byte
		wantName string
		wantOK   bool
	}{
		{
			name:     "discover_message",
			pkt:      dhcpPacket(t, bootRequest, msgDiscover, "esp-plug"),
			wantName: "esp-plug",
			wantOK:   true,
		},
		{
			name: "release_message",
			pkt:  dhcpPacket(t, bootRequest, 7, "Pixel-8-Pro"),
		},
		{
			name:     "pads_and_other_options",
			pkt:      dhcpWithOptions(t, optPad, optMessageType, 1, msgRequest, optPad, 1, 4, 255, 255, 255, 0, optHostname, 2, 'p', 'x', optEnd),
			wantName: "px",
			wantOK:   true,
		},
		{
			name:     "no_end_marker",
			pkt:      dhcpWithOptions(t, optMessageType, 1, msgRequest, optHostname, 2, 'p', 'x'),
			wantName: "px",
			wantOK:   true,
		},
		{
			name: "hostname_cut_short",
			pkt:  dhcpWithOptions(t, optMessageType, 1, msgRequest, optHostname, 3, 'p'),
		},
		{
			name: "hostname_after_end_marker",
			pkt:  dhcpWithOptions(t, optMessageType, 1, msgRequest, optEnd, optHostname, 2, 'p', 'x'),
		},
		{
			name:     "one_byte_option_after_type",
			pkt:      dhcpWithOptions(t, optMessageType, 1, msgRequest, optHostname, 2, 'p', 'x', 57, 1, 9, optEnd),
			wantName: "px",
			wantOK:   true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, name, found := parseDHCP(test.pkt)
			assert.Equal(t, test.wantOK, found)
			assert.Equal(t, test.wantName, name)
		})
	}
}

func TestPending(t *testing.T) {
	t.Parallel()

	hosts := []Host{
		{MAC: "aa:aa:aa:aa:aa:01", Addr: netip.MustParseAddr("192.168.0.10")},
		{MAC: "aa:aa:aa:aa:aa:02", Addr: netip.MustParseAddr("192.168.0.11")},
		{MAC: "aa:aa:aa:aa:aa:03", Addr: netip.MustParseAddr("192.168.0.12")},
		{MAC: "aa:aa:aa:aa:aa:04", Addr: netip.MustParseAddr("192.168.0.13")},
	}
	state := store.State{
		Devices: []store.Device{
			{Name: "by-mac", MAC: "aa:aa:aa:aa:aa:01"},
			{Name: "by-ip", IP: "192.168.0.11"},
		},
		Ignored: []string{"aa:aa:aa:aa:aa:03"},
	}

	shown, ignored := Pending(hosts, state)
	assert.Equal(t, []Host{hosts[3]}, shown)
	assert.Equal(t, []Host{hosts[2]}, ignored)
}

func TestForget(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, nil)
	now := time.Now()
	neighbours := map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}
	disc.merge(now, neighbours, netip.Prefix{})
	disc.setDHCPName(pixelMAC, "Pixel", now)
	disc.setMDNSName(disc.Hosts()[0], "Phone", now)
	disc.merge(now, nil, netip.Prefix{})
	disc.Forget(pixelMAC)
	disc.Forget(pixelMAC)
	assert.Empty(t, disc.RecentHosts())

	disc.merge(now, neighbours, netip.Prefix{})
	require.Len(t, disc.Hosts(), 1)
	assert.Empty(t, disc.Hosts()[0].Name)
}

func TestMergeDHCPBeforeDiscovery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		age  time.Duration
		want string
	}{
		{name: "at_limit", age: forgetAfter, want: "Pixel"},
		{name: "expired", age: forgetAfter + time.Second},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			disc := newTestDiscoverer(t, nil)
			now := time.Now()
			disc.setDHCPName(pixelMAC, "Pixel", now.Add(-test.age))
			disc.merge(now, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}, netip.Prefix{})
			require.Len(t, disc.Hosts(), 1)
			assert.Equal(t, test.want, disc.Hosts()[0].Name)
		})
	}
}

func TestScanDisconnectDuringLookup(t *testing.T) {
	t.Parallel()

	neighbours := map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}
	disc := newTestDiscoverer(t, neighbours)
	disc.lookupName = func(ctx context.Context, _ netip.Addr) string {
		delete(neighbours, pixelMAC)
		disc.Refresh(ctx)

		return "late"
	}

	disc.Scan(t.Context())
	require.Len(t, disc.RecentHosts(), 1)
	assert.Empty(t, disc.RecentHosts()[0].Name)
}

func TestRefreshExpiredName(t *testing.T) {
	t.Parallel()

	neighbours := map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}
	disc := newTestDiscoverer(t, neighbours)
	seen := time.Now().Add(-forgetAfter - time.Minute)
	disc.merge(seen, neighbours, netip.Prefix{})
	disc.setDHCPName(pixelMAC, "old", seen)
	disc.merge(seen.Add(time.Second), nil, netip.Prefix{})

	disc.Refresh(t.Context())
	require.Len(t, disc.Hosts(), 1)
	assert.Empty(t, disc.Hosts()[0].Name)
}

func TestRefresh(t *testing.T) {
	t.Parallel()

	neighbours := map[string]netip.Addr{
		vendorMAC: netip.MustParseAddr("192.168.0.20"),
		pixelMAC:  netip.MustParseAddr("192.168.0.152"),
	}
	disc := newTestDiscoverer(t, neighbours)

	disc.Refresh(t.Context())
	assert.Equal(t, []Host{
		{MAC: vendorMAC, Addr: netip.MustParseAddr("192.168.0.20")},
		{MAC: pixelMAC, Addr: netip.MustParseAddr("192.168.0.152"), Random: true},
	}, disc.Hosts())

	delete(neighbours, vendorMAC)
	disc.Refresh(t.Context())
	require.Len(t, disc.Hosts(), 1)
	assert.Equal(t, pixelMAC, disc.Hosts()[0].MAC)

	disc.merge(time.Now().Add(forgetAfter+time.Minute), nil, netip.Prefix{})
	assert.Empty(t, disc.RecentHosts(), "nothing was seen for a day")
}

func TestScanReconnect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		dhcp bool
		addr string
	}{
		{name: "mdns_same_ip", addr: "192.168.0.152"},
		{name: "mdns_new_ip", addr: "192.168.0.153"},
		{name: "dhcp_new_ip", dhcp: true, addr: "192.168.0.153"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			neighbours := map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}
			disc := newTestDiscoverer(t, neighbours)

			if test.dhcp {
				disc.setDHCPName(pixelMAC, "Pixel", time.Now())
			}

			disc.lookupName = func(context.Context, netip.Addr) string {
				if test.dhcp {
					return ""
				}

				return "Pixel"
			}
			disc.Scan(t.Context())
			delete(neighbours, pixelMAC)
			disc.Scan(t.Context())
			assert.Empty(t, disc.Hosts())

			disc.lookupName = func(context.Context, netip.Addr) string { return "" }
			neighbours[pixelMAC] = netip.MustParseAddr(test.addr)

			disc.Scan(t.Context())
			require.Len(t, disc.Hosts(), 1)
			assert.Equal(t, "Pixel", disc.Hosts()[0].Name)

			delete(neighbours, pixelMAC)
			disc.Refresh(t.Context())
			disc.merge(time.Now().Add(forgetAfter+time.Minute), nil, netip.Prefix{})

			neighbours[pixelMAC] = netip.MustParseAddr(test.addr)

			disc.Scan(t.Context())
			require.Len(t, disc.Hosts(), 1)
			assert.Empty(t, disc.Hosts()[0].Name)
		})
	}
}

func TestMergeKeepsOnlyTheLAN(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, nil)
	disc.merge(time.Now(), map[string]netip.Addr{
		vendorMAC: netip.MustParseAddr("192.168.0.20"),
		pixelMAC:  netip.MustParseAddr("172.17.0.2"), // a Docker bridge neighbour
	}, netip.MustParsePrefix("192.168.0.0/24"))

	hosts := disc.Hosts()
	require.Len(t, hosts, 1)
	assert.Equal(t, vendorMAC, hosts[0].MAC)
}

func TestNameMissing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		mdns     string
		dhcp     string
		wantName string
	}{
		{
			name:     "mdns_wins_over_dhcp",
			mdns:     "marys-macbook.local.",
			dhcp:     "MacBook",
			wantName: "marys-macbook.local.",
		},
		{
			name:     "dhcp_when_mdns_is_silent",
			dhcp:     "Pixel-8-Pro",
			wantName: "Pixel-8-Pro",
		},
		{
			name: "unnamed",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})
			disc.lookupName = func(context.Context, netip.Addr) string { return test.mdns }

			if test.dhcp != "" {
				disc.setDHCPName(pixelMAC, test.dhcp, time.Now())
			}

			disc.Refresh(t.Context())
			disc.nameMissing(t.Context(), time.Now())

			hosts := disc.Hosts()
			require.Len(t, hosts, 1)
			assert.Equal(t, test.wantName, hosts[0].Name)
		})
	}
}

func TestNameMissingAsksOnlyWhenNeeded(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{
		pixelMAC:  netip.MustParseAddr("192.168.0.152"),
		vendorMAC: netip.MustParseAddr("192.168.0.20"),
	})

	err := disc.states.Update(func(state *store.State) error {
		state.Ignored = append(state.Ignored, vendorMAC)
		return nil
	})
	require.NoError(t, err)

	asked := 0
	disc.lookupName = func(context.Context, netip.Addr) string {
		asked++
		return ""
	}

	now := time.Now()

	disc.Refresh(t.Context())
	disc.nameMissing(t.Context(), now)
	assert.Equal(t, 1, asked, "ignored devices aren't asked")

	disc.nameMissing(t.Context(), now.Add(time.Minute))
	assert.Equal(t, 1, asked, "a silent device isn't asked again right away")

	disc.nameMissing(t.Context(), now.Add(renameAfter+time.Minute))
	assert.Equal(t, 2, asked, "it is asked again after an hour")
}

func TestNewAddressAsksAgain(t *testing.T) {
	t.Parallel()

	neighbours := map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}
	disc := newTestDiscoverer(t, neighbours)
	disc.lookupName = func(_ context.Context, addr netip.Addr) string { return "at-" + addr.String() }

	disc.Refresh(t.Context())
	disc.nameMissing(t.Context(), time.Now())
	assert.Equal(t, "at-192.168.0.152", disc.Hosts()[0].Name)

	neighbours[pixelMAC] = netip.MustParseAddr("192.168.0.153")

	disc.Refresh(t.Context())
	assert.Equal(t, "at-192.168.0.152", disc.Hosts()[0].Name)

	disc.nameMissing(t.Context(), time.Now())
	assert.Equal(t, "at-192.168.0.153", disc.Hosts()[0].Name)
}

func TestNameForAMovedDeviceIsDropped(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})
	disc.lookupName = func(context.Context, netip.Addr) string {
		disc.merge(time.Now(), map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.153")}, netip.Prefix{})
		return "old-name"
	}

	disc.Refresh(t.Context())
	disc.nameMissing(t.Context(), time.Now())
	assert.Empty(t, disc.Hosts()[0].Name)
}

func TestMergeExpiry(t *testing.T) {
	t.Parallel()

	seen := time.Now()
	disc := newTestDiscoverer(t, nil)
	disc.merge(seen, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}, netip.Prefix{})
	disc.setDHCPName(pixelMAC, "Pixel-8-Pro", seen)

	disc.merge(seen.Add(forgetAfter), nil, netip.Prefix{})
	require.Len(t, disc.RecentHosts(), 1, "kept for exactly a day")
	assert.Equal(t, "Pixel-8-Pro", disc.RecentHosts()[0].Name)

	disc.merge(seen.Add(forgetAfter), map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")}, netip.Prefix{})
	disc.merge(seen.Add(forgetAfter+time.Second), nil, netip.Prefix{})
	require.Len(t, disc.RecentHosts(), 1, "still remembered")
	assert.Equal(t, "Pixel-8-Pro", disc.RecentHosts()[0].Name)
}

func TestAsksAgainOnlyAfterAnHour(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})

	asked := 0
	disc.lookupName = func(context.Context, netip.Addr) string {
		asked++
		return ""
	}

	now := time.Now()

	disc.Refresh(t.Context())
	disc.nameMissing(t.Context(), now)
	disc.nameMissing(t.Context(), now.Add(renameAfter))
	assert.Equal(t, 1, asked, "not at exactly an hour")
}

func TestInterfacePrefixes(t *testing.T) {
	t.Parallel()

	prefixes := interfacePrefixes()
	assert.Contains(t, prefixes, netip.MustParsePrefix("127.0.0.1/8"))

	for _, prefix := range prefixes {
		assert.True(t, prefix.Addr().Is4(), prefix.String())
	}
}

func TestLANPrefix(t *testing.T) {
	t.Parallel()

	prefixes := []netip.Prefix{
		netip.MustParsePrefix("172.17.0.1/16"),
		netip.MustParsePrefix("192.168.0.5/24"),
	}

	tests := []struct {
		name  string
		lanIP string
		want  netip.Prefix
	}{
		{
			name:  "found",
			lanIP: "192.168.0.5",
			want:  netip.MustParsePrefix("192.168.0.0/24"),
		},
		{
			name:  "not_an_interface",
			lanIP: "10.0.0.1",
		},
		{
			name:  "not_an_ip",
			lanIP: "localhost",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, lanPrefix(test.lanIP, prefixes))
		})
	}
}

func TestIsRandom(t *testing.T) {
	t.Parallel()

	assert.True(t, isRandom(pixelMAC))
	assert.False(t, isRandom(vendorMAC))
	assert.False(t, isRandom("not a mac"))
}

func TestRun(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})
	disc.dhcpAddr = "127.0.0.1:0"
	disc.lookupName = func(context.Context, netip.Addr) string { return "pixel.local." }

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		disc.Run(ctx)
		close(done)
	}()

	assert.Eventually(t, func() bool {
		hosts := disc.Hosts()
		return len(hosts) == 1 && hosts[0].Name == "pixel.local."
	}, time.Second, 10*time.Millisecond, "the first refresh lists and names the device")

	cancel()
	<-done
}

func TestScan(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})
	disc.lookupName = func(context.Context, netip.Addr) string { return "pixel.local." }

	disc.Scan(t.Context())

	hosts := disc.Hosts()
	require.Len(t, hosts, 1)
	assert.Equal(t, "pixel.local.", hosts[0].Name, "listed and named before it returns")
}

func TestReadDHCP(t *testing.T) {
	t.Parallel()

	disc := newTestDiscoverer(t, map[string]netip.Addr{pixelMAC: netip.MustParseAddr("192.168.0.152")})
	disc.Refresh(t.Context())

	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		disc.readDHCP(ctx, conn)
		close(done)
	}()

	sendUDP(t, conn.LocalAddr().String(), []byte("not dhcp"))
	sendUDP(t, conn.LocalAddr().String(), dhcpPacket(t, bootRequest, msgRequest, "Pixel-8-Pro"))

	assert.Eventually(t, func() bool { return disc.Hosts()[0].Name == "Pixel-8-Pro" }, time.Second, 10*time.Millisecond)

	cancel()
	<-done
}

func TestListenDHCPPortTaken(t *testing.T) {
	t.Parallel()

	taken, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = taken.Close() })

	disc := newTestDiscoverer(t, nil)
	disc.listenDHCP(t.Context(), taken.LocalAddr().String()) // returns instead of blocking
}

func TestAskName(t *testing.T) {
	t.Parallel()

	device := netip.MustParseAddr("192.168.0.152")

	tests := []struct {
		name    string
		answer  string // PTR target; "" answers with no records
		running bool
		want    string
	}{
		{
			name:    "answers_with_its_name",
			answer:  "marys-macbook.local.",
			running: true,
			want:    "marys-macbook.local.",
		},
		{
			name:    "answers_without_a_name",
			running: true,
		},
		{
			name: "nothing_listening",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := startMDNS(t, device, test.answer)
			if !test.running {
				server = closedUDPPort(t)
			}

			assert.Equal(t, test.want, askName(t.Context(), server, device))
		})
	}
}

// newTestDiscoverer returns a Discoverer over neighbours (read on every Refresh) with no LAN
// filter and no real mDNS.
func newTestDiscoverer(t *testing.T, neighbours map[string]netip.Addr) *Discoverer {
	t.Helper()

	states, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	disc := New(states, func() map[string]netip.Addr { return neighbours }, func(context.Context) string { return "" })
	disc.lookupName = func(context.Context, netip.Addr) string { return "" }

	return disc
}

// dhcpPacket builds a DHCP message from pixelMAC with the given BOOTP op, message type and
// hostname (none when empty), shaped like a Pixel's DHCPREQUEST.
func dhcpPacket(t *testing.T, op, msgType byte, hostname string) []byte {
	t.Helper()

	header := make([]byte, optionsOffset)
	header[0], header[1], header[2] = op, ethernetHW, ethernetHWLen
	copy(header[chaddrOffset:], []byte{0x72, 0xa8, 0x82, 0xa3, 0xbb, 0x01})
	copy(header[cookieOffset:], []byte{0x63, 0x82, 0x53, 0x63})

	opts := []byte{optMessageType, 1, msgType, 60, 15}
	opts = append(opts, "android-dhcp-17"...)

	if hostname != "" {
		opts = append(opts, optHostname, byte(len(hostname))) //nolint:gosec // test hostnames are short
		opts = append(opts, hostname...)
	}

	return slices.Concat(header, opts, []byte{optEnd})
}

// dhcpWithOptions builds a DHCP request from pixelMAC carrying exactly opts.
func dhcpWithOptions(t *testing.T, opts ...byte) []byte {
	t.Helper()

	header := dhcpPacket(t, bootRequest, msgRequest, "")[:optionsOffset]

	return slices.Concat(header, opts)
}

// withByte returns a copy of pkt with the byte at idx set to value.
func withByte(t *testing.T, pkt []byte, idx int, value byte) []byte {
	t.Helper()

	changed := slices.Clone(pkt)
	changed[idx] = value

	return changed
}

// startMDNS answers PTR queries for device with answer ("": no records) on a free local port.
func startMDNS(t *testing.T, device netip.Addr, answer string) netip.AddrPort {
	t.Helper()

	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)

	rev, err := dns.ReverseAddr(device.String())
	require.NoError(t, err)

	started := make(chan struct{})
	srv := &dns.Server{
		PacketConn:        conn,
		NotifyStartedFunc: func() { close(started) },
		Handler: dns.HandlerFunc(func(writer dns.ResponseWriter, req *dns.Msg) {
			resp := new(dns.Msg)
			resp.SetReply(req)

			if answer != "" && req.Question[0].Name == rev {
				resp.Answer = append(resp.Answer, &dns.PTR{
					Hdr: dns.RR_Header{Name: rev, Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: 120},
					Ptr: answer,
				})
			}

			_ = writer.WriteMsg(resp)
		}),
	}

	go func() { _ = srv.ActivateAndServe() }()

	t.Cleanup(func() { _ = srv.Shutdown() })
	<-started

	return netip.MustParseAddrPort(conn.LocalAddr().String())
}

// closedUDPPort returns a local UDP port nothing listens on.
func closedUDPPort(t *testing.T) netip.AddrPort {
	t.Helper()

	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)

	addr := netip.MustParseAddrPort(conn.LocalAddr().String())
	require.NoError(t, conn.Close())

	return addr
}

func sendUDP(t *testing.T, addr string, payload []byte) {
	t.Helper()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "udp4", addr)
	require.NoError(t, err)

	defer func() { _ = conn.Close() }()

	_, err = conn.Write(payload)
	require.NoError(t, err)
}
