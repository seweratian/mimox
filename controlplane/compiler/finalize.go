package compiler

import (
	"encoding/json"
	"math"
	"reflect"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

func (g *generation) finalize(config catalog.Config) {
	before, after := byProxyName(g.config), byProxyName(config)
	g.rewritten = map[int64]bool{}
	for _, n := range objectNames(g.config["proxies"]) {
		if id, ok := g.out.NodeIDByName[n]; ok && (after[n] == nil || !sameConfig(before[n], after[n])) {
			g.out.RewrittenNodeIDs = append(g.out.RewrittenNodeIDs, id)
			g.rewritten[id] = true
		}
	}
	g.config = config
	groups := objectNames(config["proxy-groups"])
	groupNames := map[string]bool{}
	for _, name := range groups {
		groupNames[name] = true
	}
	targets := map[string]bool{}
	for _, name := range append(objectNames(config["proxies"]), groups...) {
		if targets[name] || policy.Builtin(name) {
			g.fail("名称「%s」重复", name)
		}
		targets[name] = true
	}
	edges := map[string][]string{}
	for _, raw := range listOf(config["proxy-groups"]) {
		spec := asMap(raw)
		if spec == nil {
			continue
		}
		name := dartString(spec["name"])
		members := stringsOf(spec["proxies"])
		edges[name] = nil
		for _, member := range members {
			if groupNames[member] {
				edges[name] = append(edges[name], member)
			}
			if !policy.Builtin(member) && !targets[member] {
				g.fail("策略组「%s」引用了不存在的「%s」", name, member)
			}
		}
		if len(members) == 0 && !dynamicMembers(spec) {
			g.fail("策略组「%s」为空", name)
		}
	}
	g.checkCycles(groups, edges)
	g.out.MatchTarget = nil
	g.checkRules(stringsOf(config["rules"]), targets, finalLayer)
}

func byProxyName(config catalog.Config) map[string]catalog.Config {
	out := map[string]catalog.Config{}
	for _, raw := range listOf(config["proxies"]) {
		if spec := asMap(raw); spec != nil {
			out[dartString(spec["name"])] = spec
		}
	}
	return out
}

// Dart equality treats int and double values with the same numeric value as
// equal, even when their canonical JSON encodings differ.
func sameConfig(a, b any) bool {
	if x := asMap(a); x != nil {
		y := asMap(b)
		if y == nil || len(x) != len(y) {
			return false
		}
		for k, av := range x {
			bv, exists := y[k]
			if !exists || !sameConfig(av, bv) {
				return false
			}
		}
		return true
	}
	if x := listOf(a); x != nil {
		y := listOf(b)
		if y == nil || len(x) != len(y) {
			return false
		}
		for i, av := range x {
			if !sameConfig(av, y[i]) {
				return false
			}
		}
		return true
	}
	if reflect.DeepEqual(a, b) {
		return true
	}
	ai, aInt := integerValue(a)
	bi, bInt := integerValue(b)
	if aInt && bInt {
		return ai == bi
	}
	af, aFloat := floatValue(a)
	bf, bFloat := floatValue(b)
	if !aInt && !bInt && aFloat && bFloat {
		return af == bf
	}
	if !aInt && aFloat && bInt {
		return doubleEqualsInteger(af, bi)
	}
	return aInt && bFloat && doubleEqualsInteger(bf, ai)
}

func integerValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

func floatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func doubleEqualsInteger(f float64, n int64) bool {
	return f >= math.MinInt64 && f < -float64(math.MinInt64) && math.Trunc(f) == f && int64(f) == n
}
