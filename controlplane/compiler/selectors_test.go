package compiler

import (
	"github.com/seweratian/mimox/controlplane/catalog"
	"testing"
)

func TestGlobalSelectorUsesMatchExitAndHonorsCustomGlobal(t *testing.T) {
	main := "Main"
	groups := []any{map[string]any{"type": "select", "name": "Domestic", "proxies": []any{"DIRECT", "Main"}}, map[string]any{"type": "select", "name": main, "proxies": []any{"vir jp", "us"}}}
	result := Result{MatchTarget: &main, Config: map[string]any{"proxy-groups": groups}}
	options, target := result.Selectors()
	if target != main || len(options[main]) != 2 {
		t.Fatal(options, target)
	}
	result.Config["proxy-groups"] = append(groups, map[string]any{"type": "select", "name": "GLOBAL"})
	if _, target = result.Selectors(); target != "" {
		t.Fatal("custom GLOBAL overridden")
	}
}

func TestLibraryPickerKeepsBorrowedPolicyAndAllPicks(t *testing.T) {
	snap := frontSnapshot(socksNode(1, "JP", false), socksNode(2, "US", false))
	snap.Nodes[0].UpstreamName = "JP"
	source := "borrow:3"
	snap.Profile.RuleSource = &source
	snap.Lender = &catalog.Profile{ID: 3, Kind: "subscription"}
	lenderID := int64(99)
	snap.LenderLayers = catalog.Layers{
		Groups:        []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &lenderID}}}},
		Rules:         []string{"RULE-SET,example,DIRECT", "MATCH,Main"},
		RuleProviders: map[string]catalog.Config{"example": {"type": "inline", "behavior": "classical", "payload": []any{"DOMAIN,example.invalid"}}},
	}
	for _, picks := range [][]int64{{2}, {2, 1}} {
		snap.LibraryPicks = picks
		r, err := Compile(t.Context(), snap, Options{LibraryPicker: true})
		if err != nil || r.Error != nil || len(r.Nodes) != 2 || len(r.Rules) != 2 || len(asMap(r.Config["rule-providers"])) != 1 || r.PreferredNode != "JP" {
			t.Fatalf("compiled %v %v %v %v %v", err, r.Error, r.Nodes, r.Rules, r.PreferredNode)
		}
		opts, root := r.Selectors()
		if root != "Main" || len(opts[root]) != 2 {
			t.Fatal(root, opts)
		}
	}
}
