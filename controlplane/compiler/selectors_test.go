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

func TestSelectorsFollowsSharedMasterGroupFromMatch(t *testing.T) {
	fallback := "🐟 漏网之鱼"
	groups := []any{
		map[string]any{"type": "select", "name": "♻️ 手动切换", "proxies": []any{"DIRECT", "HK-1", "JP-1"}},
		map[string]any{"type": "select", "name": "🔎 Google", "proxies": []any{"♻️ 手动切换", "DIRECT", "HK-1", "JP-1"}},
		map[string]any{"type": "select", "name": fallback, "proxies": []any{"♻️ 手动切换", "DIRECT", "HK-1", "JP-1"}},
	}
	result := Result{MatchTarget: &fallback, Config: map[string]any{"proxy-groups": groups}}
	_, target := result.Selectors()
	if target != "♻️ 手动切换" {
		t.Fatalf("expected shared master selector ♻️ 手动切换, got %q", target)
	}
}

func TestHardenRespectRulesDNSAddsDoHForPlainUDPResolvers(t *testing.T) {
	cfg := catalog.Config{
		"dns": catalog.Config{
			"enable":        true,
			"respect-rules": true,
			"fallback":      []any{"1.1.1.1", "8.8.8.8"},
			"nameserver-policy": catalog.Config{
				"geosite:gfw": []any{"1.1.1.1", "8.8.8.8"},
				"geosite:cn":  []any{"223.5.5.5"},
			},
		},
	}
	hardenRespectRulesDNS(cfg)
	dns := asMap(cfg["dns"])
	fb := stringsOf(dns["fallback"])
	if len(fb) != 4 || fb[2] != "https://1.1.1.1/dns-query" || fb[3] != "https://8.8.8.8/dns-query" {
		t.Fatalf("unexpected hardened fallback: %v", fb)
	}
	gfw := stringsOf(asMap(dns["nameserver-policy"])["geosite:gfw"])
	if len(gfw) != 4 || gfw[2] != "https://1.1.1.1/dns-query" {
		t.Fatalf("unexpected hardened geosite:gfw policy: %v", gfw)
	}
	cn := stringsOf(asMap(dns["nameserver-policy"])["geosite:cn"])
	if len(cn) != 1 || cn[0] != "223.5.5.5" {
		t.Fatalf("unexpected cn policy change: %v", cn)
	}
}
