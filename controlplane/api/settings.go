package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/scriptjs"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

const maxSettingsBytes = 4 << 20

// Settings owns the portable preferences for the daemon's data directory.
type Settings struct {
	path    string
	mu      sync.RWMutex
	current preferences
}

// settingsVersion is the version of the settings document. 3.0.x wrote one
// without a version (migrateSettingsV1); it reads this one's "managed" too,
// with LAN sharing off.
const settingsVersion = 2

// settingsDocument is settings.json, the settings of an archive and both
// sides of a restore journal.
type settingsDocument struct {
	Version int             `json:"version"`
	Managed json.RawMessage `json:"managed"`
}

// preferences are checked settings and what follows from them.
type preferences struct {
	managed  productSettings
	inbounds session.Inbounds
}

// OpenSettings loads settings.json or publishes the default preferences.
func OpenSettings(dataDir string) (*Settings, error) {
	return openSettings(dataDir, defaultProductSettings())
}

// OpenDesktopSettings is OpenSettings where mimox-svc runs the TUN: a new
// installation starts with a faster stack or MTU. A saved document keeps
// what it says, or did without saying: it does not tell a choice from an
// old default.
func OpenDesktopSettings(dataDir string) (*Settings, error) {
	m := defaultProductSettings()
	m.TunStack, m.TunMtu = desktopTun(runtime.GOOS)
	return openSettings(dataDir, m)
}

// desktopTun is the fastest stack and MTU that work out of the box. The mixed
// stack takes TCP in through the system, where a Linux firewall that denies
// incoming connections, such as ufw, drops it. Windows was seen to hold the
// TUN's interface at 1500 whatever larger MTU it is given.
func desktopTun(goos string) (stack string, mtu int) {
	switch goos {
	case "linux":
		return "gvisor", 9000
	case "windows":
		return "mixed", 1500
	}
	return "mixed", 9000
}

func openSettings(dataDir string, initial productSettings) (*Settings, error) {
	s := &Settings{path: filepath.Join(dataDir, "settings.json")}
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		p, err := newPreferences(initial)
		if err != nil {
			return nil, err
		}
		return s, s.replace(p)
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
	p, version, err := decodeSettings(data)
	if err != nil {
		return nil, err
	}
	if version != settingsVersion {
		return s, s.replace(p)
	}
	s.current = p
	return s, nil
}

func (s *Settings) snapshot() preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func encodeSettings(p preferences) ([]byte, error) {
	managed, err := json.Marshal(p.managed)
	if err != nil {
		return nil, fmt.Errorf("encode settings: %w", err)
	}
	data, err := json.MarshalIndent(settingsDocument{settingsVersion, managed}, "", "  ")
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
	// ProcessSkipLAN leaves the local network out of the process proxy.
	ProcessSkipLAN bool `json:"processSkipLan"`
}

func defaultProductSettings() productSettings {
	return productSettings{compiler.DefaultManagedSettings(), "", "https://www.gstatic.com/generate_204", 5000, 8, nil, "template:bypass_cn", nil, false}
}

// Managed settings require an explicit MTU. Zero is reserved for an omitted
// MTU in the service protocol, not a value the settings UI can save.
func validTunMTU(mtu int) bool { return mtu >= 1280 && mtu <= 9000 }

// decodeSettings reads a settings document of any supported version and
// reports which one it was.
func decodeSettings(data []byte) (preferences, int, error) {
	var doc *settingsDocument
	if err := compiler.DecodeJSON(data, &doc); err != nil {
		return preferences{}, 0, fmt.Errorf("decode settings: %w", err)
	}
	if doc == nil {
		return preferences{}, 0, errors.New("settings must be a JSON object")
	}
	var m productSettings
	var err error
	switch doc.Version {
	case 0:
		m, err = migrateSettingsV1(data)
	case settingsVersion:
		m, err = decodeProductSettings(doc.Managed)
	default:
		err = fmt.Errorf("settings version %d is from a newer version", doc.Version)
	}
	if err != nil {
		return preferences{}, 0, err
	}
	p, err := newPreferences(m)
	return p, doc.Version, err
}

// decodeProductSettings reads the managed fields; one left out has its default.
func decodeProductSettings(data []byte) (productSettings, error) {
	m := defaultProductSettings()
	if err := compiler.DecodeJSON(data, &m); err != nil {
		return productSettings{}, fmt.Errorf("decode managed settings: %w", err)
	}
	return m, nil
}

// newPreferences is the one check of the settings, on every path that reads
// or changes them.
func newPreferences(m productSettings) (preferences, error) {
	// A json.Number would reach the engine's YAML as text, which it refuses.
	for _, config := range []catalog.Config{m.Advanced, m.DNS} {
		if err := catalog.NormalizeNumbers(config); err != nil {
			return preferences{}, err
		}
	}
	if !validTunMTU(m.TunMtu) {
		return preferences{}, errors.New("invalid TUN MTU")
	}
	if !validProbeURL(m.DelayTestURL) || m.DelayTimeoutMS < 1 || m.DelayTimeoutMS > 15000 || m.DelayConcurrency < 1 || m.DelayConcurrency > 64 {
		return preferences{}, errors.New("invalid delay test settings")
	}
	if m.OwnNodeRules != compiler.SoloRulesLibrary && !catalog.IsRuleTemplate(m.OwnNodeRules) {
		return preferences{}, errors.New("unsupported own node rules")
	}
	switch m.Mode {
	case "rule", "global", "direct":
	default:
		return preferences{}, errors.New("unsupported managed mode")
	}
	if m.LastProfileID != nil && *m.LastProfileID <= 0 {
		return preferences{}, errors.New("invalid lastProfileId")
	}
	maps.DeleteFunc(m.NodePlaces, func(id ID, p nodePlace) bool { return id <= 0 || !p.valid() })
	in, err := inboundSettings(m)
	if err != nil {
		return preferences{}, err
	}
	return preferences{managed: m, inbounds: in}, nil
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
		n, ok := value.(int64)
		if !ok || n < 1 || n > 65535 || used[int(n)] {
			return in, errors.New("listener ports must be distinct and within 1-65535")
		}
		*dest = int(n)
		used[*dest] = true
	}
	if m.AllowLan {
		text := func(v *string) string {
			if v == nil {
				return ""
			}
			return *v
		}
		user, password := text(m.LanUser), text(m.LanPassword)
		valid := func(v string) bool {
			return len(v) <= 255 && strings.TrimSpace(v) != "" && strings.IndexFunc(v, unicode.IsControl) < 0
		}
		// No account shares without one; half an account is a mistake.
		if user+password != "" && (!valid(user) || !valid(password) || strings.Contains(user, ":")) {
			return in, errors.New("invalid LAN credentials")
		}
		if m.LANAddress != "" {
			addr, err := netip.ParseAddr(m.LANAddress)
			if err != nil || !addr.Is4() || !addr.IsPrivate() {
				return in, errors.New("expected private LAN IPv4 address")
			}
		}
		in.Address, in.User, in.Password = m.LANAddress, user, password
	}
	return in, nil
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
	if p.managed.AllowLan {
		p.inbounds.Address = lanListenAddress(p.inbounds.Address)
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
	m := s.snapshot().managed
	intent := session.PrivilegedIntent{Mode: mode, SkipLAN: m.ProcessSkipLAN && mode != session.PrivilegedTun}
	if mode != session.PrivilegedProxify {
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
	kind := map[string]string{"exe_name": "name", "exe_path": "path", "name_glob": "name-wildcard", "path_glob": "path-wildcard"}[r.MatchKind]
	rule := session.PrivilegedRule{Kind: kind, Pattern: r.Pattern, Action: r.Action, Children: r.Children}
	switch r.Action {
	case "follow_rules":
		rule.Action = "core"
	case "force_group":
		rule.Action = "group"
		if r.TargetProfileID != nil { // nil once that profile is deleted
			rule.ProfileID, rule.Group = *r.TargetProfileID, *r.TargetGroup
		}
	}
	return rule
}
