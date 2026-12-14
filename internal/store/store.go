package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tecnologer/dns-home/internal/i18n"
)

const (
	DefaultStateDir = "/var/lib/dns-home"
	DefaultDomain   = "home.arpa"
	macLen          = 6
	maxLabelLen     = 63
	dnsPort         = 53
	maxNameLen      = 200      // leaves room for the domain within DNS's 253-character limit
	legacyDirect    = "direct" // what NAME PORT lines said for Other before protocols
)

// Protocol is what a service speaks. HTTP, the zero value, goes through the HTTP proxy and
// HTTPS through the TLS proxy (when it's on); any other resolves straight to the device, so
// clients give the port themselves.
type Protocol string

const (
	ProtoHTTP  Protocol = ""
	ProtoHTTPS Protocol = "https"
	ProtoOther Protocol = "other"
)

// protocolLabels lists the protocols a service can have, with their labels, HTTP first and
// Other last.
func protocolLabels() []struct {
	Proto Protocol
	Label string
} {
	return []struct {
		Proto Protocol
		Label string
	}{
		{ProtoHTTP, "HTTP"},
		{ProtoHTTPS, "HTTPS"},
		{"ssh", "SSH"},
		{"sftp", "SFTP"},
		{"ftp", "FTP"},
		{"smb", "SMB"},
		{"rdp", "RDP"},
		{"vnc", "VNC"},
		{"mqtt", "MQTT"},
		{"rtsp", "RTSP"},
		{"mysql", "MySQL"},
		{"postgresql", "PostgreSQL"},
		{"redis", "Redis"},
		{"telnet", "Telnet"},
		{ProtoOther, "Other"},
	}
}

// Protocols lists the protocols a service can have, HTTP first and Other last.
func Protocols() []Protocol {
	protos := make([]Protocol, 0, len(protocolLabels()))
	for _, entry := range protocolLabels() {
		protos = append(protos, entry.Proto)
	}

	return protos
}

// Label is how the UI names proto.
func (proto Protocol) Label() string {
	for _, entry := range protocolLabels() {
		if entry.Proto == proto {
			return entry.Label
		}
	}

	return string(proto)
}

// parseProtocol reads a protocol word, in any case; "http" and the legacy "direct" are aliases.
func parseProtocol(word string) (Protocol, error) {
	word = strings.ToLower(word)

	switch word {
	case "http":
		return ProtoHTTP, nil
	case legacyDirect:
		return ProtoOther, nil
	}

	if proto := Protocol(word); proto != ProtoHTTP && slices.Contains(Protocols(), proto) {
		return proto, nil
	}

	return "", fmt.Errorf(i18n.T("unknown protocol %q"), word)
}

// Device is a name that resolves to an IP, or to whatever IP a MAC address has right now.
// A device with a Port is a web service: its name resolves to dns-home itself, and the HTTP
// proxy (or, with TLS set, the TLS proxy) forwards connections for it to the device's address
// and that port. Only Lookup sets Port and TLS, for a device's Services; state files from
// before Services may still hold a Port.
type Device struct {
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
	MAC  string `json:"mac,omitempty"`
	Port uint16 `json:"port,omitempty"`
	// TLS marks an HTTPS service, forwarded by SNI without being decrypted. Never saved.
	TLS bool `json:"-"`
	// Icon is a built-in icon name or an uploaded image file name; "" shows the name's initial.
	Icon string `json:"icon,omitempty"`
	// Services run on the device, each reachable as <service>.<device>.
	Services []Service `json:"services,omitempty"`
}

// Service runs on its device's address at Port, named <Name>.<device>. An HTTP service goes
// through the HTTP proxy, an HTTPS one through the TLS proxy; any other Protocol resolves
// straight to the device.
type Service struct {
	Name     string   `json:"name"`
	Port     uint16   `json:"port"`
	Protocol Protocol `json:"protocol,omitempty"`
}

// UnmarshalJSON reads a service, turning the "direct": true of state files from before
// protocols into Other.
func (svc *Service) UnmarshalJSON(data []byte) error {
	type plain Service

	var raw struct {
		plain

		Direct bool `json:"direct"`
	}

	err := json.Unmarshal(data, &raw)
	if err != nil {
		return fmt.Errorf(i18n.T("reading service: %w"), err)
	}

	*svc = Service(raw.plain)
	if raw.Direct && svc.Protocol == ProtoHTTP {
		svc.Protocol = ProtoOther
	}

	return nil
}

// NewDevice validates a name, a target that is either an IP or a MAC address, and optional
// services, one "NAME PORT" per line.
func NewDevice(name, target, services string) (Device, error) {
	dev := Device{Name: strings.ToLower(strings.Trim(strings.TrimSpace(name), "."))}

	err := validName(dev.Name)
	if err != nil {
		return dev, err
	}

	dev.Services, err = parseServices(services, dev.Name)
	if err != nil {
		return dev, err
	}

	dev.IP, dev.MAC, err = parseTarget(strings.TrimSpace(target))

	return dev, err
}

// ServiceHost returns the name svc answers to, without the domain.
func (dev Device) ServiceHost(svc Service) string {
	return svc.Name + "." + dev.Name
}

func (dev Device) Target() string {
	if dev.MAC != "" {
		return dev.MAC
	}

	return dev.IP
}

// Addr returns the device's current address, using lookupMAC for MAC devices.
func (dev Device) Addr(lookupMAC func(mac string) (netip.Addr, bool)) (netip.Addr, bool) {
	if dev.MAC != "" {
		return lookupMAC(dev.MAC)
	}

	addr, err := netip.ParseAddr(dev.IP)

	return addr, err == nil
}

// asService returns the device svc is served as: dev's address with svc's name, and svc's
// port if it's HTTP or HTTPS, so that only those go through a proxy.
func (dev Device) asService(svc Service) Device {
	served := Device{Name: dev.ServiceHost(svc), IP: dev.IP, MAC: dev.MAC, Icon: dev.Icon}
	if svc.Protocol == ProtoHTTP || svc.Protocol == ProtoHTTPS {
		served.Port = svc.Port
		served.TLS = svc.Protocol == ProtoHTTPS
	}

	return served
}

type Admin struct {
	PasswordHash string `json:"password_hash"`
	TOTPSecret   string `json:"totp_secret"`
	LastTOTPStep int64  `json:"last_totp_step"`
}

type State struct {
	Language  string   `json:"language,omitempty"`
	Domain    string   `json:"domain"`
	Upstreams []string `json:"upstreams"`
	Devices   []Device `json:"devices"`
	Admin     *Admin   `json:"admin,omitempty"`
	// SetupPending is whether the first-run wizard still runs after the admin was created.
	// Older state files lack it, which reads as finished.
	SetupPending bool `json:"setup_pending,omitempty"`
	// Ignored lists the MACs of discovered devices the admin hid from the Discovered list.
	Ignored []string `json:"ignored,omitempty"`
}

func (st State) FindDevice(name string) (Device, int) {
	for idx, dev := range st.Devices {
		if dev.Name == name {
			return dev, idx
		}
	}

	return Device{}, -1
}

// Lookup returns the device a host name refers to: NAME.<domain>, or NAME on its own.
// A service SVC of device DEV is returned as a device called SVC.DEV with the service's port.
// Case and a trailing dot are ignored.
func (st State) Lookup(host string) (Device, bool) {
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	name = strings.TrimSuffix(name, "."+st.Domain)

	if dev, idx := st.FindDevice(name); idx >= 0 {
		return dev, true
	}

	svcName, devName, _ := strings.Cut(name, ".")

	dev, idx := st.FindDevice(devName)
	if idx < 0 {
		return Device{}, false
	}

	for _, svc := range dev.Services {
		if svc.Name == svcName {
			return dev.asService(svc), true
		}
	}

	return Device{}, false
}

func (st State) clone() State {
	copied := st
	copied.Devices = slices.Clone(st.Devices)
	copied.Upstreams = slices.Clone(st.Upstreams)
	copied.Ignored = slices.Clone(st.Ignored)

	for idx := range copied.Devices {
		copied.Devices[idx].Services = slices.Clone(copied.Devices[idx].Services)
	}

	if st.Admin != nil {
		admin := *st.Admin
		copied.Admin = &admin
	}

	return copied
}

// Store keeps the whole state in memory and persists every change to a JSON file.
type Store struct {
	mu   sync.RWMutex
	path string
	st   State
}

func Open(path string) (*Store, error) {
	store := &Store{path: path}

	data, err := os.ReadFile(path)

	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf(i18n.T("reading state: %w"), err)
	default:
		err := json.Unmarshal(data, &store.st)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}

	if store.st.Domain == "" {
		store.st.Domain = DefaultDomain
	}

	if len(store.st.Upstreams) == 0 {
		store.st.Upstreams = DefaultUpstreams()
	}

	return store, nil
}

func (store *Store) Snapshot() State {
	store.mu.RLock()
	defer store.mu.RUnlock()

	return store.st.clone()
}

func (store *Store) HasAdmin() bool {
	store.mu.RLock()
	defer store.mu.RUnlock()

	return store.st.Admin != nil
}

// Update applies apply to a copy of the state and saves it; on any error nothing changes.
func (store *Store) Update(apply func(*State) error) error {
	store.mu.Lock()
	defer store.mu.Unlock()

	next := store.st.clone()

	err := apply(&next)
	if err != nil {
		return err
	}

	err = writeAtomic(store.path, next)
	if err != nil {
		return fmt.Errorf(i18n.T("saving state: %w"), err)
	}

	store.st = next

	return nil
}

func writeAtomic(path string, state State) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf(i18n.T("encoding: %w"), err)
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".state-*") // created with mode 0600
	if err != nil {
		return fmt.Errorf(i18n.T("creating temp file: %w"), err)
	}

	defer func() { _ = os.Remove(file.Name()) }() // no-op after a successful rename

	err = writeDurably(file, data)
	if err != nil {
		return fmt.Errorf(i18n.T("writing %s: %w"), file.Name(), err)
	}

	err = os.Rename(file.Name(), path)
	if err != nil {
		return fmt.Errorf(i18n.T("replacing %s: %w"), path, err)
	}

	return nil
}

// writeDurably writes data, flushes it to disk and closes file, so a rename after it can't publish a torn file.
func writeDurably(file *os.File, data []byte) error {
	_, err := file.Write(data)
	if err != nil {
		_ = file.Close()
		return fmt.Errorf(i18n.T("writing: %w"), err)
	}

	err = file.Sync()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf(i18n.T("syncing: %w"), err)
	}

	err = file.Close()
	if err != nil {
		return fmt.Errorf(i18n.T("closing: %w"), err)
	}

	return nil
}

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

const errName = i18n.MessageError("name must be letters, digits or hyphens, optionally in dot-separated parts like moonraker.k1c")

// parseServices parses one "NAME PORT" (or "NAME:PORT") per line, skipping blank lines.
// An optional third field is the protocol, HTTP when it's missing.
func parseServices(raw, devName string) ([]Service, error) {
	var services []Service

	for line := range strings.Lines(raw) {
		fields := strings.Fields(strings.ReplaceAll(line, ":", " "))

		switch {
		case len(fields) == 0:
			continue
		case len(fields) != 2 && len(fields) != 3: // NAME PORT [PROTOCOL]
			return nil, fmt.Errorf(i18n.T("service %q must be NAME PORT [PROTOCOL], like moonraker 7125"), strings.TrimSpace(line))
		}

		svc, err := parseService(fields, devName)
		if err != nil {
			return nil, err
		}

		if slices.ContainsFunc(services, func(other Service) bool { return other.Name == svc.Name }) {
			return nil, fmt.Errorf(i18n.T("service %q is listed twice"), svc.Name)
		}

		services = append(services, svc)
	}

	return services, nil
}

// parseService parses the NAME PORT [PROTOCOL] fields of one service of the device devName.
func parseService(fields []string, devName string) (Service, error) {
	svc := Service{Name: strings.ToLower(fields[0])}
	if !labelRe.MatchString(svc.Name) || len(svc.Name)+1+len(devName) > maxNameLen {
		return Service{}, fmt.Errorf(i18n.T("service name %q must be letters, digits or hyphens"), fields[0])
	}

	var err error

	svc.Port, err = parsePort(fields[1])
	if err != nil {
		return Service{}, fmt.Errorf(i18n.T("service %s: %w"), svc.Name, err)
	}

	if len(fields) == 3 {
		svc.Protocol, err = parseProtocol(fields[2])
		if err != nil {
			return Service{}, fmt.Errorf(i18n.T("service %s: %w"), svc.Name, err)
		}
	}

	return svc, nil
}

func validName(name string) error {
	if name == "" || len(name) > maxNameLen {
		return errName
	}

	for label := range strings.SplitSeq(name, ".") {
		if !labelRe.MatchString(label) {
			return errName
		}
	}

	return nil
}

// parsePort parses a port from 1 to 65535.
func parsePort(raw string) (uint16, error) {
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 {
		return 0, errors.New(i18n.T("port must be a number from 1 to 65535"))
	}

	return uint16(port), nil
}

// SuggestName turns a hostname a device announced (over mDNS or DHCP) into a valid device
// name, or "" when nothing usable is left: "Mary's iPhone.local" becomes "mary-s-iphone".
func SuggestName(raw string) string {
	label, _, _ := strings.Cut(strings.ToLower(raw), ".")

	var name strings.Builder

	for _, char := range label {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			name.WriteRune(char)
		case !strings.HasSuffix(name.String(), "-"):
			name.WriteByte('-')
		}
	}

	suggested := name.String()
	suggested = strings.Trim(suggested[:min(len(suggested), maxLabelLen)], "-")

	if validName(suggested) != nil {
		return ""
	}

	return suggested
}

// NormalizeMAC returns a 6-byte MAC in the aa:bb:cc:dd:ee:ff form.
func NormalizeMAC(raw string) (string, error) {
	mac, err := net.ParseMAC(raw)
	if err != nil || len(mac) != macLen {
		return "", errors.New(i18n.T("MAC address must have 6 bytes, like aa:bb:cc:dd:ee:ff"))
	}

	return mac.String(), nil
}

// parseTarget returns the target as a normalised IP or MAC address; exactly one is set.
func parseTarget(target string) (string, string, error) {
	_, err := net.ParseMAC(target)
	if err == nil {
		mac, err := NormalizeMAC(target)

		return "", mac, err
	}

	addr, err := netip.ParseAddr(target)
	if err != nil || addr.Zone() != "" {
		return "", "", errors.New(i18n.T("target must be an IP address or a MAC address"))
	}

	return addr.Unmap().String(), "", nil
}

func NormalizeDomain(raw string) (string, error) {
	domain := strings.ToLower(strings.Trim(strings.TrimSpace(raw), "."))
	if domain == "" {
		return "", errors.New(i18n.T("domain is required"))
	}

	for label := range strings.SplitSeq(domain, ".") {
		if !labelRe.MatchString(label) {
			return "", fmt.Errorf(i18n.T("invalid domain label %q"), label)
		}
	}

	return domain, nil
}

// UpstreamPreset is a DNS provider offered by name: two addresses of one provider, so
// every answer follows one filtering policy.
type UpstreamPreset struct {
	ID        string   // "quad9"
	Name      string   // "Quad9"
	Upstreams []string // as NormalizeUpstreams returns them
	Blocks    string   // what it filters out; "" means nothing
}

// UpstreamPresets returns the known providers, the default first.
func UpstreamPresets() []UpstreamPreset {
	return []UpstreamPreset{
		{ID: "quad9", Name: "Quad9", Upstreams: []string{"9.9.9.9:53", "149.112.112.112:53"}, Blocks: "malicious sites"},
		{ID: "google", Name: "Google", Upstreams: []string{"8.8.8.8:53", "8.8.4.4:53"}},
		{ID: "cloudflare", Name: "Cloudflare", Upstreams: []string{"1.1.1.1:53", "1.0.0.1:53"}},
		{
			ID: "adguard", Name: "AdGuard", Upstreams: []string{"94.140.14.14:53", "94.140.15.15:53"},
			Blocks: "ads, trackers and malicious sites",
		},
	}
}

// DefaultUpstreams is the default preset's list, for new installs.
func DefaultUpstreams() []string {
	return UpstreamPresets()[0].Upstreams
}

// MaxUpstreams is the most upstream servers a list may have: each one is asked in turn when
// the one before is slow, so more only adds lookups.
const MaxUpstreams = 4

// NormalizeUpstreams parses a comma/space separated list of IP[:port] upstream servers.
func NormalizeUpstreams(raw string) ([]string, error) {
	var out []string

	for field := range strings.FieldsSeq(strings.ReplaceAll(raw, ",", " ")) {
		addrPort, err := netip.ParseAddrPort(field)
		if err == nil {
			out = append(out, addrPort.String())
			continue
		}

		addr, err := netip.ParseAddr(strings.Trim(field, "[]"))
		if err != nil {
			return nil, fmt.Errorf(i18n.T("upstream %q must be an IP address with optional :port"), field)
		}

		out = append(out, netip.AddrPortFrom(addr, dnsPort).String())
	}

	if len(out) == 0 {
		return nil, errors.New(i18n.T("at least one upstream server is required"))
	}

	if len(out) > MaxUpstreams {
		return nil, fmt.Errorf(i18n.T("use at most %d upstream servers, got %d"), MaxUpstreams, len(out))
	}

	return out, nil
}
