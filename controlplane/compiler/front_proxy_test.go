package compiler

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func frontSnapshot(nodes ...catalog.Node) catalog.Snapshot {
	for i := range nodes {
		nodes[i].OwnerProfile, nodes[i].Source, nodes[i].Engine = 1, "user", "auto"
		nodes[i].SortOrder = int64(i)
	}
	solo := nodes[0].ID
	return catalog.Snapshot{Profile: catalog.Profile{ID: 1, Kind: "library", Name: "节点库", SoloNode: &solo}, Nodes: nodes}
}

func proxyNamed(t *testing.T, r Result, name string) catalog.Config {
	t.Helper()
	for _, p := range listOf(r.Config["proxies"]) {
		if asMap(p)["name"] == name {
			return asMap(p)
		}
	}
	t.Fatalf("no proxy %q in %v", name, r.Config["proxies"])
	return nil
}

func TestEmbeddedFrontProxyExpandsAndChainsDNS(t *testing.T) {
	spec := catalog.Config{"name": "Edge", "type": "trojan", "server": "edge.example.com", "port": int64(443), "password": "synthetic",
		catalog.FrontProxyKey: catalog.Config{"type": "http", "server": "front.example.org", "port": int64(3128), "username": "u", "password": "synthetic", "tls": true}}
	node := catalog.Node{ID: 5, UpstreamName: "Edge", Type: "trojan", MihomoSpec: spec}
	remark := "Renamed"
	node.Remark = &remark
	r, err := Compile(t.Context(), frontSnapshot(node), Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	name := r.NameByNodeID[5]
	front := proxyNamed(t, r, name+" · 前置")
	if front["type"] != "http" || front["tls"] != true || front["server"] != "front.example.org" {
		t.Fatalf("front proxy outbound: %v", front)
	}
	edge := proxyNamed(t, r, name)
	if edge["dialer-proxy"] != name+" · 前置" || edge[catalog.FrontProxyKey] != nil {
		t.Fatalf("the node must dial through its front proxy: %v", edge)
	}
	for _, g := range listOf(r.Config["proxy-groups"]) {
		for _, member := range listOf(asMap(g)["proxies"]) {
			if strings.HasSuffix(text(member), "· 前置") {
				t.Fatalf("front proxy joined group %v", asMap(g)["name"])
			}
		}
	}
	policy := asMap(asMap(r.Config["dns"])["proxy-server-nameserver-policy"])
	servers := listOf(policy["edge.example.com"])
	if len(servers) == 0 || !strings.Contains(text(servers[0]), "#"+uriComponent(name+" · 前置")) {
		t.Fatalf("the node's server must resolve through its front proxy: %v", policy)
	}
	if policy["front.example.org"] != nil {
		t.Fatalf("the front proxy itself resolves directly: %v", policy)
	}
}

func TestDialerProxyTargetMustExistAfterDeduplication(t *testing.T) {
	front := catalog.Node{ID: 1, UpstreamName: "Front", Type: "socks5",
		MihomoSpec: catalog.Config{"name": "Front", "type": "socks5", "server": "front.invalid", "port": int64(1080)}}
	chained := catalog.Node{ID: 2, UpstreamName: "Edge", Type: "socks5",
		MihomoSpec: catalog.Config{"name": "Edge", "type": "socks5", "server": "edge.invalid", "port": int64(1080), "dialer-proxy": "Front"}}
	snap := frontSnapshot(chained, front)
	snap.Profile.SoloNode = nil
	snap.LibraryPicks = []int64{2, 1}
	if r, err := Compile(t.Context(), snap, Options{}); err != nil || r.Error != nil {
		t.Fatalf("a chain to an existing node compiles: %v %v", err, r.Error)
	}
	// A single node still pulls in the front it names.
	solo := int64(2)
	snap.Profile.SoloNode, snap.LibraryPicks = &solo, nil
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil || proxyNamed(t, r, "Edge")["dialer-proxy"] != "Front" {
		t.Fatalf("the solo node must keep its front: %v %v", err, r.Error)
	}
	proxyNamed(t, r, "Front")
	// A target that is in no node or group after deduplication is named.
	chained.MihomoSpec = catalog.Config{"name": "Edge", "type": "socks5", "server": "edge.invalid", "port": int64(1080), "dialer-proxy": "Ghost"}
	r, err = Compile(t.Context(), frontSnapshot(chained, front), Options{})
	if err != nil || r.Error == nil || !strings.Contains(*r.Error, "Edge") || !strings.Contains(*r.Error, "Ghost") {
		t.Fatalf("a missing dialer-proxy target must name the node: %v %v", err, r.Error)
	}
}

func chainedSnapshot(groups []catalog.Group, nodes ...catalog.Node) catalog.Snapshot {
	for i := range nodes {
		nodes[i].OwnerProfile, nodes[i].Source, nodes[i].Engine, nodes[i].SortOrder = 1, "user", "auto", int64(i)
		nodes[i].Type = text(nodes[i].MihomoSpec["type"])
		nodes[i].UpstreamName = text(nodes[i].MihomoSpec["name"])
	}
	return catalog.Snapshot{Profile: catalog.Profile{ID: 1, Kind: "subscription", Name: "订阅"},
		Layers: catalog.Layers{Groups: groups, Rules: []string{"MATCH,Sel"}}, Nodes: nodes}
}

func socksNode(id int64, name string, front bool) catalog.Node {
	spec := catalog.Config{"name": name, "type": "socks5", "server": "s.invalid", "port": int64(1080)}
	if front {
		spec[catalog.FrontProxyKey] = catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1081)}
	}
	return catalog.Node{ID: id, MihomoSpec: spec}
}

func excluded(t *testing.T, filter, name string) bool {
	t.Helper()
	for _, part := range strings.Split(filter, "`") {
		re, err := regexp.Compile(part)
		if err != nil {
			t.Fatalf("exclude-filter %q does not compile: %v", filter, err)
		}
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

func TestFrontProxiesStayOutOfEveryGroup(t *testing.T) {
	edge, plain := int64(1), int64(2)
	groups := []catalog.Group{
		{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &edge}, {Node: &plain}}},
		{Name: "Auto", Spec: catalog.Config{"type": "url-test", "url": "https://cp.invalid/generate_204"}, Members: []catalog.Member{{Node: &edge}}},
		{Name: "Fall", Spec: catalog.Config{"type": "fallback", "url": "https://cp.invalid/generate_204"}, Members: []catalog.Member{{Node: &plain}}},
		{Name: "All", Spec: catalog.Config{"type": "select", "include-all": true}},
		{Name: "AllProxies", Spec: catalog.Config{"type": "select", "include-all-proxies": true, "exclude-filter": "(?i)hk"}},
		{Name: "Providers", Spec: catalog.Config{"type": "select", "include-all-providers": true, "exclude-filter": "^Old`^Legacy"}},
		{Name: "Edge · 前置", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &plain}}},
	}
	snap := chainedSnapshot(groups,
		socksNode(1, "Edge", true),
		socksNode(2, "Plain", false),
		socksNode(3, "Edge · 前置 2", false),
		socksNode(4, "[HK] (1)+.*", true),
		socksNode(5, "Sel", true),
		socksNode(6, "Ctl\r\n\x00`Name", true),
	)
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	nodeNames := map[string]bool{}
	for _, n := range r.NameByNodeID {
		nodeNames[n] = true
	}
	var fronts []string
	for _, p := range listOf(r.Config["proxies"]) {
		if name := text(asMap(p)["name"]); !nodeNames[name] {
			fronts = append(fronts, name)
		}
	}
	if len(fronts) != 4 {
		t.Fatalf("want 4 front proxies, got %q", fronts)
	}
	groupNames := map[string]bool{}
	for _, g := range r.Groups {
		groupNames[g] = true
	}
	for _, f := range fronts {
		if groupNames[f] || strings.ContainsAny(f, "\r\n\x00") || slices.Contains(r.Nodes, f) {
			t.Errorf("front %q collides with a group, keeps control characters or is listed as a node", f)
		}
	}
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		g := asMap(raw)
		for _, member := range stringsOf(g["proxies"]) {
			if slices.Contains(fronts, member) {
				t.Errorf("group %v lists front %q", g["name"], member)
			}
		}
		filter := text(g["exclude-filter"])
		dynamic := g["include-all"] == true || g["include-all-proxies"] == true || g["include-all-providers"] == true
		if !dynamic {
			if filter != "" {
				t.Errorf("explicit group %v got exclude-filter %q", g["name"], filter)
			}
			continue
		}
		for _, f := range fronts {
			if !excluded(t, filter, f) {
				t.Errorf("group %v does not exclude front %q: %q", g["name"], f, filter)
			}
		}
		for name := range nodeNames {
			userExcluded := g["name"] == "AllProxies" && strings.Contains(strings.ToLower(name), "hk")
			if excluded(t, filter, name) != userExcluded {
				t.Errorf("group %v: node %q excluded=%v, filter %q", g["name"], name, !userExcluded, filter)
			}
		}
		if g["name"] == "Providers" && (!excluded(t, filter, "Old one") || !excluded(t, filter, "Legacy")) {
			t.Errorf("the user's own patterns must survive: %q", filter)
		}
	}
}

func TestFrontProxiesCannotBeTargeted(t *testing.T) {
	edge := int64(1)
	groups := []catalog.Group{{Name: "Sel", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &edge}}}}
	snap := chainedSnapshot(groups, socksNode(1, "Edge", true))
	snap.Layers.Rules = []string{"DOMAIN,x.invalid,Edge · 前置", "MATCH,Sel"}
	if r, err := Compile(t.Context(), snap, Options{}); err != nil || r.Error == nil || !strings.Contains(*r.Error, "Edge · 前置") {
		t.Fatalf("a static rule targeting a front proxy must be rejected: %v %v", err, r.Error)
	}
	for name, content := range map[string]string{
		"rule":  `prepend-rules: ["DOMAIN,x.invalid,Edge · 前置"]`,
		"group": `append-proxy-groups: [{name: Leak, type: select, proxies: ["Edge · 前置"]}]`,
	} {
		snap.Layers.Rules = []string{"MATCH,Sel"}
		snap.Overrides = []catalog.Override{{ID: 1, Kind: "yaml_merge", Content: content}}
		r, err := Compile(t.Context(), snap, Options{})
		if err != nil || r.Error == nil || !strings.Contains(*r.Error, "内部前置代理") {
			t.Fatalf("%s override naming a front proxy must be rejected: %v %v", name, err, r.Error)
		}
	}
	// An include-all group an override adds is filtered too.
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "yaml_merge", Content: `append-proxy-groups: [{name: Every, type: select, include-all: true}]`}}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		if g := asMap(raw); g["name"] == "Every" && !excluded(t, text(g["exclude-filter"]), "Edge · 前置") {
			t.Fatalf("an override's include-all group must exclude the front: %v", g)
		}
	}
}

func TestAutomaticGroupsExcludeStaleMembers(t *testing.T) {
	live, stale := int64(1), int64(2)
	groups := []catalog.Group{}
	for _, kind := range []string{"select", "url-test", "fallback", "load-balance"} {
		groups = append(groups, catalog.Group{Name: kind, Spec: catalog.Config{"type": kind}, Members: []catalog.Member{{Node: &live}}})
	}
	g := generation{out: &Result{NameByNodeID: map[int64]string{1: "live", 2: "retired"}}}
	var additions []catalog.Addition
	names := map[string]bool{}
	for _, group := range groups {
		names[group.Name] = true
		additions = append(additions, catalog.Addition{GroupName: group.Name, Member: catalog.Member{Node: &stale}, Head: true})
	}
	for _, row := range g.groups(groups, additions, names, map[int64]bool{stale: true}) {
		group := asMap(row)
		members := group["proxies"].([]string)
		if !slices.Contains(members, "live") || slices.Contains(members, "retired") != (group["type"] == "select") {
			t.Fatalf("members: %v", group)
		}
	}
}

func TestChainedDNSIgnoresAirportNativeDialerProxy(t *testing.T) {
	frontID, exitID := int64(1), int64(2)
	origDNS := catalog.Config{
		"enable":                  true,
		"nameserver":              []any{"223.5.5.5"},
		"proxy-server-nameserver": []any{"223.5.5.5"},
	}
	snap := catalog.Snapshot{
		Profile: catalog.Profile{
			ID:        1,
			Kind:      "subscription",
			Name:      "AirportSub",
			BaseExtra: catalog.Config{"dns": copyMap(origDNS)},
		},
		Nodes: []catalog.Node{
			{
				ID: frontID, OwnerProfile: 1, Source: "upstream", Engine: "auto", UpstreamName: "Front-Airport", Type: "socks5",
				MihomoSpec: catalog.Config{"name": "Front-Airport", "type": "socks5", "server": "front.airport.invalid", "port": int64(1080)},
			},
			{
				ID: exitID, OwnerProfile: 1, Source: "upstream", Engine: "auto", UpstreamName: "Exit-Airport", Type: "socks5",
				MihomoSpec: catalog.Config{"name": "Exit-Airport", "type": "socks5", "server": "exit.airport.invalid", "port": int64(1080), "dialer-proxy": "Front-Airport"},
			},
		},
		Layers: catalog.Layers{
			Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &exitID}, {Node: &frontID}}}},
			Rules:  []string{"MATCH,Main"},
		},
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	if !reflect.DeepEqual(r.Config["dns"], origDNS) {
		t.Fatalf("airport-native dialer-proxy must not mutate subscription dns!\ngot:  %#v\nwant: %#v", r.Config["dns"], origDNS)
	}
}

func TestChainedDNSRespectsWildcardPolicyAndReportsConflictWithoutProxyServerNameserver(t *testing.T) {
	frontID, coveredID, uncID := int64(1), int64(2), int64(3)
	// Case 1: Subscription has proxy-server-nameserver and wildcard policy.
	// User sets UserPatch["dialer-proxy"] on two nodes; wildcard-covered host
	// stays untouched, uncovered host gets chained bootstrap entry.
	subDNS := catalog.Config{
		"enable":                  true,
		"nameserver":              []any{"223.5.5.5"},
		"proxy-server-nameserver": []any{"223.5.5.5"},
		"proxy-server-nameserver-policy": catalog.Config{
			"+.covered.invalid, *.single.invalid": []any{"119.29.29.29"},
		},
	}
	snap := catalog.Snapshot{
		Profile: catalog.Profile{ID: 1, Kind: "subscription", Name: "Sub", BaseExtra: catalog.Config{"dns": copyMap(subDNS)}},
		Nodes: []catalog.Node{
			{
				ID: frontID, OwnerProfile: 1, Source: "upstream", Engine: "auto", UpstreamName: "Front", Type: "socks5",
				MihomoSpec: catalog.Config{"name": "Front", "type": "socks5", "server": "front.invalid", "port": int64(1080)},
			},
			{
				ID: coveredID, OwnerProfile: 1, Source: "upstream", Engine: "auto", UpstreamName: "Covered", Type: "socks5",
				MihomoSpec: catalog.Config{"name": "Covered", "type": "socks5", "server": "a.covered.invalid", "port": int64(1080)},
				UserPatch:  catalog.Config{"dialer-proxy": "Front"},
			},
			{
				ID: uncID, OwnerProfile: 1, Source: "upstream", Engine: "auto", UpstreamName: "Uncovered", Type: "socks5",
				MihomoSpec: catalog.Config{"name": "Uncovered", "type": "socks5", "server": "edge.uncovered.invalid", "port": int64(1080)},
				UserPatch:  catalog.Config{"dialer-proxy": "Front"},
			},
		},
		Layers: catalog.Layers{
			Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &coveredID}, {Node: &uncID}}}},
			Rules:  []string{"MATCH,Main"},
		},
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile case 1: %v %v", err, r.Error)
	}
	pol := asMap(asMap(r.Config["dns"])["proxy-server-nameserver-policy"])
	if pol["a.covered.invalid"] != nil {
		t.Fatalf("wildcard-covered host must not be overwritten: %#v", pol)
	}
	if len(listOf(pol["edge.uncovered.invalid"])) == 0 {
		t.Fatalf("uncovered user-chained host must be injected: %#v", pol)
	}

	// Case 2: Subscription dns lacks proxy-server-nameserver.
	// Must preserve original dns untouched (NEVER write "system") and emit ChainedDNSConflict warning.
	noPSN := catalog.Config{
		"enable":     true,
		"nameserver": []any{"223.5.5.5"},
	}
	snap.Profile.BaseExtra = catalog.Config{"dns": copyMap(noPSN)}
	r2, err := Compile(t.Context(), snap, Options{})
	if err != nil || r2.Error != nil {
		t.Fatalf("compile case 2: %v %v", err, r2.Error)
	}
	if !reflect.DeepEqual(r2.Config["dns"], noPSN) {
		t.Fatalf("dns without proxy-server-nameserver must stay untouched (no silent system injection)!\ngot:  %#v\nwant: %#v", r2.Config["dns"], noPSN)
	}
	foundConflict := false
	for _, w := range r2.Warnings {
		if strings.Contains(w.Message, "ChainedDNSConflict") && strings.Contains(w.Message, "edge.uncovered.invalid") {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("expected ChainedDNSConflict warning mentioning edge.uncovered.invalid, got %+v", r2.Warnings)
	}
}
