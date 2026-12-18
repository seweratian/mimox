// Package compiler composes a frozen catalog snapshot into a semantic plan.
// It runs independently of platform hosts and engine binaries.
package compiler

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

const (
	staticLayer      = "静态检查"
	finalLayer       = "覆写后检查"
	managedLayerName = "托管层"
	userLayer        = "用户层"
	sourceLayer      = "订阅层"
	xrayKey          = "x-mimox-xray"
)

// ManagedSettings holds app-owned settings frozen for one compile.
type ManagedSettings struct {
	MixedPort   int            `json:"mixedPort"`
	AllowLan    bool           `json:"allowLan"`
	LanUser     *string        `json:"lanUser"`
	LanPassword *string        `json:"lanPassword"`
	IPv6        bool           `json:"ipv6"`
	Mode        string         `json:"mode"`
	TunStack    string         `json:"tunStack"`
	TunMtu      int            `json:"tunMtu"`
	DNS         catalog.Config `json:"dns"`
	DNSForce    bool           `json:"dnsForce"`
	Sniffer     bool           `json:"sniffer"`
	Advanced    catalog.Config `json:"advanced"`
}

// DefaultManagedSettings returns the frozen Dart generator defaults.
func DefaultManagedSettings() ManagedSettings {
	return ManagedSettings{MixedPort: 7890, IPv6: true, Mode: "rule", TunStack: "gvisor", TunMtu: 1500, Sniffer: true, Advanced: catalog.Config{}}
}

// XrayEndpoint is a loopback binding supplied by the caller.
type XrayEndpoint struct {
	Port       int
	User, Pass string
}

// Options freezes managed settings, capabilities and optional local bindings.
// A nil endpoint map uses the deterministic check-only bindings.
type Options struct {
	// SoloRules is the rule source of a library that runs one own node
	// alone: a template, or SoloRulesLibrary. Empty means bypass_cn.
	SoloRules          string
	Managed            *ManagedSettings
	XrayPlugin         *bool
	IgnoreEngineChoice bool
	PluginIssue        string
	PluginVersion      *string
	XrayEndpoints      map[int64]XrayEndpoint
	GroupPorts         map[string]int
	Script             ScriptRunner
}

// SoloRulesLibrary keeps the library's own rule source for a solo node.
const SoloRulesLibrary = "library"

const defaultTemplate = "template:bypass_cn"

// PrimaryGroupStatus values reported by Compile.
const (
	PrimaryGroupBound = "bound"
	// PrimaryGroupAuto is a profile that names no primary group, shown on
	// the first MATCH rule's own target, a Selector, until the user binds one.
	PrimaryGroupAuto        = "auto"
	PrimaryGroupUnset       = "unset"
	PrimaryGroupMissing     = "missing"
	PrimaryGroupInvalidType = "invalid_type"
)

// SelectionIntent is a saved choice resolved to its runtime member name.
// Fixed pins a URLTest or Fallback group; a Selector ignores it.
type SelectionIntent struct {
	Member string `json:"member"`
	Fixed  bool   `json:"fixed,omitempty"`
	// Runtime marks a proxy a provider loads at run time; Provider is the
	// one proxy provider it was chosen from, when that was known.
	Runtime  bool   `json:"runtime,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// StaleSelection is a saved choice the compiled configuration cannot apply.
// It stays in the catalog; the user decides whether to clear it.
type StaleSelection struct {
	Group  string `json:"group"`
	Member string `json:"member"`
	Fixed  bool   `json:"fixed,omitempty"`
	Reason string `json:"reason"` // "group_missing" | "node_deleted" | "member_missing"
}

// Result is the plan, diagnostics and final configuration from one compile.
// A configuration rejected at a compile stage has Layer and Error set.
type Result struct {
	PrimaryGroup       string                     `json:"-"`
	PrimaryGroupStatus string                     `json:"-"`
	PlanID             *string                    `json:"planId"`
	Plan               catalog.Config             `json:"plan"`
	Bindings           catalog.Config             `json:"bindings"`
	Unbound            []string                   `json:"unbound"`
	Config             catalog.Config             `json:"config"`
	Layer              *string                    `json:"layer"`
	Error              *string                    `json:"error"`
	Nodes              []string                   `json:"nodes"`
	Groups             []string                   `json:"groups"`
	Rules              []string                   `json:"rules"`
	Selections         map[string]SelectionIntent `json:"-"`
	StaleSelections    []StaleSelection           `json:"-"`
	Warnings           []catalog.Issue            `json:"warnings"`
	EngineIssues       []policy.EngineIssue       `json:"engineIssues"`
	ProcessProblems    map[int64]string           `json:"processProblems"`
	FrozenInput        catalog.Config             `json:"frozenInput"`
	// ChainDNS is what each chain DNS setting produced; the preview
	// serves it, the frozen result shape does not carry it.
	ChainDNS []ChainDNSEntry `json:"-"`

	NameByNodeID        map[int64]string     `json:"-"`
	NodeIDByName        map[string]int64     `json:"-"`
	OrphanedAdditionIDs []int64              `json:"-"`
	RewrittenNodeIDs    []int64              `json:"-"`
	XrayRunIDs          []int64              `json:"-"`
	MatchTarget         *string              `json:"-"`
	OverrideNotes       []string             `json:"-"`
	ScriptLogs          map[int64][]string   `json:"-"`
	ServiceRules        []policy.ServiceRule `json:"-"`
}

// MarshalJSON keeps the frozen Dart result shape: each group's member name,
// with fixed choices listed again under fixedSelections.
func (r Result) MarshalJSON() ([]byte, error) {
	type wire Result
	selections, fixed := map[string]string{}, map[string]string{}
	for group, intent := range r.Selections {
		selections[group] = intent.Member
		if intent.Fixed {
			fixed[group] = intent.Member
		}
	}
	return json.Marshal(struct {
		wire
		Selections      map[string]string `json:"selections"`
		FixedSelections map[string]string `json:"fixedSelections"`
	}{wire(r), selections, fixed})
}

type genNode struct {
	id         int64
	name       string
	stale      bool
	spec, xray catalog.Config
	issue      *policy.EngineIssue
}

type input struct {
	baseExtra       catalog.Config
	nodes           []genNode
	layers          catalog.Layers
	additions       []catalog.Addition
	notes           []catalog.Issue
	managed         ManagedSettings
	libraryTemplate bool
}

// Compile applies the frozen catalog policy, overrides and managed settings.
// Cancellation and plan encoding errors return an error. Rejections carry a stage
// and diagnostics in Result without an executable configuration.
func Compile(ctx context.Context, snapshot catalog.Snapshot, options Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	m := DefaultManagedSettings()
	if options.Managed != nil {
		m = *options.Managed
	}
	if m.Advanced == nil {
		m.Advanced = catalog.Config{}
	}
	solo := soloNode(snapshot)
	if solo != nil && options.SoloRules != SoloRulesLibrary {
		rules := cmp.Or(options.SoloRules, defaultTemplate)
		snapshot.Profile.RuleSource, snapshot.Profile.PrimaryGroup = &rules, nil
	}
	in := compose(snapshot, m, policy.EngineOptions{
		DisableXray:  options.XrayPlugin != nil && !*options.XrayPlugin,
		IgnoreChoice: options.IgnoreEngineChoice, PluginIssue: options.PluginIssue, PluginVersion: options.PluginVersion,
	})
	r := Result{
		Unbound: []string{}, Nodes: []string{}, Groups: []string{}, Rules: []string{},
		Selections: map[string]SelectionIntent{}, StaleSelections: []StaleSelection{},
		Warnings: append([]catalog.Issue{}, in.notes...), EngineIssues: []policy.EngineIssue{},
		ProcessProblems: map[int64]string{}, FrozenInput: in.frozenJSON(),
		NameByNodeID: map[int64]string{}, NodeIDByName: map[string]int64{}, ChainDNS: []ChainDNSEntry{},
	}
	g := generation{out: &r}
	g.generate(in, options.XrayEndpoints)
	if len(g.errors) > 0 {
		layer, message := staticLayer, strings.Join(g.errors, "\n")
		r.Layer, r.Error = &layer, &message
		return r, nil
	}
	if len(snapshot.Overrides) > 0 {
		overridden, err := applyOverrides(ctx, g.config, snapshot.Overrides, snapshot.Profile.Name, options.Script)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			layer, message := "覆写", err.Error()
			r.Layer, r.Error = &layer, &message
			return r, nil
		}
		r.OverrideNotes, r.ScriptLogs = overridden.Notes, overridden.Logs
		g.finalize(overridden.Config)
		if len(g.errors) > 0 {
			layer, message := finalLayer, strings.Join(g.errors, "\n")
			r.Layer, r.Error = &layer, &message
			return r, nil
		}
	}
	g.hideFronts()
	if len(g.errors) > 0 {
		layer, message := finalLayer, strings.Join(g.errors, "\n")
		r.Layer, r.Error = &layer, &message
		return r, nil
	}
	g.chainDNS()
	r.XrayRunIDs = []int64{}
	for _, node := range g.xray {
		if !g.rewritten[node.ID] {
			r.XrayRunIDs = append(r.XrayRunIDs, node.ID)
		}
	}
	bound := emittedConfig(applyManaged(g.config, m, g.plugin))
	plan, err := ExtractPlan(bound, g.xray)
	if err != nil {
		return Result{}, fmt.Errorf("extract plan: %w", err)
	}
	r.PlanID, r.Plan, r.Bindings, r.Unbound = &plan.ID, plan.Body, plan.Bindings, plan.Unbound
	r.Config = bound
	r.Nodes = slices.DeleteFunc(objectNames(bound["proxies"]), func(name string) bool { return g.fronts[name] })
	r.Groups = objectNames(bound["proxy-groups"])
	r.Rules = stringsOf(bound["rules"])
	r.PrimaryGroup, r.PrimaryGroupStatus = resolvePrimaryGroup(snapshot.Profile.PrimaryGroup, in.libraryTemplate, r.Config)
	g.resolveSelections(snapshot.Selections)
	if solo != nil {
		// The saved choices are the library's: those a lone node cannot
		// serve are no fault, and the node itself is always the exit.
		r.StaleSelections = []StaleSelection{}
		name := r.NameByNodeID[solo.ID]
		path := r.ExitPath(r.ControlGroup(), name)
		if path == nil {
			r.Warnings = append(r.Warnings, catalog.Issue{Layer: finalLayer, Message: fmt.Sprintf("这些规则的策略组选不到节点「%s」", name)})
		}
		maps.Copy(r.Selections, r.ExitPath("GLOBAL", name))
		maps.Copy(r.Selections, path)
	}
	r.ServiceRules, r.ProcessProblems = policy.ProcessRules(snapshot.ProcessRules, snapshot.Profile.ID, r.Groups, options.GroupPorts)
	return r, nil
}

// ControlGroup is the primary group a choice may be made from: a bound or
// automatic one, never a missing or retyped one.
func (r Result) ControlGroup() string {
	if r.PrimaryGroupStatus == PrimaryGroupBound || r.PrimaryGroupStatus == PrimaryGroupAuto {
		return r.PrimaryGroup
	}
	return ""
}

// resolvePrimaryGroup derives the primary control group and its status
// strictly against the final post-override configuration. A saved group is
// bound only while it is a Selector, and is never swapped for another: a
// missing or retyped one stays as the user left it. With none saved, the
// target of the first top-level MATCH rule, the rule mihomo falls through
// to, is shown as automatic when it is a Selector; nothing deeper is
// searched and nothing else is guessed.
func resolvePrimaryGroup(saved *string, libraryTemplate bool, cfg catalog.Config) (string, string) {
	groupTypes := map[string]string{}
	for _, raw := range listOf(cfg["proxy-groups"]) {
		group := asMap(raw)
		name := text(group["name"])
		if name != "" {
			groupTypes[name] = strings.ToLower(strings.TrimSpace(text(group["type"])))
		}
	}
	if saved != nil && strings.TrimSpace(*saved) != "" {
		name := strings.TrimSpace(*saved)
		kind, exists := groupTypes[name]
		if !exists {
			return name, PrimaryGroupMissing
		}
		if kind != "select" {
			return name, PrimaryGroupInvalidType
		}
		return name, PrimaryGroupBound
	}
	if libraryTemplate && groupTypes[policy.TemplatePrimaryGroup] == "select" {
		return policy.TemplatePrimaryGroup, PrimaryGroupBound
	}
	if target := matchTarget(stringsOf(cfg["rules"])); groupTypes[target] == "select" {
		return target, PrimaryGroupAuto
	}
	return "", PrimaryGroupUnset
}

// matchTarget is the target of the first top-level MATCH rule; rules after
// it never match.
func matchTarget(rules []string) string {
	for _, rule := range rules {
		fields := strings.Split(rule, ",")
		if len(fields) >= 2 && strings.EqualFold(strings.TrimSpace(fields[0]), "MATCH") {
			return strings.TrimSpace(fields[1])
		}
	}
	return ""
}

// soloNode is the own node the library runs alone, or nil.
func soloNode(s catalog.Snapshot) *catalog.Node {
	if s.Profile.Kind != "library" || s.Profile.SoloNode == nil {
		return nil
	}
	for i, n := range s.Nodes {
		if n.ID == *s.Profile.SoloNode && n.OwnerProfile == s.Profile.ID {
			return &s.Nodes[i]
		}
	}
	return nil
}

func compose(s catalog.Snapshot, m ManagedSettings, options policy.EngineOptions) input {
	p := s.Profile
	own := []catalog.Node{}
	byID := make(map[int64]catalog.Node, len(s.Nodes))
	for _, n := range s.Nodes {
		byID[n.ID] = n
		if n.OwnerProfile == p.ID {
			own = append(own, n)
		}
	}
	sort.SliceStable(own, func(i, j int) bool {
		if own[i].SortOrder != own[j].SortOrder {
			return own[i].SortOrder < own[j].SortOrder
		}
		return own[i].ID < own[j].ID
	})
	additions := s.Additions
	source := p.RuleSource
	if p.Kind == "library" {
		if solo := soloNode(s); solo != nil {
			own = []catalog.Node{*solo}
			additions = nil
		} else {
			own = nil
			for _, id := range s.LibraryPicks {
				if n, ok := byID[id]; ok {
					own = append(own, n)
				}
			}
		}
	}

	in := input{baseExtra: p.BaseExtra, layers: s.Layers, additions: additions, managed: m}
	included := append([]catalog.Node{}, own...)
	ids := map[int64]bool{}
	for _, node := range own {
		ids[node.ID] = true
	}
	extraIDs := map[int64]bool{}
	for _, a := range additions {
		if a.Member.Node != nil {
			extraIDs[*a.Member.Node] = true
		}
	}
	for _, node := range s.Nodes {
		if extraIDs[node.ID] && !ids[node.ID] {
			included = append(included, node)
			ids[node.ID] = true
		}
	}
	names := map[string]bool{}
	build := func(n catalog.Node) genNode {
		id := n.ID
		name := displayName(n)
		names[name] = true
		if _, untrusted := n.MihomoSpec[catalog.ChainDNSKey]; untrusted {
			in.notes = append(in.notes, catalog.Issue{Layer: sourceLayer, Message: fmt.Sprintf("节点 %s 的原始配置自带 %s，已忽略", name, catalog.ChainDNSKey)})
		}
		xray, issue := policy.DecideEngine(n, options)
		return genNode{id: id, name: name, stale: n.Stale, spec: policy.EffectiveSpec(n), xray: xray, issue: issue}
	}
	for _, n := range included {
		in.nodes = append(in.nodes, build(n))
	}
	for start := 0; start < len(in.nodes); {
		// Gather a whole frontier before adding any matches, as ProfileRepo does.
		wanted := []string{}
		seen := map[string]bool{}
		for _, n := range in.nodes[start:] {
			dp := strings.TrimSpace(text(n.spec["dialer-proxy"]))
			if dp == "" || policy.Builtin(dp) || names[dp] || seen[dp] {
				continue
			}
			wanted = append(wanted, dp)
			seen[dp] = true
		}
		start = len(in.nodes)
		for _, target := range wanted {
			var match *catalog.Node
			for i := range s.Nodes {
				n := &s.Nodes[i]
				if ids[n.ID] || n.MihomoSpec == nil && n.XrayOutbound == nil || displayName(*n) != target && n.UpstreamName != target {
					continue
				}
				if n.OwnerProfile == p.ID {
					match = n
					break
				}
				if match == nil || n.Source == "user" && match.Source != "user" {
					match = n
				}
			}
			if match != nil {
				ids[match.ID] = true
				in.nodes = append(in.nodes, build(*match))
			}
		}
	}
	if src := deref(source); strings.HasPrefix(src, "borrow:") {
		if s.Lender != nil {
			l := s.LenderLayers
			rules := policy.AppendRules(append(append([]string{}, l.PrependRules...), l.Rules...), l.AppendRules)
			lenderNodes := map[string]bool{}
			for _, n := range s.Nodes {
				if n.OwnerProfile == s.Lender.ID {
					lenderNodes[displayName(n)], lenderNodes[n.UpstreamName] = true, true
				}
			}
			groups, rules, warnings := policy.Borrow(l.Groups, rules, own, s.BorrowMap, lenderNodes)
			in.layers.Groups, in.layers.Rules = groups, rules
			in.layers.ProxyProviders, in.layers.RuleProviders = nil, l.RuleProviders
			in.baseExtra = catalog.Config{}
			if sub := s.Lender.BaseExtra["sub-rules"]; sub != nil {
				in.baseExtra["sub-rules"] = sub
			}
			in.notes = append([]catalog.Issue{{Layer: "借用", Message: fmt.Sprintf("规则借用自「%s」", s.Lender.Name)}}, warnings...)
			return in
		}
		in.notes = append(in.notes, catalog.Issue{Layer: "借用", Message: "被借用的订阅已不存在，改用内置模板「绕过大陆」"})
		fallback := defaultTemplate
		source = &fallback
	}
	if src := deref(source); strings.HasPrefix(src, "template:") {
		in.layers.Groups, in.layers.Rules, in.layers.RuleProviders = policy.Template(src, own)
		in.layers.ProxyProviders = nil
		in.baseExtra = nil
		in.libraryTemplate = p.Kind == "library"
	}
	return in
}

func displayName(n catalog.Node) string {
	if n.Remark != nil {
		return *n.Remark
	}
	return n.UpstreamName
}

func deref(p *string) string {
	if p != nil {
		return *p
	}
	return ""
}

func (in input) frozenJSON() catalog.Config {
	nodes := []catalog.Config{}
	for _, n := range in.nodes {
		var issue catalog.Config
		if e := n.issue; e != nil {
			issue = catalog.Config{"nodeId": e.NodeID, "backend": e.Backend, "stage": e.Stage, "code": e.Code, "resource": e.Resource, "field": e.Field, "usable": e.Usable}
		}
		nodes = append(nodes, catalog.Config{"id": n.id, "spec": n.spec, "displayName": n.name, "stale": n.stale, "xray": n.xray, "unavailable": issue})
	}
	groups := []catalog.Config{}
	for _, g := range in.layers.Groups {
		groups = append(groups, catalog.Config{"name": g.Name, "spec": g.Spec, "members": append([]catalog.Member{}, g.Members...)})
	}
	additions := []catalog.Config{}
	for _, a := range in.additions {
		additions = append(additions, catalog.Config{"id": a.ID, "groupName": a.GroupName, "member": a.Member, "head": a.Head})
	}
	l := in.layers
	base := in.baseExtra
	if base == nil {
		base = catalog.Config{}
	}
	if l.ProxyProviders == nil {
		l.ProxyProviders = map[string]catalog.Config{}
	}
	if l.RuleProviders == nil {
		l.RuleProviders = map[string]catalog.Config{}
	}
	return catalog.Config{
		"baseExtra": base, "notes": append([]catalog.Issue{}, in.notes...), "nodes": nodes, "groups": groups,
		"rules": append([]string{}, l.Rules...), "prependRules": append([]string{}, l.PrependRules...), "appendRules": append([]string{}, l.AppendRules...),
		"proxyProviders": l.ProxyProviders, "ruleProviders": l.RuleProviders, "additions": additions, "managed": in.managed,
	}
}
