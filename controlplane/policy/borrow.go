// Package policy derives effective rules and backend decisions from catalog values.
package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

const (
	asIs       = "as_is"
	allNodes   = "all_nodes"
	followMain = "follow_main"
	pick       = "pick"
)

var nodeSelectors = []string{"use", "filter", "exclude-filter", "exclude-type", "include-all", "include-all-proxies", "include-all-providers"}
var autoKeys = []string{"url", "interval", "tolerance", "lazy", "timeout", "max-failed-times", "strategy", "expected-status"}

func groupRef(name string) catalog.Member   { return catalog.Member{Group: &name} }
func builtInRef(name string) catalog.Member { return catalog.Member{Builtin: &name} }
func nodeRef(id int64) catalog.Member       { return catalog.Member{Node: &id} }

// Builtin reports whether name is an engine-provided outbound.
func Builtin(name string) bool { return catalog.BuiltinProxy(name) }

// Terminal reports whether rule is an unconditional MATCH rule.
func Terminal(rule string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(rule)), "MATCH,")
}

// Unreachable counts the rules after the first terminal rule: they never
// match.
func Unreachable(rules []string) int {
	if i := slices.IndexFunc(rules, Terminal); i >= 0 {
		return len(rules) - i - 1
	}
	return 0
}

// AppendRules inserts appended immediately before the first terminal rule.
func AppendRules(base, appended []string) []string {
	index := slices.IndexFunc(base, Terminal)
	if index < 0 {
		index = len(base)
	}
	out := make([]string, 0, len(base)+len(appended))
	out = append(out, base[:index]...)
	out = append(out, appended...)
	return append(out, base[index:]...)
}

// RuleTarget extracts the outbound target, when the rule declares one.
func RuleTarget(rule string) *string {
	parts := strings.Split(rule, ",")
	index := targetIndex(parts)
	if index < 0 {
		return nil
	}
	target := strings.TrimSpace(parts[index])
	return &target
}

// RenameRuleTarget is rule with its target, when it declares one, renamed.
func RenameRuleTarget(rule string, rename func(string) string) string {
	target := RuleTarget(rule)
	if target == nil {
		return rule
	}
	if name := rename(*target); name != *target {
		return replaceRuleTarget(rule, name)
	}
	return rule
}

func replaceRuleTarget(rule, target string) string {
	parts := strings.Split(rule, ",")
	index := targetIndex(parts)
	if index < 0 {
		return rule
	}
	parts[index] = target
	return strings.Join(parts, ",")
}

// targetIndex is where mihomo's ParseRulePayload reads the outbound of a rule
// split at its commas, or -1. A payload that may hold commas itself leaves the
// target last; names may hold parentheses, so those do not mark its end.
func targetIndex(parts []string) int {
	index := 2
	switch strings.ToUpper(strings.TrimSpace(parts[0])) {
	case "MATCH":
		index = 1
	case "SUB-RULE":
		return -1
	case "AND", "OR", "NOT":
		index = len(parts) - 1
		if !strings.HasSuffix(strings.TrimSpace(parts[index-min(index, 1)]), ")") {
			return -1 // the last part still belongs to the conditions
		}
	case "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		index = max(index, len(parts)-1)
	}
	if index >= len(parts) {
		return -1
	}
	return index
}

func groupChildren(g catalog.Group) []string {
	var children []string
	for _, m := range g.Members {
		if m.Node == nil && m.Group != nil {
			children = append(children, *m.Group)
		}
	}
	return children
}

func hasAirportNodes(g catalog.Group) bool {
	for _, m := range g.Members {
		if m.Node != nil {
			return true
		}
	}
	for _, key := range []string{"use", "include-all", "include-all-proxies", "include-all-providers"} {
		value := g.Spec[key]
		if value == true || len(listValue(value)) > 0 {
			return true
		}
	}
	return false
}

func mainGroup(lender []catalog.Group, groups map[string]catalog.Group, rules []string) *string {
	for _, r := range rules {
		if !Terminal(r) {
			continue
		}
		target := RuleTarget(r)
		if target == nil {
			break
		}
		if _, ok := groups[*target]; !ok {
			break
		}
		seen := map[string]bool{}
		queue := []string{*target}
		for i := 0; i < len(queue); i++ {
			name := queue[i]
			if seen[name] {
				continue
			}
			seen[name] = true
			group, ok := groups[name]
			if !ok {
				continue
			}
			if hasAirportNodes(group) {
				return &name
			}
			queue = append(queue, groupChildren(group)...)
		}
		return target
	}
	for _, g := range lender {
		if hasAirportNodes(g) {
			return &g.Name
		}
	}
	if len(lender) == 0 {
		return nil
	}
	return &lender[0].Name
}

func reachable(groups map[string]catalog.Group, main *string) map[string]bool {
	seen := map[string]bool{}
	if main == nil {
		return seen
	}
	stack := []string{*main}
	for len(stack) > 0 {
		name := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[name] {
			continue
		}
		seen[name] = true
		stack = append(stack, groupChildren(groups[name])...)
	}
	return seen
}

// Borrow replaces lender nodes while retaining built-ins, valid subgroups, and rules.
// A rule aimed straight at one of lenderNodes, which borrowing takes away,
// is aimed at the lender's main group instead and says so; any other
// target is kept as written, for the engine's check to judge. The lender's
// subRules, lists of rules by name, are treated the same.
func Borrow(lender []catalog.Group, rules []string, subRules catalog.Config, own []catalog.Node, stored map[string]catalog.BorrowEntry, lenderNodes map[string]bool) ([]catalog.Group, []string, catalog.Config, []catalog.Issue) {
	byName := map[string]catalog.Group{}
	for _, g := range lender {
		byName[g.Name] = g
	}
	main := mainGroup(lender, byName, rules)
	underMain := reachable(byName, main)
	byID := map[int64]catalog.Node{}
	for _, n := range own {
		byID[n.ID] = n
	}

	out := make([]catalog.Group, 0, len(lender))
	var stripped []string
	for _, g := range lender {
		entry := stored[g.Name]
		mode := entry.Mode
		if entry.UserSet {
			switch mode {
			case asIs, allNodes, followMain, pick:
			default:
				mode = followMain
			}
		} else {
			switch {
			case !hasAirportNodes(g):
				mode = asIs
			case underMain[g.Name]:
				mode = allNodes
			default:
				mode = followMain
			}
		}
		if mode == followMain && (main == nil || underMain[g.Name]) {
			mode = allNodes
		}
		g.Spec = maps.Clone(g.Spec)
		if slices.ContainsFunc(nodeSelectors, func(key string) bool { return g.Spec[key] != nil }) {
			stripped = append(stripped, g.Name)
		}
		for _, key := range nodeSelectors {
			delete(g.Spec, key)
		}
		auto := g.Spec["type"] == "url-test" || g.Spec["type"] == "fallback" || g.Spec["type"] == "load-balance"
		var kept []catalog.Member
		firstNode := -1
		for _, member := range g.Members {
			if member.Node != nil {
				if firstNode < 0 {
					firstNode = len(kept)
				}
			} else {
				kept = append(kept, member)
			}
		}
		if firstNode < 0 {
			firstNode = len(kept)
		}
		switch mode {
		case asIs:
			g.Members = kept
		case followMain:
			if auto {
				g.Spec["type"] = "select"
				for _, key := range autoKeys {
					delete(g.Spec, key)
				}
			}
			original := g.Members
			g.Members = nil
			var defaultBuiltin *string
			if len(original) > 0 && original[0].Node == nil && original[0].Group == nil && original[0].Builtin != nil {
				defaultBuiltin = original[0].Builtin
				g.Members = append(g.Members, original[0])
			}
			g.Members = append(g.Members, groupRef(*main))
			for _, m := range kept {
				if m.Group != nil && *m.Group == *main || defaultBuiltin != nil && m.Group == nil && m.Builtin != nil && *m.Builtin == *defaultBuiltin {
					continue
				}
				g.Members = append(g.Members, m)
			}
		case allNodes, pick:
			g.Members = slices.Clone(kept[:firstNode])
			if mode == allNodes {
				for _, n := range own {
					if !auto || !n.Stale {
						g.Members = append(g.Members, nodeRef(n.ID))
					}
				}
			} else {
				for _, id := range entry.NodeIDs {
					if n, ok := byID[id]; ok && (!auto || !n.Stale) {
						g.Members = append(g.Members, nodeRef(id))
					}
				}
			}
			g.Members = append(g.Members, kept[firstNode:]...)
		}
		out = append(out, g)
	}

	redirected := 0
	redirect := func(target string) string {
		if _, groupExists := byName[target]; main != nil && !groupExists && lenderNodes[target] &&
			// A built-in, or the GLOBAL group mihomo adds when the source has
			// none, is still there once the lender's nodes are gone.
			!Builtin(target) && target != "GLOBAL" {
			redirected++
			return *main
		}
		return target
	}
	outRules := slices.Clone(rules)
	for i, r := range rules {
		outRules[i] = RenameRuleTarget(r, redirect)
	}
	outSub := maps.Clone(subRules)
	for name, list := range subRules {
		sub := slices.Clone(listValue(list))
		for i, r := range sub {
			if rule, ok := r.(string); ok {
				sub[i] = RenameRuleTarget(rule, redirect)
			}
		}
		outSub[name] = sub
	}

	var warnings []catalog.Issue
	if len(stripped) > 0 {
		warnings = append(warnings, catalog.Issue{Layer: "借用", Message: fmt.Sprintf("%s 原本按名称或 provider 选机场节点，借用时去掉了这些条件", strings.Join(stripped, "、"))})
	}
	if redirected > 0 {
		warnings = append(warnings, catalog.Issue{Layer: "借用", Message: fmt.Sprintf("%d 条规则直接指向机场节点，已改为「%s」", redirected, *main)})
	}
	return out, outRules, outSub, warnings
}
