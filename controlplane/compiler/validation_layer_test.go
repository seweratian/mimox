package compiler

import (
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// TestCompilerLeavesTopologyToTheEngine: an external profile's group
// topology and rule targets are mihomo's to check (§5.3, v1.2 §3.3 ③④).
// The compiler passes them through as the source has them and keeps only
// the checks about what MimoX itself generates.
func TestCompilerLeavesTopologyToTheEngine(t *testing.T) {
	str := func(s string) *string { return &s }
	node := func(id int64) *int64 { return &id }
	groups := []catalog.Group{
		{Name: "A", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Group: str("B")}}},
		{Name: "B", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Group: str("A")}, {Node: node(1)}}},
		{Name: "Empty", Spec: catalog.Config{"type": "select"}},
		{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Group: str("Missing")}, {Node: node(1)}}},
	}
	snap := chainedSnapshot(groups, socksNode(1, "N", false))
	snap.Layers.Rules = []string{"DOMAIN,example.com,Nowhere", "MATCH,Sel"}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("the compiler rejected a topology question: %v %v", err, r.Error)
	}
	got := map[string][]string{}
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		g := asMap(raw)
		got[text(g["name"])] = stringsOf(g["proxies"])
	}
	want := map[string][]string{"A": {"B"}, "B": {"A", "N"}, "Empty": {}, "Sel": {"Missing", "N"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want them as the source has them: %v", got, want)
	}
	if rules := stringsOf(r.Config["rules"]); !reflect.DeepEqual(rules, snap.Layers.Rules) {
		t.Fatalf("rules = %v", rules)
	}

	// What MimoX generates stays its own to check.
	dup := chainedSnapshot([]catalog.Group{{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: node(1)}}}}, socksNode(1, "N", false))
	dup.Overrides = []catalog.Override{{Kind: "visual", Content: `appendProxies: [{name: Sel, type: socks5, server: s.invalid, port: 1}]`}}
	if r, err := Compile(t.Context(), dup, Options{}); err != nil || r.Error == nil {
		t.Fatalf("an override that names a proxy like a group compiled: %v", err)
	}
	vpn := catalog.Node{ID: 1, MihomoSpec: catalog.Config{"name": "V", "type": "openvpn", "server": "vpn.invalid", "port": int64(1194)}}
	noAuth := chainedSnapshot([]catalog.Group{{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: node(1)}}}}, vpn)
	if r, err := Compile(t.Context(), noAuth, Options{}); err != nil || r.Error == nil {
		t.Fatalf("an OpenVPN node without auth compiled: %v", err)
	}
}
