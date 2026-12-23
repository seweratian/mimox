package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/scriptjs"
	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

const maxSettingsBytes = 4 << 20

// Settings owns the portable preferences for the daemon's data directory.
type Settings struct {
	path    string
	mu      sync.RWMutex
	current preferences
}

type preferences struct {
	raw      catalog.Config
	managed  productSettings
	inbounds session.Inbounds
}

// OpenSettings loads settings.json or publishes the default preferences.
func OpenSettings(dataDir string) (*Settings, error) {
	s := &Settings{path: filepath.Join(dataDir, "settings.json")}
	var raw catalog.Config
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		raw = catalog.Config{
			"managed":              compiler.DefaultManagedSettings(),
			"net.inboundsV1":       true,
			"net.fixedMixedPortV1": true,
		}
		p, err := decodePreferences(raw)
		if err != nil {
			return nil, err
		}
		if err := s.replace(p); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open settings: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	if len(data) > maxSettingsBytes {
		return nil, errors.New("settings exceed size limit")
	}
	if err := compiler.DecodeJSON(data, &raw); err != nil {
		return nil, fmt.Errorf("decode settings: %w", err)
	}
	if raw == nil {
		return nil, errors.New("settings must be a JSON object")
	}
	s.current, err = decodePreferences(raw)
	return s, err
}

func (s *Settings) snapshot() preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func encodeSettings(p preferences) ([]byte, error) {
	data, err := json.MarshalIndent(p.raw, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode settings: %w", err)
	}
	if len(data)+1 > maxSettingsBytes {
		return nil, errors.New("settings exceed size limit")
	}
	return append(data, '\n'), nil
}

func (s *Settings) replace(p preferences) error {
	data, err := encodeSettings(p)
	if err != nil {
		return err
	}
	if err := localhost.WritePrivate(s.path, data); err != nil {
		return err
	}
	s.mu.Lock()
	s.current = p
	s.mu.Unlock()
	return nil
}

// Probe preferences do not participate in the compiler's frozen plan.
type productSettings struct {
	compiler.ManagedSettings
	LANAddress       string `json:"lanAddress"`
	DelayTestURL     string `json:"delayTestUrl"`
	DelayTimeoutMS   int    `json:"delayTimeoutMs"`
	DelayConcurrency int    `json:"delayConcurrency"`
	LastProfileID    *ID    `json:"lastProfileId"`
	// OwnNodeRules is compiler.Options.SoloRules.
	OwnNodeRules string `json:"ownNodeRules"`
	// NodePlaces is where the user put nodes on the map. They go by node,
	// not by its spec: editing a node does not move it.
	NodePlaces map[ID]nodePlace `json:"nodePlaces,omitempty"`
}

func defaultProductSettings() productSettings {
	return productSettings{compiler.DefaultManagedSettings(), "", "https://www.gstatic.com/generate_204", 5000, 8, nil, "template:bypass_cn", nil}
}

var managedPreferenceKeys = [][2]string{
	{"delayTestUrl", "test.url"}, {"delayTimeoutMs", "test.timeout"}, {"delayConcurrency", "test.concurrency"},
	{"mixedPort", "net.mixedPort"}, {"allowLan", "net.allowLan"}, {"lanUser", "net.lanUser"},
	{"lanAddress", "net.lanAddress"}, {"lanPassword", "net.lanPassword"}, {"ipv6", "net.ipv6"}, {"mode", "run.mode"},
	{"tunStack", "tun.stack"}, {"tunMtu", "tun.mtu"}, {"dnsForce", "dns.force"}, {"sniffer", "net.sniffer"},
	{"lastProfileId", "ui.lastProfileId"}, {"ownNodeRules", "run.ownNodeRules"},
}

// Managed settings require an explicit MTU. Zero is reserved for an omitted
// MTU in the service protocol, not a value the settings UI can save.
func validTunMTU(mtu int) bool { return mtu >= 1280 && mtu <= 9000 }

func decodePreferences(raw catalog.Config) (preferences, error) {
	raw = maps.Clone(raw)
	archive.StripWebDAV(raw)
	m := defaultProductSettings()
	entries := catalog.Config{}
	for _, key := range managedPreferenceKeys {
		if value, ok := raw[key[1]]; ok {
			entries[key[0]] = value
		}
	}
	// Older clients accepted arbitrary test URLs and up to 30 s. Keep old
	// archives readable without passing unsupported values to the engine.
	if legacy, ok := entries["delayTestUrl"].(string); !ok || !validProbeURL(legacy) {
		delete(entries, "delayTestUrl")
	}
	for key, limit := range map[string]int{"delayTimeoutMs": 15000, "delayConcurrency": 64} {
		if value, ok := entries[key]; ok {
			b, _ := json.Marshal(value)
			var v int
			if json.Unmarshal(b, &v) != nil || v < 1 {
				delete(entries, key)
			} else {
				entries[key] = min(limit, v)
			}
		}
	}
	if v, ok := raw["adv.json"].(string); ok {
		var adv catalog.Config
		if compiler.DecodeJSON([]byte(v), &adv) == nil {
			entries["advanced"] = adv
		}
	}
	if v, ok := raw["ui.nodePlaces"].(string); ok {
		var places catalog.Config
		if compiler.DecodeJSON([]byte(v), &places) == nil {
			entries["nodePlaces"] = places
		}
	}
	if v, ok := raw["dns.yaml"].(string); ok {
		var dns catalog.Config
		if yaml.Unmarshal([]byte(v), &dns) == nil {
			entries["dns"] = dns
		}
	}
	// Overlay whole fields before decoding. Decoding twice into non-empty
	// maps would resurrect deleted DNS and advanced keys after a restore.
	if nested, ok := raw["managed"]; ok {
		data, err := json.Marshal(nested)
		if err != nil {
			return preferences{}, err
		}
		var obj catalog.Config
		if err := compiler.DecodeJSON(data, &obj); err != nil || obj == nil {
			return preferences{}, errors.New("managed settings must be an object")
		}
		maps.Copy(entries, obj)
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return preferences{}, err
	}
	if err := compiler.DecodeJSON(data, &m); err != nil {
		return preferences{}, fmt.Errorf("decode managed settings: %w", err)
	}
	// Earlier releases persisted out-of-range values in both settings.json
	// and flat backups. Keep the rest of the settings usable on upgrade.
	if !validTunMTU(m.TunMtu) {
		m.TunMtu = compiler.DefaultManagedSettings().TunMtu
	}
	if !validProbeURL(m.DelayTestURL) || m.DelayTimeoutMS < 1 || m.DelayTimeoutMS > 15000 || m.DelayConcurrency < 1 || m.DelayConcurrency > 64 {
		return preferences{}, errors.New("invalid delay test settings")
	}
	switch m.OwnNodeRules {
	case "template:bypass_cn", "template:fine", "template:global", compiler.SoloRulesLibrary:
	default:
		return preferences{}, errors.New("unsupported own node rules")
	}
	maps.DeleteFunc(m.NodePlaces, func(id ID, p nodePlace) bool { return id <= 0 || !p.valid() })
	if m.LastProfileID != nil && *m.LastProfileID <= 0 {
		return preferences{}, errors.New("invalid lastProfileId")
	}
	// Earlier versions only previewed LAN sharing and separate HTTP/SOCKS
	// ports. Upgrading must not enable network sharing or activate those
	// unvalidated preview listeners, while keeping the standard 7890 mixed port.
	if raw["net.inboundsV1"] != true {
		m.AllowLan = false
		delete(m.Advanced, "port")
		delete(m.Advanced, "socks-port")
	}
	// Earlier betas auto-zeroed mixedPort to 0 (random port per start) and then
	// persisted 0 on unrelated settings writes. Migrate unpinned 0 once to the
	// standard fixed 7890 port; explicit user saves with 0 remain respected.
	if raw["net.fixedMixedPortV1"] != true && m.MixedPort == 0 {
		m.MixedPort = compiler.DefaultManagedSettings().MixedPort
	}
	in, err := inboundSettings(m)
	if err != nil {
		return preferences{}, err
	}
	switch m.Mode {
	case "rule", "global", "direct":
	default:
		return preferences{}, errors.New("unsupported managed mode")
	}
	return preferences{raw: raw, managed: m, inbounds: in}, nil
}

// Offer only private IPv4 addresses. An explicit address also works on
// Android versions where the OS restricts network interface enumeration.
func lanAddresses() []string {
	result := []string{}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && ip.IP.IsPrivate() {
			result = append(result, ip.IP.String())
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func inboundSettings(m productSettings) (session.Inbounds, error) {
	in := session.Inbounds{Mixed: m.MixedPort}
	if in.Mixed < 0 || in.Mixed > 65535 {
		return in, errors.New("invalid mixed port")
	}
	used := map[int]bool{in.Mixed: true}
	for key, dest := range map[string]*int{"port": &in.HTTP, "socks-port": &in.SOCKS} {
		value, ok := m.Advanced[key]
		if !ok {
			continue
		}
		number, ok := value.(json.Number)
		if !ok {
			return in, errors.New("invalid listener port")
		}
		n, err := number.Int64()
		if err != nil || n < 1 || n > 65535 || used[int(n)] {
			return in, errors.New("listener ports must be distinct and within 1-65535")
		}
		*dest = int(n)
		used[*dest] = true
	}
	if m.AllowLan {
		valid := func(v *string) bool {
			return v != nil && len(*v) <= 255 && strings.TrimSpace(*v) != "" && strings.IndexFunc(*v, unicode.IsControl) < 0
		}
		if !valid(m.LanUser) || !valid(m.LanPassword) || strings.Contains(*m.LanUser, ":") {
			return in, errors.New("invalid LAN credentials")
		}
		if m.LANAddress != "" {
			addr, err := netip.ParseAddr(m.LANAddress)
			if err != nil || !addr.Is4() || !addr.IsPrivate() {
				return in, errors.New("expected private LAN IPv4 address")
			}
		}
		in.Address, in.User, in.Password = m.LANAddress, *m.LanUser, *m.LanPassword
	}
	return in, nil
}

func (p preferences) export() (catalog.Config, error) {
	// Store a flat SharedPreferences map in ZIP v1 for older Dart readers.
	raw := maps.Clone(p.raw)
	delete(raw, "managed")
	data, err := json.Marshal(p.managed)
	if err != nil {
		return nil, err
	}
	var entries catalog.Config
	if err := compiler.DecodeJSON(data, &entries); err != nil {
		return nil, err
	}
	for _, key := range managedPreferenceKeys {
		if value := entries[key[0]]; value != nil {
			raw[key[1]] = value
		} else {
			delete(raw, key[1])
		}
	}
	for _, key := range [][2]string{{"advanced", "adv.json"}, {"dns", "dns.yaml"}, {"nodePlaces", "ui.nodePlaces"}} {
		// JSON maps are also valid YAML and preserve opaque settings.
		if value := entries[key[0]]; value != nil {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			raw[key[1]] = string(encoded)
		} else {
			delete(raw, key[1])
		}
	}
	return raw, nil
}

func (s *Settings) compile(ctx context.Context, store *catalog.Store, profileID int64) (compiler.Result, error) {
	return s.snapshot().compile(ctx, store, profileID, nil)
}

// compile compiles profileID; a non-nil edit changes the snapshot first,
// to see what a change would run without storing it.
func (p preferences) compile(ctx context.Context, store *catalog.Store, profileID int64, edit func(*catalog.Snapshot)) (compiler.Result, error) {
	snapshot, err := store.Snapshot(ctx, profileID)
	if err != nil {
		return compiler.Result{}, err
	}
	if edit != nil {
		edit(&snapshot)
	}
	m := p.managed.ManagedSettings
	return compiler.Compile(ctx, snapshot, compiler.Options{Managed: &m, Script: scriptjs.Run, SoloRules: p.managed.OwnNodeRules})
}

// Plan freezes the current catalog and settings for a session deployment.
func (s *Settings) Plan(ctx context.Context, store *catalog.Store, profileID int64) (session.Candidate, error) {
	p := s.snapshot()
	compiled, err := p.compile(ctx, store, profileID, nil)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return session.Candidate{}, err
		}
		return session.Candidate{}, session.Because(session.ReasonPlanRejected, errors.New("unable to compile profile"))
	}
	if compiled.Error != nil || compiled.PlanID == nil {
		return session.Candidate{}, session.Because(session.ReasonPlanRejected, errors.New("profile could not produce a usable plan"))
	}
	if p.inbounds.User != "" && p.inbounds.Address == "" {
		ips := lanAddresses()
		if len(ips) != 1 {
			return session.Candidate{}, session.Because(session.ReasonLANAddress, errors.New("choose a private IPv4 address for LAN sharing"))
		}
		p.inbounds.Address = ips[0]
	}
	return session.Candidate{
		AutoGroup: compiled.AutoGroup, HonorsBinding: compiled.HonorsBinding, GroupOrder: slices.Clone(compiled.Groups), Inbounds: p.inbounds, PlanID: *compiled.PlanID,
		Plan: compiled.Plan, Bindings: compiled.Bindings, Unbound: compiled.Unbound, Selections: intents(compiled.Selections),
		ProfileID: profileID, Identity: identity(compiled), Warnings: staleWarnings(compiled.StaleSelections),
	}, nil
}

func staleWarnings(stale []compiler.StaleSelection) []session.SelectionWarning {
	var out []session.SelectionWarning
	for _, s := range stale {
		out = append(out, session.SelectionWarning{Group: s.Group, Member: s.Member, Fixed: s.Fixed, Code: "SelectionStale", Reason: s.Reason})
	}
	return out
}

func intents(in map[string]compiler.SelectionIntent) map[string]session.SelectionIntent {
	out := make(map[string]session.SelectionIntent, len(in))
	for group, intent := range in {
		out[group] = session.SelectionIntent{Member: intent.Member, Fixed: intent.Fixed, Runtime: intent.Runtime, Provider: intent.Provider}
	}
	return out
}

// identity maps the runtime names of a compiled plan to catalog identities.
func identity(compiled compiler.Result) session.DeploymentIdentity {
	groups, providers := compiled.Providers()
	id := session.DeploymentIdentity{NodeIDByName: maps.Clone(compiled.NodeIDByName), GroupProviders: groups, Providers: map[string]session.ProviderMeta{}}
	for _, p := range providers {
		id.Providers[session.ProviderKey(p.Kind, p.Name)] = session.ProviderMeta{Kind: p.Kind, Name: p.Name, VehicleType: p.VehicleType, Interval: p.Interval}
	}
	return id
}

// PlanPrivileged is the capture mode with the saved TUN settings and the
// enabled process rules, in their order.
func (s *Settings) PlanPrivileged(ctx context.Context, store *catalog.Store, mode string) (session.PrivilegedIntent, error) {
	rules, err := store.ProcessRules(ctx)
	if err != nil {
		return session.PrivilegedIntent{}, fmt.Errorf("read process rules: %w", err)
	}
	intent := session.PrivilegedIntent{Mode: mode}
	if mode != session.PrivilegedProxify {
		m := s.snapshot().managed
		intent.Stack, intent.MTU, intent.IPv6 = m.TunStack, m.TunMtu, m.IPv6
	}
	for _, r := range rules {
		if r.Enabled {
			intent.Rules = append(intent.Rules, captureRule(r))
		}
	}
	return intent, nil
}

// captureRule is a stored rule in the capture service's terms.
func captureRule(r catalog.ProcessRule) session.PrivilegedRule {
	action := r.Action
	if action == "follow_rules" {
		action = "core"
	}
	kind := map[string]string{"exe_name": "name", "exe_path": "path", "name_glob": "name-wildcard", "path_glob": "path-wildcard"}[r.MatchKind]
	return session.PrivilegedRule{Kind: kind, Pattern: r.Pattern, Action: action, Children: r.Children}
}
