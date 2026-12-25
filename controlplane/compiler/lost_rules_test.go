package compiler

import (
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestUserRulesTheProfileCannotServeAreLeftOut(t *testing.T) {
	seed := catalog.Node{ID: 1, UpstreamName: "Seed", Type: "socks5", MihomoSpec: catalog.Config{"name": "Seed", "type": "socks5", "server": "127.0.0.1", "port": int64(1)}}
	snap := frontSnapshot(seed)
	kept := []string{"DOMAIN,a.invalid,DIRECT", "DOMAIN,b.invalid,GLOBAL", "DOMAIN,c.invalid,Seed", "IP-CIDR,192.0.2.0/24,Added,no-resolve"}
	snap.Layers.PrependRules = append(slices.Clone(kept), "DOMAIN,lost.invalid,Elsewhere", "IP-CIDR,198.51.100.0/24,Elsewhere,no-resolve")
	snap.Layers.AppendRules = []string{"RULE-SET,gone,DIRECT"}
	// The group one rule names comes from an override.
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "visual", Name: "v", Content: `{"addGroups":[{"name":"Added","type":"select","proxies":["DIRECT"]}]}`}}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	for _, rule := range kept {
		if !slices.Contains(r.Rules, rule) {
			t.Errorf("%q is missing from %q", rule, r.Rules)
		}
	}
	var warned int
	for _, w := range r.Warnings {
		if strings.Contains(w.Message, "没有生效") {
			warned++
		}
	}
	if warned != 3 || slices.ContainsFunc(r.Rules, func(rule string) bool { return strings.Contains(rule, "Elsewhere") || strings.Contains(rule, "gone") }) {
		t.Fatalf("%d warnings %v, rules %q", warned, r.Warnings, r.Rules)
	}

	// The source's own bad rule stays, for mihomo to refuse by name.
	snap = frontSnapshot(seed)
	snap.Profile = catalog.Profile{ID: 1, Kind: "local", Name: "Local"}
	snap.Layers.Rules = []string{"DOMAIN,d.invalid,Nowhere"}
	if r, err := Compile(t.Context(), snap, Options{}); err != nil || !slices.Contains(r.Rules, "DOMAIN,d.invalid,Nowhere") {
		t.Fatalf("source rule: %v %q", err, r.Rules)
	}
}
