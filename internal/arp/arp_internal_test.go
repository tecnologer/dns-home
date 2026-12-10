package arp

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const arpFixture = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.20     0x1         0x2         AA:BB:CC:DD:EE:FF     *        eth0
192.168.1.21     0x1         0x0         00:00:00:00:00:00     *        eth0
192.168.1.22     0x1         0x0         11:22:33:44:55:66     *        eth0
192.168.1.23     0x1         0x2         11:22:33:44:55:77     *        wlan0
garbage line
`

func TestParseARP(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  map[string]netip.Addr
	}{
		{
			name:  "complete_entries_only",
			input: arpFixture,
			want: map[string]netip.Addr{
				"aa:bb:cc:dd:ee:ff": netip.MustParseAddr("192.168.1.20"),
				"11:22:33:44:55:77": netip.MustParseAddr("192.168.1.23"),
			},
		},
		{
			name:  "header_only",
			input: "IP address       HW type     Flags       HW address            Mask     Device\n",
			want:  map[string]netip.Addr{},
		},
		{
			name:  "empty_input",
			input: "",
			want:  map[string]netip.Addr{},
		},
		{
			name:  "invalid_ip_and_mac",
			input: "header\nnot-an-ip 0x1 0x2 aa:bb:cc:dd:ee:ff * eth0\n192.168.1.9 0x1 0x2 not-a-mac * eth0\n",
			want:  map[string]netip.Addr{},
		},
		{
			name:  "only_the_needed_fields",
			input: "header\n192.168.1.30 0x1 0x2 aa:bb:cc:dd:ee:01\n192.168.1.31 0x1 0x2\n",
			want:  map[string]netip.Addr{"aa:bb:cc:dd:ee:01": netip.MustParseAddr("192.168.1.30")},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, parseARP(strings.NewReader(test.input)))
		})
	}
}

func TestParseArpCmd(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  map[string]netip.Addr
	}{
		{
			name: "macos",
			input: `? (192.168.1.1) at 0:11:2:aa:bb:cc on en0 ifscope [ethernet]
? (192.168.1.9) at (incomplete) on en0 ifscope [ethernet]
? (192.168.1.255) at ff:ff:ff:ff:ff:ff on en0 ifscope [ethernet]
`,
			want: map[string]netip.Addr{"00:11:02:aa:bb:cc": netip.MustParseAddr("192.168.1.1")},
		},
		{
			name: "windows",
			input: `
Interface: 192.168.1.5 --- 0x7
  Internet Address      Physical Address      Type
  192.168.1.20          AA-BB-CC-DD-EE-FF     dynamic
  192.168.1.255         ff-ff-ff-ff-ff-ff     static
  192.168.1.30          00-00-00-00-00-00     invalid
`,
			want: map[string]netip.Addr{"aa:bb:cc:dd:ee:ff": netip.MustParseAddr("192.168.1.20")},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, parseArpCmd(strings.NewReader(test.input)))
		})
	}
}

func TestSweepable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		addrs []net.Addr
		want  []netip.Prefix
	}{
		{
			name:  "slash_24_is_masked",
			addrs: []net.Addr{ipNet(t, "192.168.1.20/24")},
			want:  []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")},
		},
		{
			name:  "slash_30_is_the_smallest_swept",
			addrs: []net.Addr{ipNet(t, "10.0.0.5/30"), ipNet(t, "10.0.1.5/31")},
			want:  []netip.Prefix{netip.MustParsePrefix("10.0.0.4/30")},
		},
		{
			name:  "larger_than_slash_24_is_skipped",
			addrs: []net.Addr{ipNet(t, "10.0.0.5/23")},
		},
		{
			name:  "loopback_and_ipv6_are_skipped",
			addrs: []net.Addr{ipNet(t, "127.0.0.1/24"), ipNet(t, "fd00::1/120")},
		},
		{
			name:  "non_network_address_is_skipped",
			addrs: []net.Addr{&net.IPAddr{IP: net.ParseIP("192.168.1.20")}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, sweepable(test.addrs))
		})
	}
}

func TestNeighbourTableLookup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		table     string // "" means no file
		mac       string
		wantAddr  netip.Addr
		wantFound bool
	}{
		{
			name:      "mac_in_table",
			table:     arpFixture,
			mac:       "aa:bb:cc:dd:ee:ff",
			wantAddr:  netip.MustParseAddr("192.168.1.20"),
			wantFound: true,
		},
		{
			name:  "mac_not_in_table",
			table: arpFixture,
			mac:   "11:22:33:44:55:66",
		},
		{
			name: "table_unreadable",
			mac:  "aa:bb:cc:dd:ee:ff",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "arp")
			if test.table != "" {
				require.NoError(t, os.WriteFile(path, []byte(test.table), 0o600))
			}

			addr, found := New(path).Lookup(test.mac)
			assert.Equal(t, test.wantFound, found)
			assert.Equal(t, test.wantAddr, addr)
		})
	}
}

func TestNeighbourTableLookupRefreshesOnMiss(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "arp")
	require.NoError(t, os.WriteFile(path, []byte("header\n"), 0o600))

	table := New(path)
	_, found := table.Lookup("aa:bb:cc:dd:ee:ff")
	require.False(t, found)

	require.NoError(t, os.WriteFile(path, []byte(arpFixture), 0o600))

	_, found = table.Lookup("aa:bb:cc:dd:ee:ff")
	assert.False(t, found, "a miss right after a refresh must not read the table again")

	table.mu.Lock()
	table.refreshed = table.refreshed.Add(-arpMinRefreshGap - 1)
	table.mu.Unlock()

	addr, found := table.Lookup("aa:bb:cc:dd:ee:ff")
	require.True(t, found, "a miss after the refresh gap must read the table again")
	assert.Equal(t, netip.MustParseAddr("192.168.1.20"), addr)
}

func TestSweepTargets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		prefix string
		want   []string
	}{
		{
			name:   "skips_network_and_broadcast",
			prefix: "10.0.0.4/30",
			want:   []string{"10.0.0.5", "10.0.0.6"},
		},
		{
			name:   "slash_29",
			prefix: "10.0.0.8/29",
			want:   []string{"10.0.0.9", "10.0.0.10", "10.0.0.11", "10.0.0.12", "10.0.0.13", "10.0.0.14"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var got []string
			for addr := range sweepTargets(netip.MustParsePrefix(test.prefix)) {
				got = append(got, addr.String())
			}

			assert.Equal(t, test.want, got)
		})
	}
}

func TestNeighbourTableRunLoadsTableUntilCancelled(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "arp")
	require.NoError(t, os.WriteFile(path, []byte(arpFixture), 0o600))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	table := New(path)
	table.Run(ctx) // must return: ctx is already done

	table.mu.RLock()
	defer table.mu.RUnlock()

	assert.Equal(t, netip.MustParseAddr("192.168.1.20"), table.table["aa:bb:cc:dd:ee:ff"])
}

func TestNeighbourTableRescan(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "arp")
	require.NoError(t, os.WriteFile(path, []byte(arpFixture), 0o600))

	ctx, cancel := context.WithCancel(t.Context())
	cancel() // skips the sweep and the wait, so only the reread is left

	table := New(path)
	table.Rescan(ctx)

	table.mu.RLock()
	defer table.mu.RUnlock()

	assert.Equal(t, netip.MustParseAddr("192.168.1.20"), table.table["aa:bb:cc:dd:ee:ff"])
}

func TestNeighboursIsACopy(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "arp")
	require.NoError(t, os.WriteFile(path, []byte(arpFixture), 0o600))

	table := New(path)
	table.refresh(t.Context())

	neighbours := table.Neighbours()
	assert.Len(t, neighbours, 2)

	delete(neighbours, "aa:bb:cc:dd:ee:ff")

	_, found := table.Lookup("aa:bb:cc:dd:ee:ff")
	assert.True(t, found)
}

func ipNet(t *testing.T, cidr string) *net.IPNet {
	t.Helper()

	ip, ipNet, err := net.ParseCIDR(cidr)
	require.NoError(t, err)

	ipNet.IP = ip

	return ipNet
}
