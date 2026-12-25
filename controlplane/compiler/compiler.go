// Package compiler composes a frozen catalog snapshot into a semantic plan.
// It runs independently of platform hosts and engine binaries.
package compiler

import (
	"cmp"
	"context"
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
	overrideLayer    = "覆写"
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

// DefaultManagedSettings are the settings of a new installation.
func DefaultManagedSettings() ManagedSettings {
	return ManagedSettings{MixedPort: 7890, IPv6: true, Mode: "rule", TunStack: "gvisor", TunMtu: 1500, Sniffer: true, Advanced: catalog.Config{}}
}

// Options freezes the managed settings and the script runner of one compile.
type Options struct {
	// SoloRules is the rule source of a library that runs one own node
	// alone: a template, or SoloRulesLibrary. Empty means bypass_cn.
	SoloRules string
	Managed   *ManagedSettings
	Script    ScriptRunner
}

// SoloRulesLibrary keeps the library's own rule source for a solo node.
const SoloRulesLibrary = "library"

const defaultTemplate = "template:bypass_cn"

// PrimaryGroupStatus values reported by Compile.
const (
	PrimaryGroupBound = "bound"
	// PrimaryGroupAuto is a profile that names no primary group, shown on
	// the Selector its rules lead to (sharedGroup) until the user binds one.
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
	PrimaryGroup       string
	PrimaryGroupStatus string
	// AutoGroup is the control group while the profile binds none. HonorsBinding
	// reports whether a binding counts: a lone node under its own rules has
	// no use for it.
	AutoGroup       string
	HonorsBinding   bool
	PlanID          *string
	Plan            catalog.Config
	Bindings        catalog.Config
	Unbound         []string
	Config          catalog.Config
	Layer           *string
	Error           *string
	Nodes           []string
	Groups          []string
	Rules           []string
	Selections      map[string]SelectionIntent
	StaleSelections []StaleSelection
	Warnings        []catalog.Issue
	EngineIssues    []policy.EngineIssue
	ChainDNS        []ChainDNSEntry // what each chain DNS setting produced
	NameByNodeID    map[int64]string
	NodeIDByName    map[string]int64
	XrayRunIDs      []int64
	ScriptOutput    map[int64][]string // OverrideResult.Output, also when one failed
}

type genNode struct {
	id         int64
	name       string
	upstream   string // the source's own name, which its rules use
	stale      bool
	spec, xray catalog.Config
	issue      *policy.EngineIssue
}

type input struct {
	baseExtra catalog.Config
	nodes     []genNode
	layers    catalog.Layers
	additions []catalog.Addition
	notes     []catalog.Issue
	managed   ManagedSettings
	template  bool // runs a built-in rule template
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
	ownRules := solo != nil && options.SoloRules != SoloRulesLibrary
	if ownRules {
		rules := cmp.Or(options.SoloRules, defaultTemplate)
		snapshot.Profile.RuleSource, snapshot.Profile.PrimaryGroup = &rules, nil
	}
	in := compose(snapshot, m, false)
	r := Result{
		Unbound: []string{}, Nodes: []string{}, Groups: []string{}, Rules: []string{},
		Selections: map[string]SelectionIntent{}, StaleSelections: []StaleSelection{},
		Warnings: append([]catalog.Issue{}, in.notes...), EngineIssues: []policy.EngineIssue{},
		NameByNodeID: map[int64]string{}, NodeIDByName: map[string]int64{}, ChainDNS: []ChainDNSEntry{},
	}
	g := generation{out: &r}
	g.generate(in)
	if len(g.errors) > 0 {
		layer, message := staticLayer, strings.Join(g.errors, "\n")
		r.Layer, r.Error = &layer, &message
		return r, nil
	}
	if len(snapshot.Overrides) > 0 {
		overridden, err := applyOverrides(ctx, g.config, snapshot.Overrides, snapshot.Profile.Name, options.Script)
		r.ScriptOutput = overridden.Output
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			layer, message := overrideLayer, err.Error()
			r.Layer, r.Error = &layer, &message
			return r, nil
		}
		for _, note := range overridden.Notes {
			g.warn(overrideLayer, "%s", note)
		}
		g.finalize(overridden.Config)
		if len(g.errors) > 0 {
			layer, message := finalLayer, strings.Join(g.errors, "\n")
			r.Layer, r.Error = &layer, &message
			return r, nil
		}
	}
	g.dropLostRules()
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
	bound := asMap(cloneJSON(applyManaged(g.config, m, g.plugin)))
	plan, err := ExtractPlan(bound, g.xray)
	if err != nil {
		return Result{}, fmt.Errorf("extract plan: %w", err)
	}
	r.PlanID, r.Plan, r.Bindings, r.Unbound = &plan.ID, plan.Body, plan.Bindings, plan.Unbound
	r.Config = bound
	r.Nodes = slices.DeleteFunc(objectNames(bound["proxies"]), func(name string) bool { return g.fronts[name] })
	r.Groups = objectNames(bound["proxy-groups"])
	r.Rules = stringsOf(bound["rules"])
	r.AutoGroup, _ = resolvePrimaryGroup(nil, in.template, r.Config)
	r.HonorsBinding = !ownRules
	r.PrimaryGroup, r.PrimaryGroupStatus = resolvePrimaryGroup(snapshot.Profile.PrimaryGroup, in.template, r.Config)
	g.resolveSelections(snapshot.Selections)
	r.defaultGlobal()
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
// missing or retyped one stays as the user left it. With none saved, a
// built-in template is bound to its own entry group; for other rules, the
// target of the first top-level MATCH rule, the rule mihomo falls through
// to, is shown as automatic when it is a Selector, or the group it shares
// with the others (sharedGroup).
func resolvePrimaryGroup(saved *string, template bool, cfg catalog.Config) (string, string) {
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
	if template && groupTypes[policy.TemplatePrimaryGroup] == "select" {
		return policy.TemplatePrimaryGroup, PrimaryGroupBound
	}
	if target := matchTarget(stringsOf(cfg["rules"])); groupTypes[target] == "select" {
		return sharedGroup(target, groupTypes, cfg), PrimaryGroupAuto
	}
	return "", PrimaryGroupUnset
}

// sharedGroup follows a Selector to the one it starts on, while more groups
// and rules lead there. Subscriptions with a group per service start each of
// them, and the one MATCH names, on one shared group: a node chosen in the
// MATCH group alone would leave every service where the shared group points,
// often DIRECT. A region group that only this Selector starts on is not
// shared.
func sharedGroup(name string, groupTypes map[string]string, cfg catalog.Config) string {
	first, uses := map[string]string{}, map[string]int{}
	for _, raw := range listOf(cfg["proxy-groups"]) {
		group := asMap(raw)
		if members := stringsOf(group["proxies"]); len(members) > 0 {
			first[text(group["name"])] = members[0]
			uses[members[0]]++
		}
	}
	for _, rule := range stringsOf(cfg["rules"]) {
		fields := strings.Split(rule, ",")
		if strings.EqualFold(strings.TrimSpace(fields[0]), "MATCH") {
			break
		}
		for _, field := range fields[1:] {
			uses[strings.TrimSpace(field)]++
		}
	}
	for {
		next := first[name]
		if groupTypes[next] != "select" || uses[next] < 2 || uses[next] <= uses[name] {
			return name
		}
		name = next
	}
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

// compose gathers what one compile generates from. anyEngine lets a node
// locked to a backend that cannot run it use the other.
func compose(s catalog.Snapshot, m ManagedSettings, anyEngine bool) input {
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
		name := displayName(n)
		names[name] = true
		if _, untrusted := n.MihomoSpec[catalog.ChainDNSKey]; untrusted {
			in.notes = append(in.notes, catalog.Issue{Layer: sourceLayer, Message: fmt.Sprintf("节点 %s 的原始配置自带 %s，已忽略", name, catalog.ChainDNSKey)})
		}
		if anyEngine {
			n.Engine = "auto"
		}
		xray, issue := policy.DecideEngine(n)
		return genNode{id: n.ID, name: name, upstream: n.UpstreamName, stale: n.Stale, spec: policy.EffectiveSpec(n), xray: xray, issue: issue}
	}
	for _, n := range included {
		in.nodes = append(in.nodes, build(n))
	}
	for start := 0; start < len(in.nodes); {
		// Gather a whole frontier before adding any matches.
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
			groups, rules, sub, warnings := policy.Borrow(l.Groups, rules, asMap(s.Lender.BaseExtra["sub-rules"]), own, s.BorrowMap, lenderNodes)
			in.layers.Groups, in.layers.Rules = groups, rules
			in.layers.ProxyProviders, in.layers.RuleProviders = nil, l.RuleProviders
			in.baseExtra = catalog.Config{}
			if sub != nil {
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
		in.template = true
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
