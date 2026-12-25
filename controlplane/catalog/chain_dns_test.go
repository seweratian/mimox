package catalog

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// D04: what CheckChainDNS accepts and refuses at write time.
func TestCheckChainDNS(t *testing.T) {
	ns := func(items ...Config) Config {
		list := make([]any, len(items))
		for i, item := range items {
			list[i] = item
		}
		return Config{"enabled": true, "nameservers": list}
	}
	url := func(u string) Config { return Config{"url": u} }
	for _, ok := range []Config{
		{"enabled": true},
		{"enabled": false},
		ns(url("https://1.1.1.1/dns-query")),
		ns(url("https://[2606:4700:4700::1111]:443/dns-query")),
		ns(url("https://203.0.113.7:8443/q"), Config{"url": "https://198.51.100.7/dns-query", "tls-name": "doh.example.net"}),
		ns(url("https://1.1.1.1/a"), url("https://1.0.0.1/b"), url("https://8.8.8.8/c"), url("https://8.8.4.4/d")),
	} {
		if err := CheckChainDNS(ok); err != nil {
			t.Errorf("%v must pass: %v", ok, err)
		}
	}
	for name, bad := range map[string]any{
		"not a mapping":   "on",
		"enabled missing": Config{},
		"enabled text":    Config{"enabled": "true"},
		"unknown field":   Config{"enabled": true, "skip-cert-verify": true},
		"zero upstreams":  ns(),
		"five upstreams":  ns(url("https://1.1.1.1/a"), url("https://1.1.1.1/b"), url("https://1.1.1.1/c"), url("https://1.1.1.1/d"), url("https://1.1.1.1/e")),
		"list not list":   Config{"enabled": true, "nameservers": "https://1.1.1.1/dns-query"},
		"item not map":    Config{"enabled": true, "nameservers": []any{"https://1.1.1.1/dns-query"}},
		"plain http":      ns(url("http://1.1.1.1/dns-query")),
		"tls scheme":      ns(url("tls://1.1.1.1")),
		"domain host":     ns(url("https://dns.google/dns-query")),
		"bare v6":         ns(url("https://2606:4700::1111/dns-query")),
		"bracketed v4":    ns(url("https://[1.1.1.1]/dns-query")),
		"no path":         ns(url("https://1.1.1.1")),
		"root path":       ns(url("https://1.1.1.1/")),
		"user info":       ns(url("https://u@1.1.1.1/dns-query")),
		"query":           ns(url("https://1.1.1.1/dns-query?dns=x")),
		"empty query":     ns(url("https://1.1.1.1/dns-query?")),
		"fragment":        ns(url("https://1.1.1.1/dns-query#Front")),
		"bad port":        ns(url("https://1.1.1.1:0/dns-query")),
		"empty port":      ns(url("https://1.1.1.1:/dns-query")),
		"url number":      ns(Config{"url": int64(1)}),
		"tls-name ip":     ns(Config{"url": "https://1.1.1.1/q", "tls-name": "1.1.1.1"}),
		"tls-name star":   ns(Config{"url": "https://1.1.1.1/q", "tls-name": "*.example.net"}),
		"tls-name space":  ns(Config{"url": "https://1.1.1.1/q", "tls-name": "doh example"}),
		"tls-name amp":    ns(Config{"url": "https://1.1.1.1/q", "tls-name": "a&skip-cert-verify=true"}),
		"tls-name dot":    ns(Config{"url": "https://1.1.1.1/q", "tls-name": "doh.example.net."}),
		"tls-name number": ns(Config{"url": "https://1.1.1.1/q", "tls-name": true}),
		"item extra":      ns(Config{"url": "https://1.1.1.1/q", "skip-cert-verify": true}),
	} {
		if err := CheckChainDNS(bad); err == nil {
			t.Errorf("%s must be refused: %v", name, bad)
		}
	}
}

func TestSplitChainDNS(t *testing.T) {
	spec := Config{"name": "A", ChainDNSKey: Config{"enabled": false}}
	rest, patch, err := SplitChainDNS(spec)
	if err != nil || rest[ChainDNSKey] != nil || !reflect.DeepEqual(patch, Config{ChainDNSKey: Config{"enabled": false}}) {
		t.Fatalf("split: %v %v %v", rest, patch, err)
	}
	if spec[ChainDNSKey] == nil {
		t.Fatal("the caller's spec must keep its key")
	}
	if _, _, err := SplitChainDNS(Config{ChainDNSKey: Config{"enabled": 1}}); err == nil {
		t.Fatal("a bad setting must be refused")
	}
	if rest, patch, err := SplitChainDNS(Config{"name": "A"}); err != nil || patch != nil || rest["name"] != "A" {
		t.Fatalf("no setting: %v %v %v", rest, patch, err)
	}
}

func chainSetting(t *testing.T, s *Store, id int64) any {
	t.Helper()
	n, err := s.Node(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return n.UserPatch[ChainDNSKey]
}

var enabledSetting = Config{"enabled": true}

func socks(name string, extra Config) SubscriptionNode {
	spec := Config{"name": name, "type": "socks5", "server": name + ".example.com", "port": int64(1080)}
	for k, v := range extra {
		spec[k] = v
	}
	return SubscriptionNode{Name: name, Type: "socks5", Spec: spec}
}

// D01: new chains from the editor, the API and imports store the setting.
func TestNewChainsStoreTheSetting(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	_, plain, err := s.AddOwnNode(ctx, socks("plain", nil), nil, "auto", false)
	if err != nil {
		t.Fatal(err)
	}
	_, dialer, err := s.AddOwnNode(ctx, socks("dialer", Config{"dialer-proxy": "plain"}), nil, "auto", false)
	if err != nil {
		t.Fatal(err)
	}
	front := Config{FrontProxyKey: Config{"type": "socks5", "server": "f.example.com", "port": int64(1)}}
	_, ids, err := s.ImportOwnNodes(ctx, []SubscriptionNode{socks("embedded", front), socks("lone", nil)}, false)
	if err != nil {
		t.Fatal(err)
	}
	_, off, err := s.AddOwnNode(ctx, socks("off", Config{"dialer-proxy": "plain"}), Config{ChainDNSKey: Config{"enabled": false}}, "auto", false)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]any{plain: nil, dialer: enabledSetting, ids[0]: enabledSetting, ids[1]: nil, off: Config{"enabled": false}} {
		if got := chainSetting(t, s, id); !reflect.DeepEqual(got, want) {
			t.Errorf("node %d: %v, want %v", id, got, want)
		}
	}
}

func insertRaw(t *testing.T, s *Store, profile int64, source string, stale bool, name string, spec, patch Config) int64 {
	t.Helper()
	specText, _ := optionalConfig(spec)
	patchText, _ := optionalConfig(patch)
	var id int64
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core,mihomo_spec,user_patch,stale)
            VALUES(?,?,?,?,?,?,?,?,?) RETURNING id`, profile, source, "socks5", name, name, name, specText, patchText, stale).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func subscriptionProfile(t *testing.T, s *Store) int64 {
	t.Helper()
	url := "https://fixture.invalid/sub"
	id, _, err := s.CreateSubscription(t.Context(), ProfileSettings{Name: "Sub", URL: &url}, FetchResult{Body: sourceBody("Initial")}, RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func spec(name string, extra Config) Config { return socks(name, extra).Spec }

// D01 edits, D02: a patch that makes a chain gets the setting; one the user
// turned off stays off through later edits and reopening.
func TestEditsStoreTheSetting(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "catalog.db")
	s, err := OpenStore(t.Context(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	sub := subscriptionProfile(t, s)
	a := insertRaw(t, s, sub, "subscription", false, "a", spec("a", nil), nil)
	b := insertRaw(t, s, sub, "subscription", false, "b", spec("b", nil), nil)
	if err := s.PatchNode(t.Context(), a, NodePatch{UserPatch: &Config{"dialer-proxy": "b"}}); err != nil {
		t.Fatal(err)
	}
	if got := chainSetting(t, s, a); !reflect.DeepEqual(got, enabledSetting) {
		t.Fatalf("PatchNode adding a front: %v", got)
	}
	patch := Config{"dialer-proxy": "a", ChainDNSKey: Config{"enabled": false}}
	if err := s.PatchNode(t.Context(), b, NodePatch{UserPatch: &patch}); err != nil {
		t.Fatal(err)
	}
	udp := Config{"udp": true}
	if err := s.PatchNode(t.Context(), a, NodePatch{UserPatch: &udp}); err != nil {
		t.Fatal(err)
	}
	if got := chainSetting(t, s, a); got != nil {
		t.Fatalf("a node that is no chain gets no setting: %v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = OpenStore(t.Context(), path, root); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := chainSetting(t, s, b); !reflect.DeepEqual(got, Config{"enabled": false}) {
		t.Fatalf("a setting turned off must stay off after reopening: %v", got)
	}
}

// D03 (store): OpenStore gives chains built before the setting existed
// {enabled: true}, and only those; it is idempotent.
func TestOpenStoreUpgradesUserChains(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "catalog.db")
	s, err := OpenStore(t.Context(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	sub := subscriptionProfile(t, s)
	lib, _, err := s.AddOwnNode(t.Context(), socks("seed", nil), nil, "auto", false)
	if err != nil {
		t.Fatal(err)
	}
	front := Config{FrontProxyKey: Config{"type": "socks5", "server": "f.example.com", "port": int64(1)}}
	want := map[int64]any{
		insertRaw(t, s, sub, "subscription", false, "patched", spec("patched", nil), Config{"dialer-proxy": "x"}):                                enabledSetting,
		insertRaw(t, s, sub, "subscription", false, "patched-front", spec("patched-front", nil), front):                                          enabledSetting,
		insertRaw(t, s, lib, "user", false, "own", spec("own", Config{"dialer-proxy": "x"}), nil):                                                enabledSetting,
		insertRaw(t, s, lib, "user", false, "own-front", spec("own-front", front), nil):                                                          enabledSetting,
		insertRaw(t, s, sub, "subscription", false, "airport", spec("airport", Config{"dialer-proxy": "x"}), nil):                                nil,
		insertRaw(t, s, sub, "subscription", false, "airport-front", spec("airport-front", front), nil):                                          nil,
		insertRaw(t, s, sub, "subscription", false, "airport-patched", spec("airport-patched", nil), Config{"udp": true}):                        nil,
		insertRaw(t, s, sub, "subscription", false, "off", spec("off", nil), Config{"dialer-proxy": "x", ChainDNSKey: Config{"enabled": false}}): Config{"enabled": false},
	}
	for round := 0; round < 2; round++ {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if s, err = OpenStore(t.Context(), path, root); err != nil {
			t.Fatal(err)
		}
		for id, setting := range want {
			if got := chainSetting(t, s, id); !reflect.DeepEqual(got, setting) {
				t.Errorf("round %d node %d: %v, want %v", round, id, got, setting)
			}
		}
	}
	s.Close()
}

// D21: archiving a removed subscription chain makes it the user's and
// stores {enabled: true}; a stored setting stays, and the subscription's
// own key is never trusted.
func TestArchiveNodeStoresTheSetting(t *testing.T) {
	s := openTestStore(t)
	sub := subscriptionProfile(t, s)
	front := Config{FrontProxyKey: Config{"type": "socks5", "server": "f.example.com", "port": int64(1)}}
	subscriptionKey := Config{ChainDNSKey: Config{"enabled": false}, "dialer-proxy": "x"}
	cases := map[string]struct {
		spec, patch Config
		want        any
	}{
		"spec front":        {spec("spec-front", front), nil, enabledSetting},
		"patch front":       {spec("patch-front", nil), front, enabledSetting},
		"spec dialer":       {spec("spec-dialer", Config{"dialer-proxy": "x"}), nil, enabledSetting},
		"patch dialer":      {spec("patch-dialer", nil), Config{"dialer-proxy": "x"}, enabledSetting},
		"kept off":          {spec("kept-off", Config{"dialer-proxy": "x"}), Config{ChainDNSKey: Config{"enabled": false}}, Config{"enabled": false}},
		"no chain":          {spec("no-chain", nil), nil, nil},
		"subscription said": {spec("subscription-said", subscriptionKey), nil, enabledSetting},
	}
	for name, c := range cases {
		id := insertRaw(t, s, sub, "subscription", true, strings.ReplaceAll(name, " ", "-"), c.spec, c.patch)
		if err := s.ArchiveNode(t.Context(), id); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := chainSetting(t, s, id); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
