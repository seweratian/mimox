package compiler

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

func TestSelectorOptionsReturnsSelectGroupsWithoutGuessing(t *testing.T) {
	main := "Main"
	groups := []any{
		map[string]any{"type": "select", "name": "Domestic", "proxies": []any{"DIRECT", "Main"}},
		map[string]any{"type": "select", "name": main, "proxies": []any{"vir jp", "us"}},
		map[string]any{"type": "url-test", "name": "Auto", "proxies": []any{"vir jp", "us"}},
	}
	result := Result{Config: map[string]any{"proxy-groups": groups}}
	options := result.SelectorOptions()
	if len(options) != 2 || len(options[main]) != 2 || len(options["Domestic"]) != 2 {
		t.Fatalf("unexpected selector options: %v", options)
	}
	if _, hasAuto := options["Auto"]; hasAuto {
		t.Fatalf("non-select group should not be in SelectorOptions: %v", options)
	}
	if autos := result.groupOptions("url-test", "fallback"); !reflect.DeepEqual(autos, map[string][]string{"Auto": {"vir jp", "us"}}) {
		t.Fatalf("auto groups = %v", autos)
	}
	// PolicyGroups must never synthesize GLOBAL when profile omits it.
	pg := result.PolicyGroups()
	for _, g := range pg {
		if g.Name == "GLOBAL" {
			t.Fatalf("offline PolicyGroups synthesized GLOBAL: %+v", pg)
		}
	}
}

// An own node the library runs alone takes MimoX's own rules and is the
// exit, whatever the library borrows or has chosen; SoloRulesLibrary keeps
// the borrowed ones. Without a solo node the whole library runs them.
func TestSoloNodeRunsAloneOnItsOwnRules(t *testing.T) {
	snap := frontSnapshot(socksNode(1, "JP", false), socksNode(2, "US", false))
	snap.Nodes[0].UpstreamName = "JP"
	solo, source, saved, direct, us := snap.Profile.SoloNode, "borrow:3", "Main", "DIRECT", int64(2)
	if solo == nil || *solo != 1 {
		t.Fatalf("fixture runs %v alone", solo)
	}
	snap.Profile.RuleSource, snap.Profile.PrimaryGroup = &source, &saved
	snap.Lender = &catalog.Profile{ID: 3, Kind: "subscription"}
	lenderID := int64(99)
	snap.LenderLayers = catalog.Layers{
		Groups:        []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Builtin: &direct}, {Node: &lenderID}}}},
		Rules:         []string{"RULE-SET,example,DIRECT", "MATCH,Main"},
		RuleProviders: map[string]catalog.Config{"example": {"type": "inline", "behavior": "classical", "payload": []any{"DOMAIN,example.invalid"}}},
	}
	snap.LibraryPicks = []int64{2, 1}
	snap.Selections = map[string]catalog.Selection{
		"Main": {Member: catalog.Member{Builtin: &direct}}, policy.TemplatePrimaryGroup: {Member: catalog.Member{Node: &us}}}
	for _, tc := range []struct {
		rules, primary string
		solo           *int64
		nodes          int
		exit           string
	}{
		{"", policy.TemplatePrimaryGroup, solo, 1, "JP"},
		{"template:global", policy.TemplatePrimaryGroup, solo, 1, "JP"},
		{SoloRulesLibrary, "Main", solo, 1, "JP"},
		{"", "Main", nil, 2, "DIRECT"},
	} {
		snap.Profile.SoloNode = tc.solo
		r, err := Compile(t.Context(), snap, Options{SoloRules: tc.rules})
		if err != nil || r.Error != nil || r.PrimaryGroup != tc.primary || r.PrimaryGroupStatus != PrimaryGroupBound {
			t.Fatalf("%+v: %v %v, primary %q (%s)", tc, err, r.Error, r.PrimaryGroup, r.PrimaryGroupStatus)
		}
		if len(r.Nodes) != tc.nodes || r.Selections[tc.primary].Member != tc.exit {
			t.Fatalf("%+v: nodes %v, choices %+v", tc, r.Nodes, r.Selections)
		}
		if tc.solo != nil && (r.Selections["GLOBAL"].Member != "JP" || len(r.StaleSelections) != 0) {
			t.Fatalf("%+v: choices %+v, stale %+v", tc, r.Selections, r.StaleSelections)
		}
		if tc.rules == "template:global" && !slices.Equal(r.Rules, []string{"MATCH," + policy.TemplatePrimaryGroup}) {
			t.Fatalf("rules = %v", r.Rules)
		}
	}
	// With no group chosen, the node still runs in the one MATCH names, and the
	// whole library waits for the user.
	snap.Profile.PrimaryGroup = nil
	other := snap.LenderLayers.Groups[0]
	other.Name = "Other"
	snap.LenderLayers.Groups = append(snap.LenderLayers.Groups, other)
	for _, tc := range []struct {
		solo                    *int64
		primary, status, member string
	}{{solo, "Main", PrimaryGroupAuto, "JP"}, {nil, "", PrimaryGroupUnset, "DIRECT"}} {
		snap.Profile.SoloNode = tc.solo
		r, err := Compile(t.Context(), snap, Options{SoloRules: SoloRulesLibrary})
		if err != nil || r.Error != nil || r.PrimaryGroup != tc.primary || r.PrimaryGroupStatus != tc.status || r.AutoGroup != tc.primary || r.Selections["Main"].Member != tc.member {
			t.Fatalf("%+v: %v %v, primary %q (%s), choices %+v", tc, err, r.Error, r.PrimaryGroup, r.PrimaryGroupStatus, r.Selections)
		}
	}
}

// Global mode must not connect and proxy nothing: with no choice of the
// user's, GLOBAL leads to the primary group or the target of MATCH.
func TestGlobalFollowsThePrimaryGroupUntilChosen(t *testing.T) {
	direct, gone, jp := "DIRECT", int64(77), int64(1)
	group := func(name, kind string) catalog.Group {
		return catalog.Group{Name: name, Spec: catalog.Config{"type": kind}, Members: []catalog.Member{{Node: &jp}}}
	}
	bound, lost := "Other", "Lost"
	for name, tc := range map[string]struct {
		primary *string
		match   string
		saved   *catalog.Member
		custom  bool
		want    string
	}{
		"automatic primary group": {match: "Main", want: "Main"},
		"bound primary group":     {primary: &bound, match: "Main", want: "Other"},
		"lost primary group":      {primary: &lost, match: "Main", want: "Main"},
		"MATCH to an auto group":  {match: "Auto", want: "Auto"},
		"MATCH to a node":         {match: "JP", want: "JP"},
		"MATCH to DIRECT":         {match: "DIRECT"},
		"the user chose DIRECT":   {match: "Main", saved: &catalog.Member{Builtin: &direct}, want: "DIRECT"},
		"the chosen node is gone": {match: "Main", saved: &catalog.Member{Node: &gone}, want: "Main"},
		"the profile's own":       {match: "Main", custom: true},
	} {
		snap := frontSnapshot(socksNode(1, "JP", false))
		snap.Profile.Kind, snap.Profile.SoloNode, snap.Profile.PrimaryGroup = "subscription", nil, tc.primary
		snap.Nodes[0].Source, snap.Nodes[0].UpstreamName = "subscription", "JP"
		snap.Layers = catalog.Layers{Groups: []catalog.Group{group("Main", "select"), group("Other", "select"), group("Auto", "url-test")}, Rules: []string{"MATCH," + tc.match}}
		if tc.custom {
			snap.Layers.Groups = append(snap.Layers.Groups, group("GLOBAL", "select"))
		}
		if tc.saved != nil {
			snap.Selections = map[string]catalog.Selection{"GLOBAL": {Member: *tc.saved}}
		}
		r, err := Compile(t.Context(), snap, Options{})
		if err != nil || r.Error != nil {
			t.Fatalf("%s: %v %v", name, err, r.Error)
		}
		if got := r.Selections["GLOBAL"].Member; got != tc.want {
			t.Errorf("%s: GLOBAL leads to %q, want %q", name, got, tc.want)
		}
	}
}

// A borrowed rule aimed at one of the lender's own nodes, which borrowing
// leaves behind, goes to the lender's main group with a warning; a target
// that never existed, a built-in and GLOBAL are passed on as written.
func TestBorrowedRuleRedirectsOnlyTheLendersNodes(t *testing.T) {
	snap := frontSnapshot(socksNode(1, "JP", false))
	snap.Profile.SoloNode, snap.LibraryPicks = nil, []int64{1}
	source := "borrow:3"
	snap.Profile.RuleSource = &source
	snap.Lender = &catalog.Profile{ID: 3, Kind: "subscription"}
	airport := socksNode(99, "HK-Air", false)
	airport.OwnerProfile, airport.Source, airport.UpstreamName = 3, "subscription", "HK-Air"
	// A node the subscription dropped but MimoX keeps for its user data is
	// still a proxy of the lender's own configuration, so a rule aimed at
	// it loses its target the same way when borrowed.
	retired := socksNode(98, "OldExit", false)
	retired.OwnerProfile, retired.Source, retired.UpstreamName, retired.Stale = 3, "subscription", "OldExit", true
	snap.Nodes = append(snap.Nodes, airport, retired)
	lenderID := int64(99)
	snap.LenderLayers = catalog.Layers{
		Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &lenderID}}}},
		Rules: []string{"DOMAIN,a.invalid,HK-Air", "DOMAIN,b.invalid,Nowhere", "DOMAIN,c.invalid,OldExit",
			"DOMAIN,d.invalid,PASS-RULE", "DOMAIN,e.invalid,GLOBAL", "MATCH,Main"},
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"DOMAIN,a.invalid,Main", "DOMAIN,b.invalid,Nowhere", "DOMAIN,c.invalid,Main",
		"DOMAIN,d.invalid,PASS-RULE", "DOMAIN,e.invalid,GLOBAL", "MATCH,Main"}; !slices.Equal(r.Rules, want) {
		t.Fatalf("rules = %v, want %v", r.Rules, want)
	}
	if !slices.ContainsFunc(r.Warnings, func(w catalog.Issue) bool { return strings.Contains(w.Message, "已改为「Main」") }) {
		t.Fatalf("no warning for the redirect: %+v", r.Warnings)
	}
}

func TestLibraryTemplateSetsKnownTemplatePrimaryOnly(t *testing.T) {
	snap := frontSnapshot(socksNode(1, "JP", false), socksNode(2, "US", false))
	snap.Nodes[0].UpstreamName = "JP"
	snap.Nodes[1].UpstreamName = "US"
	src := "template:bypass_cn"
	snap.Profile.RuleSource = &src
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile library template: %v %v", err, r.Error)
	}
	if r.PrimaryGroup != policy.TemplatePrimaryGroup || r.PrimaryGroupStatus != PrimaryGroupBound {
		t.Fatalf("expected template primary %q (bound), got %q (%q)", policy.TemplatePrimaryGroup, r.PrimaryGroup, r.PrimaryGroupStatus)
	}
	// If an override replaces the template groups so TemplatePrimaryGroup no
	// longer exists as a select group, the bound template group is not kept;
	// the overridden MATCH target is shown as automatic.
	snap.Overrides = []catalog.Override{{
		ID:      1,
		Kind:    "yaml_merge",
		Content: "proxy-groups:\n  - {name: CustomOnly, type: select, proxies: [JP]}\nrules:\n  - MATCH,CustomOnly\n",
	}}
	r2, err := Compile(t.Context(), snap, Options{})
	if err != nil || r2.Error != nil {
		msg := ""
		if r2.Error != nil {
			msg = *r2.Error
		}
		t.Fatalf("compile overridden library template: err=%v reject=%q", err, msg)
	}
	if r2.PrimaryGroup != "CustomOnly" || r2.PrimaryGroupStatus != PrimaryGroupAuto {
		t.Fatalf("expected CustomOnly (auto) when an override removes %q, got %q (%q)", policy.TemplatePrimaryGroup, r2.PrimaryGroup, r2.PrimaryGroupStatus)
	}
}

// The GFW-list template ends in DIRECT, so no MATCH target names the group
// that chooses the exit: a subscription of bare nodes gets it from the
// template, as the library does.
func TestSubscriptionOnATemplateHasItsPrimaryGroup(t *testing.T) {
	snap := frontSnapshot(socksNode(1, "JP", false))
	source := "template:gfw"
	snap.Profile.Kind, snap.Profile.SoloNode, snap.Profile.RuleSource = "subscription", nil, &source
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatal(err, r.Error)
	}
	if r.Rules[len(r.Rules)-1] != "MATCH,DIRECT" || r.ControlGroup() != policy.TemplatePrimaryGroup || r.AutoGroup != policy.TemplatePrimaryGroup {
		t.Fatalf("rules %v, primary %q (%s), automatic %q", r.Rules, r.PrimaryGroup, r.PrimaryGroupStatus, r.AutoGroup)
	}
}

func TestSubscriptionDNSVerbatimNoAutoDoH(t *testing.T) {
	origDNS := catalog.Config{
		"enable":        true,
		"respect-rules": true,
		"nameserver":    []any{"223.5.5.5"},
		"fallback":      []any{"1.1.1.1", "8.8.8.8"},
		"nameserver-policy": catalog.Config{
			"geosite:gfw": []any{"1.1.1.1", "8.8.8.8"},
			"geosite:cn":  []any{"223.5.5.5"},
		},
	}
	n1 := int64(1)
	snap := catalog.Snapshot{
		Profile: catalog.Profile{
			ID:        1,
			Kind:      "subscription",
			Name:      "Sub",
			BaseExtra: catalog.Config{"dns": copyMap(origDNS)},
		},
		Nodes: []catalog.Node{{
			ID:           1,
			OwnerProfile: 1,
			Source:       "upstream",
			Engine:       "auto",
			UpstreamName: "HK-1",
			Type:         "ss",
			MihomoSpec:   catalog.Config{"name": "HK-1", "type": "ss", "server": "hk.example.invalid", "port": int64(443), "cipher": "aes-128-gcm", "password": "pw"},
		}},
		Layers: catalog.Layers{
			Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &n1}}}},
			Rules:  []string{"MATCH,Main"},
		},
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	if !reflect.DeepEqual(r.Config["dns"], origDNS) {
		t.Fatalf("subscription dns was mutated!\ngot:  %#v\nwant: %#v", r.Config["dns"], origDNS)
	}
}

func TestCompilerOmitsXMimoxSelectAndForcesStoreSelectedFalse(t *testing.T) {
	n1 := int64(1)
	snap := chainedSnapshot(
		[]catalog.Group{{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &n1}}}},
		socksNode(1, "HK", false),
	)
	snap.Selections = map[string]catalog.Selection{
		"Sel": {Member: catalog.Member{Node: &n1}},
	}
	managed := DefaultManagedSettings()
	managed.Advanced = catalog.Config{
		"profile": catalog.Config{
			"store-selected": true,
			"store-fake-ip":  false,
		},
	}
	r, err := Compile(t.Context(), snap, Options{Managed: &managed})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	prof := asMap(r.Config["profile"])
	if prof["store-selected"] != false {
		t.Fatalf("profile.store-selected must be forced false even when advanced sets true, got %v", prof["store-selected"])
	}
	if prof["store-fake-ip"] != false {
		t.Fatalf("explicit profile.store-fake-ip=false must be respected, got %v", prof["store-fake-ip"])
	}
}
