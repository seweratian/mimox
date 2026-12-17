package compiler

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"go.yaml.in/yaml/v3"
)

// The chain DNS tests (design: chain-dns-design.md, D02-D33) mostly build
// the final configuration with a script override, since chainDNS reads
// only what the overrides leave.

const land = "land.example.com"

var enabled = catalog.Config{"enabled": true}

func baseDNS() catalog.Config {
	return catalog.Config{"enable": true, "nameserver": []any{"223.5.5.5"}, "default-nameserver": []any{"223.5.5.5"},
		"proxy-server-nameserver": []any{"223.5.5.5"}}
}

func dnsWith(kv ...any) catalog.Config {
	d := baseDNS()
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(d, kv[i].(string))
			continue
		}
		d[kv[i].(string)] = kv[i+1]
	}
	return d
}

func proxy(name, typ, server string, kv ...any) catalog.Config {
	p := catalog.Config{"name": name, "type": typ, "server": server, "port": int64(443)}
	for i := 0; i < len(kv); i += 2 {
		p[kv[i].(string)] = kv[i+1]
	}
	return p
}

// landing is a chained node L on land.example.com with the setting on.
func landing(front string, kv ...any) catalog.Config {
	return proxy("L", "socks5", land, append([]any{"dialer-proxy", front, catalog.ChainDNSKey, enabled}, kv...)...)
}

func group(name string, members []string, kv ...any) catalog.Config {
	g := catalog.Config{"name": name, "type": "select", "proxies": toAny(members)}
	for i := 0; i < len(kv); i += 2 {
		g[kv[i].(string)] = kv[i+1]
	}
	return g
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

func finalScript(dns catalog.Config, proxies []catalog.Config, groups []catalog.Config, extra catalog.Config) ScriptRunner {
	return func(_ context.Context, _ string, cfg catalog.Config, _ string) (ScriptOutcome, error) {
		list := []any{}
		for _, p := range proxies {
			list = append(list, copyOverrideValue(p))
		}
		cfg["proxies"] = list
		gs := []any{}
		for _, g := range groups {
			gs = append(gs, copyOverrideValue(g))
		}
		cfg["proxy-groups"] = gs
		cfg["rules"] = []any{"MATCH,DIRECT"}
		if dns == nil {
			delete(cfg, "dns")
		} else {
			cfg["dns"] = copyOverrideValue(dns)
		}
		for k, v := range extra {
			cfg[k] = v
		}
		return ScriptOutcome{Config: cfg}, nil
	}
}

func compileWith(t *testing.T, script ScriptRunner) Result {
	t.Helper()
	seed := catalog.Node{ID: 1, UpstreamName: "Seed", Type: "socks5", MihomoSpec: catalog.Config{"name": "Seed", "type": "socks5", "server": "127.0.0.1", "port": int64(1)}}
	snap := frontSnapshot(seed)
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "script", Name: "final", Content: "final"}}
	r, err := Compile(t.Context(), snap, Options{Script: script})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	noSettingLeft(t, r)
	return r
}

func compileFinal(t *testing.T, dns catalog.Config, proxies []catalog.Config, groups ...catalog.Config) Result {
	t.Helper()
	return compileWith(t, finalScript(dns, proxies, groups, nil))
}

// noSettingLeft is D18 for the final configuration, checked on every compile here.
func noSettingLeft(t *testing.T, r Result) {
	t.Helper()
	raw, err := yaml.Marshal(r.Config)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), catalog.ChainDNSKey) {
		t.Fatalf("the final configuration carries %s:\n%s", catalog.ChainDNSKey, raw)
	}
}

func policyOf(r Result) catalog.Config {
	return asMap(asMap(r.Config["dns"])["proxy-server-nameserver-policy"])
}

func entryOf(t *testing.T, r Result, domain string) ChainDNSEntry {
	t.Helper()
	for _, e := range r.ChainDNS {
		if e.Domain == domain {
			return e
		}
	}
	// A problem with the node itself has no domain.
	for _, e := range r.ChainDNS {
		if e.Domain == "" && slices.Contains(e.Nodes, "L") {
			return e
		}
	}
	t.Fatalf("no chain DNS entry for %q in %+v", domain, r.ChainDNS)
	return ChainDNSEntry{}
}

// wantStatus checks domain's status and that a policy exists exactly when
// it was generated.
func wantStatus(t *testing.T, r Result, domain, status string) ChainDNSEntry {
	t.Helper()
	e := entryOf(t, r, domain)
	if e.Status != status {
		t.Fatalf("%s: status %q (%s), want %q", domain, e.Status, e.Reason, status)
	}
	if generated := strings.Contains(fmt.Sprint(policyOf(r)[domain]), "/dns-query#"); generated != (status == ChainDNSGenerated) {
		t.Fatalf("%s: policy %v with status %s", domain, policyOf(r), status)
	}
	return e
}

func defaultServers(front string) []any {
	return []any{"https://1.1.1.1/dns-query#" + uriComponent(front), "https://8.8.8.8/dns-query#" + uriComponent(front)}
}

func TestChainDNSGeneratesFromTheSetting(t *testing.T) {
	front := proxy("F", "socks5", "front.example.com")
	r := compileFinal(t, baseDNS(), []catalog.Config{front, landing("F")})
	e := wantStatus(t, r, land, ChainDNSGenerated)
	if !reflect.DeepEqual(policyOf(r)[land], defaultServers("F")) || e.Front != "F" || !slices.Equal(e.Nodes, []string{"L"}) {
		t.Fatalf("generated: %v %+v", policyOf(r), e)
	}
	if policyOf(r)["front.example.com"] != nil {
		t.Fatalf("the front resolves as before: %v", policyOf(r))
	}

	// D02: off, or no setting at all, generates nothing.
	for _, setting := range []any{catalog.Config{"enabled": false}, nil} {
		l := landing("F")
		if setting == nil {
			delete(l, catalog.ChainDNSKey)
		} else {
			l[catalog.ChainDNSKey] = setting
		}
		r := compileFinal(t, baseDNS(), []catalog.Config{front, l})
		if len(r.ChainDNS) != 0 || policyOf(r) != nil {
			t.Fatalf("setting %v: %+v %v", setting, r.ChainDNS, policyOf(r))
		}
	}

	// D04, D16: custom upstreams in order, tls-name as name-cert-verify,
	// never skip-cert-verify and never the local DNS.
	l := landing("F")
	l[catalog.ChainDNSKey] = catalog.Config{"enabled": true, "nameservers": []any{
		catalog.Config{"url": "https://203.0.113.7/dns-query", "tls-name": "doh.example.net"},
		catalog.Config{"url": "https://[2001:db8::1]:8443/q"},
	}}
	r = compileFinal(t, baseDNS(), []catalog.Config{front, l})
	want := []any{"https://203.0.113.7/dns-query#F&name-cert-verify=doh.example.net", "https://[2001:db8::1]:8443/q#F"}
	if got := policyOf(r)[land]; !reflect.DeepEqual(got, want) {
		t.Fatalf("custom upstreams: %v", got)
	}
	raw, _ := yaml.Marshal(r.Config["dns"])
	if strings.Contains(string(raw), "skip-cert-verify") || strings.Contains(string(raw), "223.5.5.5#") {
		t.Fatalf("policy must not skip verification or use the local DNS: %s", raw)
	}

	// D14: WireGuard on an IP with peers on names: each peer name.
	wg := proxy("L", "wireguard", "198.51.100.1", "dialer-proxy", "F", catalog.ChainDNSKey, enabled, "peers", []any{
		catalog.Config{"server": "peer-a.example.com", "port": int64(1)}, catalog.Config{"server": "peer-b.example.com", "port": int64(2)},
	})
	r = compileFinal(t, baseDNS(), []catalog.Config{front, wg})
	wantStatus(t, r, "peer-a.example.com", ChainDNSGenerated)
	wantStatus(t, r, "peer-b.example.com", ChainDNSGenerated)
	if len(policyOf(r)) != 2 {
		t.Fatalf("one key per peer name: %v", policyOf(r))
	}
	// Only addresses: nothing to resolve.
	ip := proxy("L", "wireguard", "198.51.100.1", "dialer-proxy", "F", catalog.ChainDNSKey, enabled)
	r = compileFinal(t, baseDNS(), []catalog.Config{front, ip})
	if len(r.ChainDNS) != 1 || r.ChainDNS[0].Status != ChainDNSNoDomains || policyOf(r) != nil {
		t.Fatalf("only addresses: %+v", r.ChainDNS)
	}
}

// D09, D10: no DNS, DNS off or no proxy-server-nameserver: nothing is
// generated and nothing is filled in.
func TestChainDNSNeedsTheDNSSection(t *testing.T) {
	proxies := []catalog.Config{proxy("F", "socks5", "front.example.com"), landing("F")}
	for name, c := range map[string]struct {
		dns    catalog.Config
		status string
	}{
		"off":       {dnsWith("enable", false), ChainDNSDisabled},
		"no enable": {dnsWith("enable", nil), ChainDNSDisabled},
		"no psn":    {dnsWith("proxy-server-nameserver", nil), ChainDNSNoProxyServer},
		"empty psn": {dnsWith("proxy-server-nameserver", []any{}), ChainDNSNoProxyServer},
	} {
		r := compileFinal(t, c.dns, proxies)
		wantStatus(t, r, land, c.status)
		if !reflect.DeepEqual(r.Config["dns"], c.dns) {
			t.Fatalf("%s: dns must stay as it was: %v", name, r.Config["dns"])
		}
		if !slices.ContainsFunc(r.Warnings, func(w catalog.Issue) bool { return strings.Contains(w.Message, land) }) {
			t.Fatalf("%s: the warning names the domain: %+v", name, r.Warnings)
		}
	}
	r := compileFinal(t, nil, proxies)
	if e := entryOf(t, r, land); e.Status != ChainDNSDisabled {
		t.Fatalf("no dns section: %+v", e)
	}
}

// D07, D08, D20, D33: existing keys.
func TestChainDNSKeepsExistingPolicy(t *testing.T) {
	proxies := []catalog.Config{proxy("F", "socks5", "front.example.com"), landing("F")}
	for _, key := range []string{land, "+.example.com", "*.example.com", ".example.com", "other.example.net, LAND.example.com", "+.land.example.com"} {
		r := compileFinal(t, dnsWith("proxy-server-nameserver-policy", catalog.Config{key: []any{"9.9.9.9"}}), proxies)
		wantStatus(t, r, land, ChainDNSCovered)
		if len(policyOf(r)) != 1 {
			t.Fatalf("%s: existing policy changed: %v", key, policyOf(r))
		}
	}
	for _, key := range []string{"*.com", ".land.example.com", "example.com", "x.example.com"} {
		r := compileFinal(t, dnsWith("proxy-server-nameserver-policy", catalog.Config{key: []any{"9.9.9.9"}}), proxies)
		wantStatus(t, r, land, ChainDNSGenerated)
		if len(policyOf(r)) != 2 || policyOf(r)[key] == nil {
			t.Fatalf("%s: keys are only added: %v", key, policyOf(r))
		}
	}
	for _, key := range []string{"geosite:cn", "rule-set:proxy", "a.*.example.com", "land.*.com", "*"} {
		existing := catalog.Config{key: []any{"9.9.9.9"}, land: []any{"9.9.9.9"}}
		r := compileFinal(t, dnsWith("proxy-server-nameserver-policy", existing), proxies)
		e := wantStatus(t, r, land, ChainDNSOpaquePolicy)
		if !strings.Contains(e.Reason, strings.ToLower(key)) || !reflect.DeepEqual(policyOf(r), existing) {
			t.Fatalf("%s: %+v %v", key, e, policyOf(r))
		}
	}
	r := compileFinal(t, dnsWith("proxy-server-nameserver-policy", "not a map"), proxies)
	wantStatus(t, r, land, ChainDNSOpaquePolicy)

	// D33: one full, ordered scan.
	policy := catalog.Config{"rule-set:b": 1, "geosite:a": 1, "+.example.com": 1, land: 1, "*.example.com,x.y": 1, "c.*.d": 1}
	for i := 0; i < 20; i++ {
		covered, opaque, matching := classifyDNSPolicy(policy, land)
		if !covered || !slices.Equal(opaque, []string{"c.*.d", "geosite:a", "rule-set:b"}) ||
			!slices.Equal(matching, []string{"*.example.com,x.y", "+.example.com", land}) {
			t.Fatalf("scan %d: %v %v %v", i, covered, opaque, matching)
		}
	}
}

// D05, D06: DNSForce and advanced settings reach chainDNS as merged; no
// special case for either.
func TestChainDNSReadsTheManagedDNS(t *testing.T) {
	frontID, edgeID := int64(1), int64(2)
	snap := catalog.Snapshot{
		Profile: catalog.Profile{ID: 1, Kind: "subscription", Name: "Sub", BaseExtra: catalog.Config{"dns": dnsWith("proxy-server-nameserver-policy", catalog.Config{land: []any{"9.9.9.9"}})}},
		Nodes: []catalog.Node{
			{ID: frontID, OwnerProfile: 1, Source: "subscription", Engine: "auto", UpstreamName: "F", Type: "socks5", MihomoSpec: proxy("F", "socks5", "front.example.com")},
			{ID: edgeID, OwnerProfile: 1, Source: "subscription", Engine: "auto", UpstreamName: "L", Type: "socks5", MihomoSpec: proxy("L", "socks5", land),
				UserPatch: catalog.Config{"dialer-proxy": "F", catalog.ChainDNSKey: enabled}},
		},
		Layers: catalog.Layers{Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &edgeID}, {Node: &frontID}}}}, Rules: []string{"MATCH,Main"}},
	}
	compile := func(m ManagedSettings) Result {
		r, err := Compile(t.Context(), snap, Options{Managed: &m})
		if err != nil || r.Error != nil {
			t.Fatalf("compile: %v %v", err, r.Error)
		}
		noSettingLeft(t, r)
		return r
	}
	m := DefaultManagedSettings()
	wantStatus(t, compile(m), land, ChainDNSCovered)
	m.DNSForce, m.DNS = true, baseDNS()
	wantStatus(t, compile(m), land, ChainDNSGenerated)
	m.DNS = dnsWith("proxy-server-nameserver-policy", catalog.Config{"+.example.com": []any{"9.9.9.9"}})
	wantStatus(t, compile(m), land, ChainDNSCovered)
	m.DNS = baseDNS()
	m.Advanced = catalog.Config{"dns": catalog.Config{"proxy-server-nameserver-policy": catalog.Config{"*.example.com": []any{"9.9.9.9"}}}}
	wantStatus(t, compile(m), land, ChainDNSCovered)
	m.Advanced = catalog.Config{"dns": catalog.Config{"enable": false}}
	wantStatus(t, compile(m), land, ChainDNSDisabled)
}

// D03, D11: same front and upstreams merge; anything else is a conflict.
func TestChainDNSConflictsByDomain(t *testing.T) {
	f1, f2 := proxy("F1", "socks5", "f1.example.com"), proxy("F2", "socks5", "f2.example.com")
	a := proxy("A", "socks5", land, "dialer-proxy", "F1", catalog.ChainDNSKey, enabled)
	b := proxy("B", "trojan", land, "dialer-proxy", "F1", catalog.ChainDNSKey, enabled)
	r := compileFinal(t, baseDNS(), []catalog.Config{f1, f2, a, b})
	if e := wantStatus(t, r, land, ChainDNSGenerated); !slices.Equal(e.Nodes, []string{"A", "B"}) || !reflect.DeepEqual(policyOf(r)[land], defaultServers("F1")) {
		t.Fatalf("merged: %+v %v", e, policyOf(r))
	}
	// Before D+ two fronts were merged into one key; now neither is generated.
	b["dialer-proxy"] = "F2"
	r = compileFinal(t, baseDNS(), []catalog.Config{f1, f2, a, b})
	if e := wantStatus(t, r, land, ChainDNSConflict); !strings.Contains(e.Reason, "F1") || !strings.Contains(e.Reason, "F2") {
		t.Fatalf("conflict names both fronts: %+v", e)
	}
	b["dialer-proxy"] = "F1"
	b[catalog.ChainDNSKey] = catalog.Config{"enabled": true, "nameservers": []any{catalog.Config{"url": "https://1.1.1.1/dns-query"}}}
	wantStatus(t, compileFinal(t, baseDNS(), []catalog.Config{f1, f2, a, b}), land, ChainDNSConflict)
	b[catalog.ChainDNSKey] = catalog.Config{"enabled": true, "nameservers": []any{catalog.Config{"url": "https://1.1.1.1/dns-query", "tls-name": "one.example"}, catalog.Config{"url": "https://8.8.8.8/dns-query"}}}
	wantStatus(t, compileFinal(t, baseDNS(), []catalog.Config{f1, f2, a, b}), land, ChainDNSConflict)
	// A node with the setting off takes no part.
	b[catalog.ChainDNSKey] = catalog.Config{"enabled": false}
	if e := wantStatus(t, compileFinal(t, baseDNS(), []catalog.Config{f1, f2, a, b}), land, ChainDNSGenerated); !slices.Equal(e.Affected, []string{"B"}) {
		t.Fatalf("the node turned off is affected, not enabled: %+v", e)
	}
}

// D03, D17: a subscription's own x-front-proxy, or a subscription's own
// setting, is not the user's: nothing is generated, unlike before D+.
func TestChainDNSIgnoresWhatTheSubscriptionSays(t *testing.T) {
	front := catalog.Config{"type": "socks5", "server": "front.example.com", "port": int64(1080)}
	edgeID := int64(2)
	snap := catalog.Snapshot{
		Profile: catalog.Profile{ID: 1, Kind: "subscription", Name: "Sub", BaseExtra: catalog.Config{"dns": baseDNS()}},
		Nodes: []catalog.Node{{ID: edgeID, OwnerProfile: 1, Source: "subscription", Engine: "auto", UpstreamName: "L", Type: "socks5",
			MihomoSpec: proxy("L", "socks5", land, catalog.FrontProxyKey, front)}},
		Layers: catalog.Layers{Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &edgeID}}}}, Rules: []string{"MATCH,Main"}},
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil || policyOf(r) != nil || len(r.ChainDNS) != 0 {
		t.Fatalf("a subscription's own front proxy generates nothing: %v %v %v %+v", err, r.Error, policyOf(r), r.ChainDNS)
	}
	snap.Nodes[0].MihomoSpec[catalog.ChainDNSKey] = enabled
	r, err = Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil || policyOf(r) != nil || len(r.ChainDNS) != 0 {
		t.Fatalf("a subscription's own setting is not trusted: %v %+v", policyOf(r), r.ChainDNS)
	}
	noSettingLeft(t, r)
	if !slices.ContainsFunc(r.Warnings, func(w catalog.Issue) bool { return strings.Contains(w.Message, catalog.ChainDNSKey) }) {
		t.Fatalf("the ignored setting is reported: %+v", r.Warnings)
	}
	// The user's own setting is trusted.
	snap.Nodes[0].UserPatch = catalog.Config{catalog.ChainDNSKey: enabled}
	r, _ = Compile(t.Context(), snap, Options{})
	if got := policyOf(r)[land]; !reflect.DeepEqual(got, defaultServers("L · 前置")) {
		t.Fatalf("D12: the expanded front's name, encoded: %v", got)
	}
}

// D13, D32: overrides change, add, delete and rename chains; the setting
// follows the node, and one an override writes is checked again.
func TestChainDNSFollowsOverrides(t *testing.T) {
	frontA, frontB, edge := int64(1), int64(2), int64(3)
	snap := catalog.Snapshot{
		Profile: catalog.Profile{ID: 1, Kind: "subscription", Name: "Sub", BaseExtra: catalog.Config{"dns": baseDNS()}},
		Nodes: []catalog.Node{
			{ID: frontA, OwnerProfile: 1, Source: "user", Engine: "auto", UpstreamName: "FrontA", Type: "socks5", MihomoSpec: proxy("FrontA", "socks5", "front-a.example.com")},
			{ID: frontB, OwnerProfile: 1, Source: "user", Engine: "auto", UpstreamName: "FrontB", Type: "socks5", MihomoSpec: proxy("FrontB", "socks5", "front-b.example.com")},
			{ID: edge, OwnerProfile: 1, Source: "user", Engine: "auto", UpstreamName: "Edge", Type: "socks5",
				MihomoSpec: proxy("Edge", "socks5", "old.example.com", "dialer-proxy", "FrontA"), UserPatch: catalog.Config{catalog.ChainDNSKey: enabled}},
		},
		Layers: catalog.Layers{Groups: []catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{{Node: &edge}, {Node: &frontA}, {Node: &frontB}}}}, Rules: []string{"MATCH,Main"}},
	}
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "script", Name: "edit", Content: "edit"}}
	run := func(edit func(p catalog.Config)) Result {
		r, err := Compile(t.Context(), snap, Options{Script: func(_ context.Context, _ string, cfg catalog.Config, _ string) (ScriptOutcome, error) {
			for _, raw := range listOf(cfg["proxies"]) {
				edit(asMap(raw))
			}
			return ScriptOutcome{Config: cfg}, nil
		}})
		if err != nil || r.Error != nil {
			t.Fatalf("compile: %v %v", err, r.Error)
		}
		noSettingLeft(t, r)
		return r
	}
	r := run(func(p catalog.Config) {
		if p["name"] == "Edge" {
			p["server"], p["dialer-proxy"] = "new.example.com", "FrontB"
		}
	})
	if !reflect.DeepEqual(policyOf(r), catalog.Config{"new.example.com": defaultServers("FrontB")}) {
		t.Fatalf("changed chain: %v", policyOf(r))
	}
	r = run(func(p catalog.Config) {
		if p["name"] == "Edge" {
			p["name"] = "Renamed"
		}
	})
	if e := wantStatus(t, r, "old.example.com", ChainDNSGenerated); !slices.Equal(e.Nodes, []string{"Renamed"}) {
		t.Fatalf("renamed: %+v", e)
	}
	r = run(func(p catalog.Config) {
		if p["name"] == "Edge" {
			delete(p, "dialer-proxy")
		}
	})
	if wantStatus(t, r, "", ChainDNSFrontNotProxy); policyOf(r) != nil || len(r.ChainDNS) != 1 {
		t.Fatalf("removed chain: %v %+v", policyOf(r), r.ChainDNS)
	}
	r = run(func(p catalog.Config) {
		if p["name"] == "FrontB" {
			p["dialer-proxy"], p[catalog.ChainDNSKey] = "FrontA", catalog.Config{"enabled": true}
		}
	})
	wantStatus(t, r, "front-b.example.com", ChainDNSGenerated)
	for name, bad := range map[string]any{
		"url":      catalog.Config{"enabled": true, "nameservers": []any{catalog.Config{"url": "https://dns.example/dns-query"}}},
		"tls-name": catalog.Config{"enabled": true, "nameservers": []any{catalog.Config{"url": "https://1.1.1.1/q", "tls-name": "1.1.1.1"}}},
		"kind":     "on",
	} {
		r = run(func(p catalog.Config) {
			if p["name"] == "Edge" {
				p[catalog.ChainDNSKey] = bad
			}
		})
		if len(r.ChainDNS) != 1 || r.ChainDNS[0].Status != ChainDNSInvalid || !slices.Equal(r.ChainDNS[0].Nodes, []string{"Edge"}) || policyOf(r) != nil {
			t.Fatalf("%s: %+v %v", name, r.ChainDNS, policyOf(r))
		}
	}
}

// D19: the policy applies to the domain, so everything on it is listed.
func TestChainDNSListsWhatElseTheDomainReaches(t *testing.T) {
	front := proxy("F", "socks5", "front.example.com")
	off := proxy("Off", "hysteria2", land, "dialer-proxy", "F", catalog.ChainDNSKey, catalog.Config{"enabled": false})
	direct := proxy("Direct", "trojan", land)
	inGroup := proxy("Grouped", "vless", land)
	other := proxy("Other", "vless", "other.example.com")
	odd := proxy("Odd", "easytier", "odd.example.com")
	r := compileWith(t, finalScript(baseDNS(), []catalog.Config{front, landing("F"), off, direct, inGroup, other, odd},
		[]catalog.Config{group("G", []string{"Grouped"})},
		catalog.Config{"proxy-providers": catalog.Config{"P2": catalog.Config{"type": "file", "path": "b.yaml"}, "P1": catalog.Config{"type": "file", "path": "a.yaml"}}}))
	e := wantStatus(t, r, land, ChainDNSGenerated)
	if !slices.Equal(e.Affected, []string{"Direct", "Grouped", "Off"}) || !slices.Equal(e.Providers, []string{"P1", "P2"}) {
		t.Fatalf("impact: %+v", e)
	}
	notes := strings.Join(e.Notes, "\n")
	if !strings.Contains(notes, "Odd") || !strings.Contains(notes, "P1") {
		t.Fatalf("notes: %q", notes)
	}
}

type graphCase struct {
	name    string
	dns     catalog.Config
	proxies []catalog.Config
	groups  []catalog.Config
	status  string
}

func runGraphCases(t *testing.T, cases []graphCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dns := c.dns
			if dns == nil {
				dns = baseDNS()
			}
			r := compileFinal(t, dns, c.proxies, c.groups...)
			wantStatus(t, r, land, c.status)
		})
	}
}

// D22: the front may itself need the landing name.
func TestChainDNSRefusesDeadlocks(t *testing.T) {
	f := func(server string, kv ...any) catalog.Config { return proxy("F", "socks5", server, kv...) }
	n := func(name, server string, kv ...any) catalog.Config { return proxy(name, "socks5", server, kv...) }
	runGraphCases(t, []graphCase{
		{"front on D", nil, []catalog.Config{f(land), landing("F")}, nil, ChainDNSCycle},
		{"group member on D", nil, []catalog.Config{n("A", "a.example.com"), n("B", land), landing("G")}, []catalog.Config{group("G", []string{"A", "B", "DIRECT"})}, ChainDNSCycle},
		{"nested group", nil, []catalog.Config{n("A", "a.example.com"), n("B", land), landing("G")}, []catalog.Config{group("G", []string{"A", "H"}), group("H", []string{"B"})}, ChainDNSCycle},
		{"front's front on D", nil, []catalog.Config{f("front.example.com", "dialer-proxy", "C"), n("C", land), landing("F")}, nil, ChainDNSCycle},
		{"static groups", nil, []catalog.Config{n("A", "a.example.com"), n("B", "b.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A", "H"}), group("H", []string{"B"})}, ChainDNSGenerated},
		{"group use", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "use", []any{"P"})}, ChainDNSFrontUnlisted},
		{"include-all", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "include-all", true)}, ChainDNSFrontUnlisted},
		{"include-all-proxies", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", nil, "include-all-proxies", true)}, ChainDNSFrontUnlisted},
		{"include-all-providers", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "include-all-providers", true)}, ChainDNSFrontUnlisted},
		{"filter", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "filter", "HK")}, ChainDNSFrontUnlisted},
		{"exclude-filter", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "exclude-filter", "HK")}, ChainDNSFrontUnlisted},
		{"exclude-type", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "exclude-type", "ss")}, ChainDNSFrontUnlisted},
		{"include-all off", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A"}, "include-all", false)}, ChainDNSGenerated},
		{"front reference cycle", nil, []catalog.Config{f("front.example.com", "dialer-proxy", "C"), n("C", "c.example.com", "dialer-proxy", "F"), landing("F")}, nil, ChainDNSCycle},
		{"group cycle", nil, []catalog.Config{n("A", "a.example.com"), landing("G")}, []catalog.Config{group("G", []string{"A", "H"}), group("H", []string{"G"})}, ChainDNSCycle},
		{"front is self", nil, []catalog.Config{landing("L")}, nil, ChainDNSCycle},
		{"front missing", nil, []catalog.Config{landing("Ghost")}, nil, ChainDNSFrontUnlisted},
		{"member missing", nil, []catalog.Config{landing("G")}, []catalog.Config{group("G", []string{"Ghost"})}, ChainDNSUnanalyzable},
		{"front name", nil, []catalog.Config{n("A&B", "a.example.com"), landing("A&B")}, nil, ChainDNSInvalid},
	})
	// Two pending policies that need each other.
	l2 := proxy("L2", "socks5", "l2.example.com", "dialer-proxy", "F2", catalog.ChainDNSKey, enabled)
	r := compileFinal(t, baseDNS(), []catalog.Config{proxy("F1", "socks5", "l2.example.com"), proxy("F2", "socks5", land), landing("F1"), l2})
	wantStatus(t, r, land, ChainDNSCycle)
	wantStatus(t, r, "l2.example.com", ChainDNSCycle)
}

// D24-D26, D28: who resolves the names on the way.
func TestChainDNSFollowsResolvers(t *testing.T) {
	front := proxy("F", "socks5", "front.example.com")
	needsD := proxy("X", "socks5", land)
	other := proxy("Y", "socks5", "y.example.com")
	policy := func(kv ...any) catalog.Config {
		p := catalog.Config{}
		for i := 0; i < len(kv); i += 2 {
			p[kv[i].(string)] = kv[i+1]
		}
		return dnsWith("proxy-server-nameserver-policy", p)
	}
	all := []catalog.Config{front, needsD, other, landing("F")}
	runGraphCases(t, []graphCase{
		// D24
		{"policy through a proxy that needs D", policy("front.example.com", []any{"https://9.9.9.9/dns-query#X"}), all, nil, ChainDNSCycle},
		{"policy through a dynamic group", policy("front.example.com", []any{"https://9.9.9.9/dns-query#G"}), all, []catalog.Config{group("G", []string{"Y"}, "use", []any{"P"})}, ChainDNSFrontUnlisted},
		{"policy through a missing proxy", policy("front.example.com", []any{"https://9.9.9.9/dns-query#Ghost"}), all, nil, ChainDNSUnanalyzable},
		{"psn through a proxy that needs D", dnsWith("proxy-server-nameserver", []any{"tls://9.9.9.9#X"}), all, nil, ChainDNSCycle},
		{"policy without a proxy", policy("front.example.com", []any{"https://9.9.9.9/dns-query"}), all, nil, ChainDNSGenerated},
		{"policy through DIRECT", policy("front.example.com", []any{"https://9.9.9.9/dns-query#DIRECT&h3=true"}), all, nil, ChainDNSGenerated},
		{"policy through a harmless proxy", policy("front.example.com", []any{"https://9.9.9.9/dns-query#Y"}), all, nil, ChainDNSGenerated},
		{"psn through RULES", dnsWith("proxy-server-nameserver", []any{"9.9.9.9#RULES"}), all, nil, ChainDNSUnanalyzable},
		// D25
		{"upstream name via default-nameserver proxy", dnsWith("proxy-server-nameserver", []any{"https://dns.example.net/dns-query"}, "default-nameserver", []any{"9.9.9.9#X"}), all, nil, ChainDNSCycle},
		{"default-nameserver through RULES", dnsWith("proxy-server-nameserver", []any{"https://dns.example.net/dns-query"}, "default-nameserver", []any{"9.9.9.9#RULES"}), all, nil, ChainDNSUnanalyzable},
		{"default-nameserver plain", dnsWith("proxy-server-nameserver", []any{"https://dns.example.net/dns-query"}, "default-nameserver", []any{"9.9.9.9", "system"}), all, nil, ChainDNSGenerated},
		{"upstream name in policy", policy("front.example.com", []any{"tls://dns.example.net"}, "dns.example.net", []any{"1.1.1.1"}), all, nil, ChainDNSGenerated},
		// D26
		{"reachable old cycle", policy("front.example.com", []any{"https://9.9.9.9/q#E"}, "e.example.com", []any{"https://9.9.9.9/q#E"}), append(all, proxy("E", "socks5", "e.example.com")), nil, ChainDNSCycle},
		{"one cyclic upstream of two", policy("front.example.com", []any{"https://9.9.9.9/q", "https://9.9.9.9/q#X"}), all, nil, ChainDNSCycle},
		// D28
	})
	// D28: every plain key matching the front's name counts, not only the
	// one Mihomo's tree would pick.
	net := []catalog.Config{proxy("F", "socks5", "front.example.net"), needsD, other, landing("F")}
	runGraphCases(t, []graphCase{
		{"every matching key counts", policy("front.example.net", []any{"1.1.1.1#Y"}, "+.example.net", []any{"1.1.1.1#Y"}, "*.example.net", []any{"1.1.1.1#X"}, ".example.net", []any{"1.1.1.1"}), net, nil, ChainDNSCycle},
		{"no matching key needs D", policy("front.example.net", []any{"1.1.1.1#Y"}, "+.example.net", []any{"1.1.1.1#Y"}, "*.example.org", []any{"1.1.1.1#X"}), net, nil, ChainDNSGenerated},
	})
	// An old cycle nothing pending reaches does not matter.
	dns := policy("e.example.com", []any{"https://9.9.9.9/q#E"})
	r := compileFinal(t, dns, []catalog.Config{front, proxy("E", "socks5", "e.example.com"), landing("F")})
	wantStatus(t, r, land, ChainDNSGenerated)
}

// D29: ECH, where Mihomo reads it.
func TestChainDNSKnowsWhereECHIsRead(t *testing.T) {
	dynamic := catalog.Config{"enable": true, "query-server-name": "ech.example.org"}
	static := catalog.Config{"enable": true, "config": "AEX+DQBBpQAgACB/"}
	disabled := catalog.Config{"enable": false}
	front := func(typ string, kv ...any) []catalog.Config {
		return []catalog.Config{proxy("F", typ, "front.example.com", kv...), landing("F")}
	}
	plugin := func(name string, opts catalog.Config) []catalog.Config {
		return front("ss", "cipher", "aes-128-gcm", "password", "x", "plugin", name, "plugin-opts", opts)
	}
	download := func(kv ...any) catalog.Config {
		d := catalog.Config{"server": "dl.example.com"}
		for i := 0; i < len(kv); i += 2 {
			d[kv[i].(string)] = kv[i+1]
		}
		return catalog.Config{"path": "/x", "download-settings": d}
	}
	cases := []graphCase{
		{"top dynamic", nil, front("vless", "tls", true, "ech-opts", dynamic), nil, ChainDNSUnanalyzable},
		{"top dynamic no query name", nil, front("trojan", "ech-opts", catalog.Config{"enable": true}), nil, ChainDNSUnanalyzable},
		{"top dynamic without tls", nil, front("vless", "tls", false, "ech-opts", dynamic), nil, ChainDNSUnanalyzable},
		{"top static", nil, front("vless", "tls", true, "ech-opts", static), nil, ChainDNSGenerated},
		{"top off", nil, front("hysteria2", "ech-opts", disabled), nil, ChainDNSGenerated},
		{"top odd", nil, front("tuic", "ech-opts", "yes"), nil, ChainDNSUnanalyzable},
		{"realm on", nil, front("hysteria2", "realm-opts", catalog.Config{"enable": true, "server-url": "https://realm.example"}), nil, ChainDNSUnanalyzable},
		{"realm off", nil, front("hysteria2", "realm-opts", catalog.Config{"enable": false}), nil, ChainDNSGenerated},
		{"fallback nested server", nil, front("vless", "ws-opts", catalog.Config{"server": "x.example.com"}), nil, ChainDNSUnanalyzable},
		{"fallback nested ech", nil, front("trojan", "ws-opts", catalog.Config{"ech-opts": static}), nil, ChainDNSUnanalyzable},
		{"fallback other plugin", nil, plugin("obfs", catalog.Config{"mode": "tls", "ech-opts": disabled}), nil, ChainDNSUnanalyzable},
	}
	for _, name := range []string{"v2ray-plugin", "gost-plugin"} {
		cases = append(cases,
			graphCase{name + " tls dynamic", nil, plugin(name, catalog.Config{"mode": "websocket", "tls": true, "ech-opts": dynamic}), nil, ChainDNSUnanalyzable},
			graphCase{name + " tls static", nil, plugin(name, catalog.Config{"mode": "websocket", "tls": true, "ech-opts": static}), nil, ChainDNSGenerated},
			graphCase{name + " tls ech off", nil, plugin(name, catalog.Config{"mode": "websocket", "tls": true, "ech-opts": disabled}), nil, ChainDNSGenerated},
			graphCase{name + " no tls", nil, plugin(name, catalog.Config{"mode": "websocket", "tls": false, "ech-opts": dynamic}), nil, ChainDNSGenerated},
			graphCase{name + " tls unset", nil, plugin(name, catalog.Config{"mode": "websocket", "ech-opts": dynamic}), nil, ChainDNSGenerated},
		)
	}
	// Section 16, cases 3-6: XHTTP download settings in the front closure.
	vless := func(kv ...any) []catalog.Config { return front("vless", kv...) }
	cases = append(cases,
		graphCase{"xhttp download tls dynamic", nil, vless("network", "xhttp", "xhttp-opts", download("tls", true, "ech-opts", dynamic)), nil, ChainDNSUnanalyzable},
		graphCase{"xhttp download inherits tls", nil, vless("network", "xhttp", "tls", true, "xhttp-opts", download("ech-opts", dynamic)), nil, ChainDNSUnanalyzable},
		graphCase{"xhttp download tls off", nil, vless("network", "xhttp", "tls", true, "xhttp-opts", download("tls", false, "ech-opts", dynamic)), nil, ChainDNSGenerated},
		graphCase{"xhttp download inherits no tls", nil, vless("network", "xhttp", "tls", false, "xhttp-opts", download("ech-opts", dynamic)), nil, ChainDNSGenerated},
		graphCase{"grpc download ignored", nil, vless("network", "grpc", "tls", true, "xhttp-opts", download("ech-opts", dynamic, "extra", catalog.Config{"server": "z"})), nil, ChainDNSGenerated},
		graphCase{"top dynamic beside download static", nil, vless("network", "xhttp", "tls", false, "ech-opts", dynamic, "xhttp-opts", download("ech-opts", static)), nil, ChainDNSUnanalyzable},
		graphCase{"top static beside download off", nil, vless("network", "xhttp", "tls", true, "ech-opts", static, "xhttp-opts", download("ech-opts", disabled)), nil, ChainDNSGenerated},
		graphCase{"xhttp download server on D", nil, vless("network", "xhttp", "xhttp-opts", catalog.Config{"download-settings": catalog.Config{"server": land}}), nil, ChainDNSCycle},
		graphCase{"ws download server on D", nil, vless("network", "ws", "xhttp-opts", catalog.Config{"download-settings": catalog.Config{"server": land}}), nil, ChainDNSGenerated},
	)
	runGraphCases(t, cases)

	// Section 16, cases 1, 2, 3 and 7: download servers of a landing node.
	f := proxy("F", "socks5", "front.example.com")
	xhttp := proxy("L", "vless", land, "dialer-proxy", "F", catalog.ChainDNSKey, enabled, "network", "xhttp", "xhttp-opts", download())
	r := compileFinal(t, baseDNS(), []catalog.Config{f, xhttp})
	wantStatus(t, r, land, ChainDNSGenerated)
	wantStatus(t, r, "dl.example.com", ChainDNSGenerated)
	for _, network := range []string{"ws", "grpc"} {
		other := copyMap(xhttp)
		other["network"] = network
		shared := proxy("Shared", "trojan", "dl.example.com")
		r = compileFinal(t, baseDNS(), []catalog.Config{f, other, shared})
		wantStatus(t, r, land, ChainDNSGenerated)
		if policyOf(r)["dl.example.com"] != nil || len(r.ChainDNS) != 1 || len(r.ChainDNS[0].Notes) != 0 || len(r.ChainDNS[0].Affected) != 0 {
			t.Fatalf("%s: an unused download server is no dependency: %v %+v", network, policyOf(r), r.ChainDNS)
		}
	}

	// A landing node's own dynamic ECH, top level or in a plugin: its known
	// names are generated, the ECH lookup is noted.
	for name, l := range map[string]catalog.Config{
		"top":    proxy("L", "trojan", land, "dialer-proxy", "F", catalog.ChainDNSKey, enabled, "ech-opts", dynamic),
		"plugin": proxy("L", "ss", land, "dialer-proxy", "F", catalog.ChainDNSKey, enabled, "plugin", "v2ray-plugin", "plugin-opts", catalog.Config{"mode": "websocket", "tls": true, "ech-opts": dynamic}),
	} {
		r := compileFinal(t, baseDNS(), []catalog.Config{f, l})
		e := wantStatus(t, r, land, ChainDNSGenerated)
		if len(e.Notes) != 1 || !strings.Contains(e.Notes[0], "ECH") {
			t.Fatalf("%s: the ECH lookup is noted: %+v", name, e)
		}
	}
}

// D31: protocols and DNS upstream forms outside the allowlist.
func TestChainDNSRefusesWhatItCannotRead(t *testing.T) {
	front := proxy("F", "socks5", "front.example.com")
	all := []catalog.Config{front, landing("F")}
	var cases []graphCase
	for _, typ := range []string{"easytier", "tailscale", "masque", "Socks5"} {
		cases = append(cases, graphCase{"front " + typ, nil, []catalog.Config{proxy("F", typ, "front.example.com"), landing("F")}, nil, ChainDNSUnanalyzable})
	}
	for _, typ := range []string{"direct", "dns"} {
		cases = append(cases, graphCase{"front " + typ, nil, []catalog.Config{proxy("F", typ, "front.example.com"), landing("F")}, nil, ChainDNSGenerated})
	}
	for _, upstream := range []string{"easytier://net", "et://net", "tailscale://ts", "ts://ts", "http://9.9.9.9/q", "sdns://x"} {
		cases = append(cases, graphCase{"upstream " + upstream, dnsWith("proxy-server-nameserver", []any{upstream}), all, nil, ChainDNSUnanalyzable})
	}
	for _, upstream := range []string{"system", "system://", "dhcp://en0", "rcode://success", "quic://9.9.9.9", "tcp://9.9.9.9", "[2001:db8::1]"} {
		cases = append(cases, graphCase{"upstream " + upstream, dnsWith("proxy-server-nameserver", []any{upstream}), all, nil, ChainDNSGenerated})
	}
	runGraphCases(t, cases)
}

// D03: a chain stored before the setting existed gets it when the store
// opens and compiles as it did before.
func TestUpgradedChainCompilesAsBefore(t *testing.T) {
	root := t.TempDir()
	path, data := filepath.Join(root, "catalog.db"), filepath.Join(root, "data")
	store, err := catalog.OpenStore(t.Context(), path, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AddOwnNode(t.Context(), catalog.SubscriptionNode{Name: "F", Type: "socks5", Spec: proxy("F", "socks5", "front.example.com")}, nil, "auto", true); err != nil {
		t.Fatal(err)
	}
	lib, _, err := store.AddOwnNode(t.Context(), catalog.SubscriptionNode{Name: "L", Type: "socks5", Spec: proxy("L", "socks5", land, "dialer-proxy", "F")}, nil, "auto", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE nodes SET user_patch=NULL`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if store, err = catalog.OpenStore(t.Context(), path, data); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	snap, err := store.Snapshot(t.Context(), lib)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	if !reflect.DeepEqual(policyOf(r), catalog.Config{land: defaultServers("F")}) {
		t.Fatalf("upgraded chain: %v", policyOf(r))
	}
}

// Audit P2-01: a server is a name exactly when Mihomo's netip test says it
// is no IP, and a name with an empty label, which Mihomo's domain trie
// skips, is reported rather than generated.
func TestChainDNSReadsServersAsMihomoDoes(t *testing.T) {
	front := proxy("F", "socks5", "front.example.com")
	at := func(server string) Result {
		return compileFinal(t, baseDNS(), []catalog.Config{front, landing("F", "server", server)})
	}
	wantStatus(t, at("001.002.003.004"), "001.002.003.004", ChainDNSGenerated)
	// Mihomo tests the server as written, then queries the name without
	// its final dot.
	wantStatus(t, at("1.2.3.4."), "1.2.3.4", ChainDNSGenerated)
	wantStatus(t, at("Land.Example.com."), "land.example.com", ChainDNSGenerated)
	wantStatus(t, at("1.2.3.4"), "", ChainDNSNoDomains)
	wantStatus(t, at("[2001:db8::1]"), "", ChainDNSNoDomains)
	for _, server := range []string{"a..example.com", ".example.com", "bad_name.example.com"} {
		e := wantStatus(t, at(server), "", ChainDNSUnanalyzable)
		if !strings.Contains(e.Reason, server) {
			t.Fatalf("%s: reason %q", server, e.Reason)
		}
	}
}

// Audit P2-02: a setting that is on with no front, or with a builtin as
// the front, is shown, not dropped.
func TestChainDNSSaysWhenTheFrontIsNoProxy(t *testing.T) {
	for front, reason := range map[string]string{"": "没有前置代理", "DIRECT": "前置「DIRECT」是内置出口，不是代理"} {
		r := compileFinal(t, baseDNS(), []catalog.Config{landing(front)})
		if e := wantStatus(t, r, "", ChainDNSFrontNotProxy); e.Reason != reason || policyOf(r) != nil {
			t.Fatalf("front %q: %+v, policy %v", front, e, policyOf(r))
		}
	}
	off := proxy("L", "socks5", land, "dialer-proxy", "DIRECT", catalog.ChainDNSKey, catalog.Config{"enabled": false})
	if r := compileFinal(t, baseDNS(), []catalog.Config{off}); len(r.ChainDNS) != 0 {
		t.Fatalf("a setting that is off is listed: %+v", r.ChainDNS)
	}
}
