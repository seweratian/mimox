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
	wantIntents := map[string]SelectionIntent{"Auto": {Member: "HK", Fixed: true}, "Sub": {Member: "sub-01"}}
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
