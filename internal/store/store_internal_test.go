package store

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewDevice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		devName string
		target  string
		want    Device
	}{
		{
			name:    "ipv4",
			devName: "nas",
			target:  "192.168.1.10",
			want:    Device{Name: "nas", IP: "192.168.1.10"},
		},
		{
			name:    "ipv6",
			devName: "nas",
			target:  "fd00::1",
			want:    Device{Name: "nas", IP: "fd00::1"},
		},
		{
			name:    "ipv4_mapped_ipv6",
			devName: "nas",
			target:  "::ffff:192.168.1.10",
			want:    Device{Name: "nas", IP: "192.168.1.10"},
		},
		{
			name:    "mac_normalised",
			devName: " Laptop ",
			target:  "AA-BB-CC-DD-EE-FF",
			want:    Device{Name: "laptop", MAC: "aa:bb:cc:dd:ee:ff"},
		},
		{
			name:    "dotted_name",
			devName: "Moonraker.K1C.",
			target:  "aa:bb:cc:dd:ee:ff",
			want:    Device{Name: "moonraker.k1c", MAC: "aa:bb:cc:dd:ee:ff"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := NewDevice(test.devName, test.target, "")
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestNewDeviceNameLength(t *testing.T) {
	t.Parallel()

	label := strings.Repeat("a", 63)
	longest := label + "." + label + "." + label + ".abcdefgh"
	require.Len(t, longest, maxNameLen)

	_, err := NewDevice(longest, "192.168.1.10", "")
	require.NoError(t, err, "a name of exactly maxNameLen is allowed")

	_, err = NewDevice(longest+"i", "192.168.1.10", "")
	require.EqualError(t, err, errName.Error())
}

func TestNewDeviceRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		devName string
		target  string
		wantErr string
	}{
		{
			name:    "invalid_name",
			devName: "-bad",
			target:  "192.168.1.10",
			wantErr: errName.Error(),
		},
		{
			name:    "empty_name_part",
			devName: "moonraker..k1c",
			target:  "192.168.1.10",
			wantErr: errName.Error(),
		},
		{
			name:    "long_mac",
			devName: "nas",
			target:  "00:00:5e:00:53:01:02:03",
			wantErr: "MAC address must have 6 bytes, like aa:bb:cc:dd:ee:ff",
		},
		{
			name:    "invalid_target",
			devName: "nas",
			target:  "not-an-address",
			wantErr: "target must be an IP address or a MAC address",
		},
		{
			name:    "ip_with_zone",
			devName: "nas",
			target:  "fe80::1%eth0",
			wantErr: "target must be an IP address or a MAC address",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewDevice(test.devName, test.target, "")
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestParsePort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    uint16
		wantErr bool
	}{
		{
			name:    "empty",
			raw:     "",
			wantErr: true,
		},
		{
			name: "valid",
			raw:  "7125",
			want: 7125,
		},
		{
			name:    "zero",
			raw:     "0",
			wantErr: true,
		},
		{
			name:    "out_of_range",
			raw:     "70000",
			wantErr: true,
		},
		{
			name:    "not_a_number",
			raw:     "http",
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := parsePort(test.raw)
			if test.wantErr {
				require.EqualError(t, err, "port must be a number from 1 to 65535")
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestStateLookup(t *testing.T) {
	t.Parallel()

	state := State{
		Domain: "home.arpa",
		Devices: []Device{
			{
				Name: "k1c",
				IP:   "192.168.1.40",
			},
			{
				Name: "moonraker.k1c",
				IP:   "192.168.1.40",
				Port: 7125,
			},
		},
	}

	tests := []struct {
		name     string
		host     string
		wantName string
		wantOK   bool
	}{
		{
			name:     "full_name",
			host:     "k1c.home.arpa",
			wantName: "k1c",
			wantOK:   true,
		},
		{
			name:     "dotted_name_with_domain_and_dot",
			host:     "Moonraker.K1C.home.arpa.",
			wantName: "moonraker.k1c",
			wantOK:   true,
		},
		{
			name:     "dotted_name_alone",
			host:     "moonraker.k1c",
			wantName: "moonraker.k1c",
			wantOK:   true,
		},
		{
			name: "unknown",
			host: "printer.home.arpa",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dev, found := state.Lookup(test.host)
			require.Equal(t, test.wantOK, found)
			assert.Equal(t, test.wantName, dev.Name)
		})
	}
}

func TestStateLookupService(t *testing.T) {
	t.Parallel()

	state := serviceState()

	tests := []struct {
		name   string
		host   string
		want   Device
		wantOK bool
	}{
		{
			name:   "service_with_domain_and_dot",
			host:   "Fluidd.K1C.home.arpa.",
			want:   Device{Name: "fluidd.k1c", MAC: "aa:bb:cc:dd:ee:ff", Port: 4408, Icon: "printer"},
			wantOK: true,
		},
		{
			name:   "direct_service_resolves_to_the_device",
			host:   "ssh.k1c.home.arpa",
			want:   Device{Name: "ssh.k1c", MAC: "aa:bb:cc:dd:ee:ff", Icon: "printer"},
			wantOK: true,
		},
		{
			name:   "https_service_goes_through_the_tls_proxy",
			host:   "web.k1c.home.arpa",
			want:   Device{Name: "web.k1c", MAC: "aa:bb:cc:dd:ee:ff", Port: 8443, TLS: true, Icon: "printer"},
			wantOK: true,
		},
		{
			name:   "other_service_resolves_to_the_device",
			host:   "misc.k1c.home.arpa",
			want:   Device{Name: "misc.k1c", MAC: "aa:bb:cc:dd:ee:ff", Icon: "printer"},
			wantOK: true,
		},
		{
			name: "unknown_service",
			host: "mainsail.k1c.home.arpa",
		},
		{
			name: "unknown_device",
			host: "fluidd.k2.home.arpa",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dev, found := state.Lookup(test.host)
			require.Equal(t, test.wantOK, found)
			assert.Equal(t, test.want, dev)
		})
	}
}

func TestParseServices(t *testing.T) {
	t.Parallel()

	got, err := parseServices("Moonraker 7125\r\n\n  fluidd:4408 http\n sftp 22 SFTP\n cam 554 rtsp\n old 23 Direct\n", "k1c")
	require.NoError(t, err)
	assert.Equal(t, []Service{
		{Name: "moonraker", Port: 7125},
		{Name: "fluidd", Port: 4408},
		{Name: "sftp", Port: 22, Protocol: "sftp"},
		{Name: "cam", Port: 554, Protocol: "rtsp"},
		{Name: "old", Port: 23, Protocol: ProtoOther},
	}, got)
}

func TestServiceUnmarshalJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want Service
	}{
		{
			name: "legacy_direct_is_other",
			raw:  `{"name":"ssh","port":22,"direct":true}`,
			want: Service{Name: "ssh", Port: 22, Protocol: ProtoOther},
		},
		{
			name: "protocol",
			raw:  `{"name":"ssh","port":22,"protocol":"ssh"}`,
			want: Service{Name: "ssh", Port: 22, Protocol: "ssh"},
		},
		{
			name: "http_by_default",
			raw:  `{"name":"fluidd","port":4408}`,
			want: Service{Name: "fluidd", Port: 4408},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var got Service
			require.NoError(t, json.Unmarshal([]byte(test.raw), &got))
			assert.Equal(t, test.want, got)
		})
	}
}

func TestProtocolLabel(t *testing.T) {
	t.Parallel()

	labels := make([]string, 0, len(Protocols()))
	for _, proto := range Protocols() {
		labels = append(labels, proto.Label())
	}

	// HTTP is the default, so it comes first; Other catches the rest, so it comes last.
	assert.Equal(t, []string{
		"HTTP", "HTTPS", "SSH", "SFTP", "FTP", "SMB", "RDP", "VNC", "MQTT", "RTSP",
		"MySQL", "PostgreSQL", "Redis", "Telnet", "Other",
	}, labels)
	assert.Equal(t, "udp", Protocol("udp").Label(), "an unknown protocol shows as stored")
}

func TestParseServicesNameLength(t *testing.T) {
	t.Parallel()

	devName := strings.Repeat("a", maxNameLen-len("moonraker1."))

	got, err := parseServices("moonraker1 7125", devName)
	require.NoError(t, err, "moonraker1.<device> is exactly maxNameLen long")
	assert.Equal(t, []Service{{Name: "moonraker1", Port: 7125}}, got)

	_, err = parseServices("moonraker12 7125", devName)
	require.EqualError(t, err, `service name "moonraker12" must be letters, digits or hyphens`)
}

func TestParseServicesRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{
			name:    "without_port",
			raw:     "moonraker",
			wantErr: `service "moonraker" must be NAME PORT [PROTOCOL], like moonraker 7125`,
		},
		{
			name:    "unknown_protocol",
			raw:     "moonraker 7125 udp",
			wantErr: `service moonraker: unknown protocol "udp"`,
		},
		{
			name:    "too_many_fields",
			raw:     "moonraker 7125 http extra",
			wantErr: `service "moonraker 7125 http extra" must be NAME PORT [PROTOCOL], like moonraker 7125`,
		},
		{
			name:    "invalid_name",
			raw:     "moon.raker 7125",
			wantErr: `service name "moon.raker" must be letters, digits or hyphens`,
		},
		{
			name:    "invalid_port",
			raw:     "moonraker 0",
			wantErr: "service moonraker: port must be a number from 1 to 65535",
		},
		{
			name:    "listed_twice",
			raw:     "moonraker 7125\nMoonraker 7126",
			wantErr: `service "moonraker" is listed twice`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseServices(test.raw, "k1c")
			require.EqualError(t, err, test.wantErr)
		})
	}
}

func TestNormalizeDomain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    string
		wantErr string
	}{
		{
			name:  "default",
			input: "home.arpa",
			want:  "home.arpa",
		},
		{
			name:  "trims_dots_and_case",
			input: " .Home.LAN. ",
			want:  "home.lan",
		},
		{
			name:    "empty",
			input:   "  ",
			wantErr: "domain is required",
		},
		{
			name:    "invalid_label",
			input:   "home..arpa",
			wantErr: `invalid domain label ""`,
		},
		{
			name:    "underscore",
			input:   "my_home",
			wantErr: `invalid domain label "my_home"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := NormalizeDomain(test.input)
			if test.wantErr != "" {
				require.EqualError(t, err, test.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestNormalizeUpstreams(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr string
	}{
		{
			name:  "default_port_added",
			input: "1.1.1.1, 8.8.8.8",
			want:  []string{"1.1.1.1:53", "8.8.8.8:53"},
		},
		{
			name:  "custom_port",
			input: "192.168.1.1:5353",
			want:  []string{"192.168.1.1:5353"},
		},
		{
			name:  "ipv6",
			input: "2606:4700:4700::1111 [2001:4860:4860::8888]:53",
			want:  []string{"[2606:4700:4700::1111]:53", "[2001:4860:4860::8888]:53"},
		},
		{
			name:    "empty",
			input:   " , ",
			wantErr: "at least one upstream server is required",
		},
		{
			name:  "four_is_the_most",
			input: "1.1.1.1 1.0.0.1 8.8.8.8 8.8.4.4",
			want:  []string{"1.1.1.1:53", "1.0.0.1:53", "8.8.8.8:53", "8.8.4.4:53"},
		},
		{
			name:    "too_many",
			input:   "1.1.1.1 1.0.0.1 8.8.8.8 8.8.4.4 9.9.9.9",
			wantErr: "use at most 4 upstream servers, got 5",
		},
		{
			name:    "hostname",
			input:   "dns.google",
			wantErr: `upstream "dns.google" must be an IP address with optional :port`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := NormalizeUpstreams(test.input)
			if test.wantErr != "" {
				require.EqualError(t, err, test.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestStoreUpdate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store := testStore(t, dir)

	require.NoError(t, store.Update(func(state *State) error {
		state.Devices = append(state.Devices, Device{Name: "nas", IP: "192.168.1.10"})
		return nil
	}))

	require.EqualError(t, store.Update(func(state *State) error {
		state.Devices = nil
		return os.ErrInvalid
	}), os.ErrInvalid.Error())

	assert.Len(t, store.Snapshot().Devices, 1, "failed update must not change state")

	info, err := os.Stat(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	reopened := testStore(t, dir)
	assert.Equal(t, store.Snapshot(), reopened.Snapshot(), "state must survive a restart")
}

func TestDeviceTLSIsNotSaved(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store := testStore(t, dir)

	require.NoError(t, store.Update(func(state *State) error {
		state.Devices = append(state.Devices, Device{
			Name: "nas",
			IP:   "192.168.1.10",
			Port: 8443,
			TLS:  true,
		})

		return nil
	}))

	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	assert.NotContains(t, strings.ToLower(string(data)), "tls")
}

func TestDeviceAddr(t *testing.T) {
	t.Parallel()

	online := netip.MustParseAddr("192.168.1.30")
	lookup := func(mac string) (netip.Addr, bool) { return online, mac == "aa:bb:cc:dd:ee:ff" }

	tests := []struct {
		name       string
		dev        Device
		wantTarget string
		wantAddr   netip.Addr
		wantFound  bool
	}{
		{
			name:       "fixed_ip",
			dev:        Device{Name: "nas", IP: "192.168.1.10"},
			wantTarget: "192.168.1.10",
			wantAddr:   netip.MustParseAddr("192.168.1.10"),
			wantFound:  true,
		},
		{
			name:       "mac_online",
			dev:        Device{Name: "tv", MAC: "aa:bb:cc:dd:ee:ff"},
			wantTarget: "aa:bb:cc:dd:ee:ff",
			wantAddr:   online,
			wantFound:  true,
		},
		{
			name:       "mac_offline",
			dev:        Device{Name: "tv", MAC: "11:22:33:44:55:66"},
			wantTarget: "11:22:33:44:55:66",
			wantAddr:   online,
		},
		{
			name: "no_target",
			dev:  Device{Name: "broken"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			addr, found := test.dev.Addr(lookup)
			assert.Equal(t, test.wantFound, found)

			if found {
				assert.Equal(t, test.wantAddr, addr)
			}

			assert.Equal(t, test.wantTarget, test.dev.Target())
		})
	}
}

func TestOpen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		file          string // "" means no state file yet
		wantDomain    string
		wantUpstreams []string
	}{
		{
			name:          "first_start_uses_defaults",
			wantDomain:    "home.arpa",
			wantUpstreams: []string{"9.9.9.9:53", "149.112.112.112:53"},
		},
		{
			name:          "saved_settings_are_kept",
			file:          `{"domain":"lan","upstreams":["9.9.9.9:53"]}`,
			wantDomain:    "lan",
			wantUpstreams: []string{"9.9.9.9:53"},
		},
		{
			name:          "missing_settings_get_defaults",
			file:          `{"devices":[]}`,
			wantDomain:    "home.arpa",
			wantUpstreams: []string{"9.9.9.9:53", "149.112.112.112:53"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if test.file != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "state.json"), []byte(test.file), 0o600))
			}

			state := testStore(t, dir).Snapshot()
			assert.Equal(t, test.wantDomain, state.Domain)
			assert.Equal(t, test.wantUpstreams, state.Upstreams)
		})
	}
}

func TestSetupPendingSurvivesRestart(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"admin":{"password_hash":"x"}}`), 0o600))
	assert.False(t, testStore(t, dir).Snapshot().SetupPending, "an older state file reads as finished")

	setPending := func(pending bool) {
		require.NoError(t, testStore(t, dir).Update(func(state *State) error {
			state.SetupPending = pending
			return nil
		}))
	}

	setPending(true)
	assert.True(t, testStore(t, dir).Snapshot().SetupPending)

	setPending(false)
	assert.False(t, testStore(t, dir).Snapshot().SetupPending)

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(saved), "setup_pending", "finished is the absent field")
}

func TestUpstreamPresets(t *testing.T) {
	t.Parallel()

	presets := UpstreamPresets()

	ids := make([]string, 0, len(presets))
	for _, preset := range presets {
		ids = append(ids, preset.ID)

		normalized, err := NormalizeUpstreams(strings.Join(preset.Upstreams, " "))
		require.NoError(t, err)
		assert.Equal(t, normalized, preset.Upstreams, "%s is stored as NormalizeUpstreams would", preset.ID)
		assert.Len(t, preset.Upstreams, 2, "%s: two addresses of one provider", preset.ID)
		assert.NotEmpty(t, preset.Name)
	}

	assert.Equal(t, []string{"quad9", "google", "cloudflare", "adguard"}, ids, "default first")
	assert.Equal(t, presets[0].Upstreams, DefaultUpstreams())
}

func TestOpenRejects(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	require.NoError(t, os.WriteFile(corrupt, []byte("{not json"), 0o600))

	tests := []struct {
		name    string
		path    string
		wantErr string
	}{
		{
			name:    "corrupt_file",
			path:    corrupt,
			wantErr: corrupt + ": invalid character 'n' looking for beginning of object key string",
		},
		{
			name:    "path_is_a_directory",
			path:    dir,
			wantErr: "reading state: read " + dir + ": is a directory",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			store, err := Open(test.path)
			require.EqualError(t, err, test.wantErr)
			assert.Nil(t, store)
		})
	}
}

func TestStoreUpdateCannotSave(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		block   func(t *testing.T, path string)
		wantErr string
	}{
		{
			name:    "directory_removed",
			block:   func(t *testing.T, path string) { t.Helper(); require.NoError(t, os.Remove(filepath.Dir(path))) },
			wantErr: "saving state: creating temp file: open ",
		},
		{
			name: "target_became_a_directory", // a non-empty directory can't be renamed over
			block: func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.MkdirAll(filepath.Join(path, "child"), 0o700))
			},
			wantErr: "saving state: replacing ",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "sub", "state.json")
			require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))

			store, err := Open(path)
			require.NoError(t, err)

			test.block(t, path)

			err = store.Update(func(state *State) error {
				state.Devices = append(state.Devices, Device{Name: "nas", IP: "192.168.1.10"})
				return nil
			})
			require.ErrorContains(t, err, test.wantErr)
			assert.Empty(t, store.Snapshot().Devices, "a failed save must not change state")

			leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".state-*"))
			assert.Empty(t, leftovers, "the temp file must be removed")
		})
	}
}

func TestSuggestName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "dhcp_hostname",
			raw:  "Pixel-8-Pro",
			want: "pixel-8-pro",
		},
		{
			name: "mdns_name_with_symbols",
			raw:  "Mary's iPhone.local.",
			want: "mary-s-iphone",
		},
		{
			name: "letter_and_digit_edges",
			raw:  "AZ09",
			want: "az09",
		},
		{
			name: "separators_collapse",
			raw:  "  Living   Room TV ",
			want: "living-room-tv",
		},
		{
			name: "cut_at_a_separator",
			raw:  strings.Repeat("a", 62) + " b",
			want: strings.Repeat("a", 62),
		},
		{
			name: "too_long",
			raw:  strings.Repeat("a", 62) + "-b",
			want: strings.Repeat("a", 62),
		},
		{
			name: "empty",
			raw:  "",
			want: "",
		},
		{
			name: "only_symbols",
			raw:  "***",
			want: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, SuggestName(test.raw))
		})
	}
}

func TestNormalizeMAC(t *testing.T) {
	t.Parallel()

	mac, err := NormalizeMAC("AA-BB-CC-DD-EE-FF")
	require.NoError(t, err)
	assert.Equal(t, "aa:bb:cc:dd:ee:ff", mac)

	_, err = NormalizeMAC("00:00:5e:00:53:01:02:03") // EUI-64
	require.EqualError(t, err, "MAC address must have 6 bytes, like aa:bb:cc:dd:ee:ff")

	_, err = NormalizeMAC("nope")
	require.EqualError(t, err, "MAC address must have 6 bytes, like aa:bb:cc:dd:ee:ff")
}

func TestCloneCopiesIgnored(t *testing.T) {
	t.Parallel()

	state := State{Ignored: []string{"aa:bb:cc:dd:ee:ff"}}

	copied := state.clone()
	copied.Ignored[0] = "changed"
	assert.Equal(t, "aa:bb:cc:dd:ee:ff", state.Ignored[0])
}

func testStore(t *testing.T, dir string) *Store {
	t.Helper()

	db, err := Open(filepath.Join(dir, "state.json"))
	require.NoError(t, err)

	return db
}

// serviceState has one device, k1c, with an HTTP, an SSH, an HTTPS and an Other service.
func serviceState() State {
	return State{
		Domain: "home.arpa",
		Devices: []Device{
			{
				Name: "k1c",
				MAC:  "aa:bb:cc:dd:ee:ff",
				Icon: "printer",
				Services: []Service{
					{Name: "fluidd", Port: 4408},
					{Name: "ssh", Port: 22, Protocol: "ssh"},
					{Name: "web", Port: 8443, Protocol: ProtoHTTPS},
					{Name: "misc", Port: 9000, Protocol: ProtoOther},
				},
			},
		},
	}
}
