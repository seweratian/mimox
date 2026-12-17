package compiler

import (
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// planOf is a compiled config with the given groups of each type.
func planOf(byType map[string]map[string][]string) Result {
	var groups []any
	for kind, set := range byType {
		for name, members := range set {
			proxies := make([]any, len(members))
			for i, m := range members {
				proxies[i] = m
			}
			groups = append(groups, map[string]any{"name": name, "type": kind, "proxies": proxies})
		}
	}
	return Result{Config: catalog.Config{"proxy-groups": groups}}
}

// T9: from the primary group the shortest path through select groups,
// nothing off it; an unreachable node is reported, not guessed. Without a
// primary group, the one select group holding the node directly, never a
// guess between several.
func TestPreferredExit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		selectors  map[string][]string
		root, leaf string
		want       PreferredExit
	}{
		{"direct member", map[string][]string{"节点选择": {"自动选择", "Own-JP", "DIRECT"}}, "节点选择", "Own-JP",
			PreferredExit{Selections: map[string]SelectionIntent{"节点选择": {Member: "Own-JP"}}}},
		{"nested", map[string][]string{"Main": {"DIRECT", "Region"}, "Region": {"Main", "US", "JP"}}, "Main", "JP",
			PreferredExit{Selections: map[string]SelectionIntent{"Region": {Member: "JP"}, "Main": {Member: "Region"}}}},
		{"unreachable", map[string][]string{"Main": {"DIRECT", "Region"}, "Region": {"US"}}, "Main", "SG",
			PreferredExit{Group: "Main", Code: "PreferredNodeUnapplied", Reason: "not_reachable"}},
		{"one direct holder", map[string][]string{"国内直连": {"DIRECT", "代理出口"}, "代理出口": {"自动测速", "Own-JP", "DIRECT"}}, "", "Own-JP",
			PreferredExit{Selections: map[string]SelectionIntent{"代理出口": {Member: "Own-JP"}}}},
		{"several holders", map[string][]string{"出口A": {"DIRECT", "Own-JP"}, "出口B": {"DIRECT", "Own-JP"}}, "", "Own-JP",
			PreferredExit{Code: "PreferredNodeAmbiguous", Reason: "ambiguous"}},
	} {
		if got := planOf(map[string]map[string][]string{"select": tc.selectors}).preferredExit(tc.root, tc.leaf); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// T9b: the same groups as session's TestGlobePathPinsTheAutoGroups give the
// same path the globe takes, with the url-test group on it pinned; without
// a primary group an auto group never counts as a direct holder.
func TestPreferredExitTakesTheGlobesPath(t *testing.T) {
	r := planOf(map[string]map[string][]string{
		"select":   {"Main": {"DIRECT", "Asia", "Region"}, "Asia": {"Fast", "HK"}, "Region": {"Japan", "US"}},
		"url-test": {"Fast": {"JP-1", "HK-1"}, "Japan": {"JP-1"}}})
	want := map[string]SelectionIntent{"Fast": {Member: "JP-1", Fixed: true}, "Asia": {Member: "Fast"}, "Main": {Member: "Asia"}}
	if got := r.preferredExit("Main", "JP-1"); !reflect.DeepEqual(got, PreferredExit{Selections: want}) {
		t.Fatalf("from Main = %+v", got)
	}
	if got := r.preferredExit("", "JP-1"); got.Reason != "primary_unbound" || got.Selections != nil {
		t.Fatalf("unbound = %+v", got)
	}
}

// T9c: a path through fallback groups pins each of them, and a url-test
// group under a fallback too; the select groups on it are set, never
// pinned; a load-balance group is never on a path.
func TestPreferredExitThroughFallbackGroups(t *testing.T) {
	for _, tc := range []struct {
		name   string
		groups map[string]map[string][]string
		want   map[string]SelectionIntent
	}{
		{"select, fallback, url-test", map[string]map[string][]string{
			"select": {"Main": {"DIRECT", "Backup"}}, "fallback": {"Backup": {"Fast", "US"}}, "url-test": {"Fast": {"HK-1", "JP-1"}}},
			map[string]SelectionIntent{"Fast": {Member: "JP-1", Fixed: true}, "Backup": {Member: "Fast", Fixed: true}, "Main": {Member: "Backup"}}},
		{"select, fallback", map[string]map[string][]string{
			"select": {"Main": {"DIRECT", "Backup"}}, "fallback": {"Backup": {"US", "JP-1"}}},
			map[string]SelectionIntent{"Backup": {Member: "JP-1", Fixed: true}, "Main": {Member: "Backup"}}},
		{"fallback in fallback", map[string]map[string][]string{
			"select": {"Main": {"DIRECT", "Outer"}}, "fallback": {"Outer": {"US", "Inner"}, "Inner": {"HK-1", "JP-1"}}},
			map[string]SelectionIntent{"Inner": {Member: "JP-1", Fixed: true}, "Outer": {Member: "Inner", Fixed: true}, "Main": {Member: "Outer"}}},
		{"load-balance passed over", map[string]map[string][]string{
			"select": {"Main": {"Balance", "Region"}, "Region": {"US", "JP-1"}}, "load-balance": {"Balance": {"JP-1"}}},
			map[string]SelectionIntent{"Region": {Member: "JP-1"}, "Main": {Member: "Region"}}},
	} {
		if got := planOf(tc.groups).preferredExit("Main", "JP-1"); !reflect.DeepEqual(got, PreferredExit{Selections: tc.want}) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// Compile asks for the preferred node only from a bound or automatic
// primary group.
func TestControlGroup(t *testing.T) {
	for status, want := range map[string]string{PrimaryGroupBound: "Main", PrimaryGroupAuto: "Main", PrimaryGroupMissing: "", PrimaryGroupInvalidType: "", PrimaryGroupUnset: ""} {
		if got := (Result{PrimaryGroup: "Main", PrimaryGroupStatus: status}).ControlGroup(); got != want {
			t.Errorf("%s: %q", status, got)
		}
	}
}
