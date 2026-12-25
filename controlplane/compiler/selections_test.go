package compiler

import (
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func selectionSnapshot(selections map[string]catalog.Selection) catalog.Snapshot {
	node := int64(1)
	auto := "Auto"
	return catalog.Snapshot{
		Profile: catalog.Profile{ID: 1, Kind: "local_yaml", Name: "p"},
		Nodes: []catalog.Node{{ID: 1, OwnerProfile: 1, Source: "yaml", Engine: "auto", UpstreamName: "HK",
			MihomoSpec: catalog.Config{"name": "HK", "type": "socks5", "server": "s.invalid", "port": int64(1080)}}},
		Layers: catalog.Layers{
			Groups: []catalog.Group{
				{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &node}, {Group: &auto}}},
				{Name: "Auto", Spec: catalog.Config{"type": "url-test", "url": "http://t.invalid"}, Members: []catalog.Member{{Node: &node}}},
				{Name: "Sub", Spec: catalog.Config{"type": "select", "use": []any{"sub"}}},
				{Name: "LB", Spec: catalog.Config{"type": "load-balance", "url": "http://t.invalid"}, Members: []catalog.Member{{Node: &node}}},
			},
			Rules:          []string{"MATCH,Main"},
			ProxyProviders: map[string]catalog.Config{"sub": {"type": "http", "url": "http://p.invalid/sub", "path": "./sub.yaml"}},
		},
		Selections: selections,
	}
}

func TestResolveSelectionsKeepsStaleChoices(t *testing.T) {
	node, missing := int64(1), int64(99)
	reject := "REJECT"
	r, err := Compile(t.Context(), selectionSnapshot(map[string]catalog.Selection{
		"Main":  {Member: catalog.Member{Builtin: &reject}},
		"Auto":  {Member: catalog.Member{Node: &node}, Fixed: true},
		"Sub":   {Member: catalog.Member{RuntimeProxy: &catalog.RuntimeProxyRef{Group: "Sub", Name: "sub-01"}}},
		"LB":    {Member: catalog.Member{Node: &missing}},
		"Ghost": {Member: catalog.Member{Node: &node}},
	}), Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	wantIntents := map[string]SelectionIntent{"Auto": {Member: "HK", Fixed: true}, "Sub": {Member: "sub-01", Runtime: true},
		"GLOBAL": {Member: "Main"}}
	if !reflect.DeepEqual(r.Selections, wantIntents) {
		t.Fatalf("selections = %+v, want %+v", r.Selections, wantIntents)
	}
	wantStale := []StaleSelection{
		{Group: "Ghost", Member: "HK", Reason: "group_missing"},
		{Group: "LB", Member: "node #99", Reason: "node_deleted"},
		{Group: "Main", Member: "REJECT", Reason: "member_missing"},
	}
	if !reflect.DeepEqual(r.StaleSelections, wantStale) {
		t.Fatalf("stale = %+v, want %+v", r.StaleSelections, wantStale)
	}
}

func TestPolicyGroupsOfflineCurrentSource(t *testing.T) {
	node := int64(1)
	cases := []struct {
		name       string
		selections map[string]catalog.Selection
		want       map[string][2]string
	}{
		{"nothing saved", nil, map[string][2]string{
			"Main": {"HK", "native_default"}, "Auto": {"", "auto_unknown"}, "Sub": {"", "provider_pending"}, "LB": {"", "none"}}},
		{"saved choices", map[string]catalog.Selection{
			"Main": {Member: catalog.Member{Group: ptr("Auto")}},
			"Auto": {Member: catalog.Member{Node: &node}, Fixed: true},
			"LB":   {Member: catalog.Member{Node: &node}},
		}, map[string][2]string{
			"Main": {"Auto", "saved"}, "Auto": {"HK", "fixed"}, "Sub": {"", "provider_pending"}, "LB": {"", "none"}}},
		{"an unpinned remembered choice is no current member", map[string]catalog.Selection{
			"Auto": {Member: catalog.Member{Node: &node}},
		}, map[string][2]string{
			"Main": {"HK", "native_default"}, "Auto": {"", "auto_unknown"}, "Sub": {"", "provider_pending"}, "LB": {"", "none"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Compile(t.Context(), selectionSnapshot(tc.selections), Options{})
			if err != nil || r.Error != nil {
				t.Fatalf("compile: %v %v", err, r.Error)
			}
			got := map[string][2]string{}
			for _, g := range r.PolicyGroups() {
				got[g.Name] = [2]string{g.Current, g.CurrentSource}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("groups = %v, want %v", got, tc.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// A runtime proxy chosen from provider A never resolves to the
// proxy of the same name in provider B once its group draws from B; one
// without a recorded provider resolves by name in its group.
func TestRuntimeProxyKeepsItsProvider(t *testing.T) {
	fromA := catalog.Selection{Member: catalog.Member{RuntimeProxy: &catalog.RuntimeProxyRef{Group: "Sub", Name: "JP01", ProviderKind: "proxy", Provider: "a"}}}
	byName := catalog.Selection{Member: catalog.Member{RuntimeProxy: &catalog.RuntimeProxyRef{Group: "Sub", Name: "JP01"}}}
	for _, tc := range []struct {
		name      string
		use       []any
		selection catalog.Selection
		stale     string
		provider  string
	}{
		{"same provider", []any{"a"}, fromA, "", "a"},
		{"source changed to B", []any{"b"}, fromA, "provider_changed", ""},
		{"B added beside A", []any{"a", "b"}, fromA, "", "a"},
		{"no recorded provider", []any{"b"}, byName, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := selectionSnapshot(map[string]catalog.Selection{"Sub": tc.selection})
			snap.Layers.Groups[2].Spec = catalog.Config{"type": "select", "use": tc.use}
			snap.Layers.ProxyProviders = map[string]catalog.Config{
				"a": {"type": "http", "url": "http://p.invalid/a", "path": "./a.yaml"},
				"b": {"type": "http", "url": "http://p.invalid/b", "path": "./b.yaml"},
			}
			r, err := Compile(t.Context(), snap, Options{})
			if err != nil || r.Error != nil {
				t.Fatalf("compile: %v %v", err, r.Error)
			}
			if tc.stale == "" {
				if r.Selections["Sub"] != (SelectionIntent{Member: "JP01", Runtime: true, Provider: tc.provider}) || len(r.StaleSelections) != 0 {
					t.Fatalf("selections %+v, stale %+v", r.Selections, r.StaleSelections)
				}
				return
			}
			want := []StaleSelection{{Group: "Sub", Member: "JP01", Reason: tc.stale}}
			if _, ok := r.Selections["Sub"]; ok || !reflect.DeepEqual(r.StaleSelections, want) {
				t.Fatalf("selections %+v, stale %+v", r.Selections, r.StaleSelections)
			}
		})
	}
}

// T12a/T12b: with no primary group saved, the target of the first top-level
// MATCH rule, or the group it shares with others, is shown as automatic when
// it is a select group;
// DIRECT, an automatic group, a missing group or no MATCH leave it unset;
// a saved group that is gone stays missing and is never replaced.
func TestPrimaryGroupFromTheFirstMatch(t *testing.T) {
	gone := "Gone"
	for _, tc := range []struct {
		name   string
		saved  *string
		rules  []string
		group  string
		status string
	}{
		{"select target", nil, []string{"MATCH,Main"}, "Main", PrimaryGroupAuto},
		{"lowercase match", nil, []string{" match , Main "}, "Main", PrimaryGroupAuto},
		{"DIRECT", nil, []string{"MATCH,DIRECT"}, "", PrimaryGroupUnset},
		{"url-test target", nil, []string{"MATCH,Auto"}, "", PrimaryGroupUnset},
		{"missing target", nil, []string{"MATCH,Nowhere"}, "", PrimaryGroupUnset},
		{"no MATCH", nil, []string{"DOMAIN,example.invalid,Main"}, "", PrimaryGroupUnset},
		{"only the first MATCH", nil, []string{"MATCH,DIRECT", "MATCH,Main"}, "", PrimaryGroupUnset},
		{"saved and deleted", &gone, []string{"MATCH,Main"}, "Gone", PrimaryGroupMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := selectionSnapshot(nil)
			snap.Profile.PrimaryGroup = tc.saved
			snap.Layers.Rules = tc.rules
			r, err := Compile(t.Context(), snap, Options{})
			if err != nil || r.Error != nil {
				t.Fatalf("compile: %v %v", err, r.Error)
			}
			if r.PrimaryGroup != tc.group || r.PrimaryGroupStatus != tc.status {
				t.Fatalf("primary = %q (%q), want %q (%q)", r.PrimaryGroup, r.PrimaryGroupStatus, tc.group, tc.status)
			}
		})
	}
	// Each service, and the group MATCH names, starts on one shared group:
	// that is the one to control. A group only MATCH's own starts on is not.
	direct, hub, fallthru, hk := "DIRECT", "Hub", "Final", int64(1)
	node, shared := catalog.Member{Node: &hk}, catalog.Member{Group: &hub}
	selector := func(name string, members ...catalog.Member) catalog.Group {
		return catalog.Group{Name: name, Spec: catalog.Config{"type": "select"}, Members: members}
	}
	for _, tc := range []struct {
		name   string
		groups []catalog.Group
		rules  []string
		want   string
	}{
		{"services share a group", []catalog.Group{selector("Google", shared, node), selector("Chat", shared, node)}, []string{"DOMAIN,g.invalid,Google", "DOMAIN,c.invalid,Chat"}, hub},
		{"a rule names the shared group", nil, []string{"DOMAIN,g.invalid,Hub"}, hub},
		{"only MATCH starts there", nil, []string{"DOMAIN,g.invalid,DIRECT"}, fallthru},
		{"rules prefer the MATCH group", []catalog.Group{selector("Google", shared)}, []string{"DOMAIN,a.invalid,Final", "DOMAIN,b.invalid,Final"}, fallthru},
	} {
		snap := selectionSnapshot(nil)
		snap.Layers.Groups = append(tc.groups, selector(hub, catalog.Member{Builtin: &direct}, node), selector(fallthru, shared, node))
		snap.Layers.Rules = append(tc.rules, "MATCH,"+fallthru)
		r, err := Compile(t.Context(), snap, Options{})
		if err != nil || r.Error != nil || r.PrimaryGroup != tc.want || r.AutoGroup != tc.want || r.PrimaryGroupStatus != PrimaryGroupAuto {
			t.Errorf("%s: %v %v %q (%q), want %q", tc.name, err, r.Error, r.PrimaryGroup, r.PrimaryGroupStatus, tc.want)
		}
	}
	// An override that changes the first MATCH decides.
	snap := selectionSnapshot(nil)
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "yaml_merge", Content: "rules:\n  - MATCH,Sub\n"}}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil || r.PrimaryGroup != "Sub" || r.PrimaryGroupStatus != PrimaryGroupAuto {
		t.Fatalf("overridden MATCH: %v %v %q (%q)", err, r.Error, r.PrimaryGroup, r.PrimaryGroupStatus)
	}
}
