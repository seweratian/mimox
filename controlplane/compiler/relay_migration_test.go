package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func decodeYAML(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := yaml.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "native_first", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The legacy fixture migrates to exactly the dialer-proxy form the
// v1.19.34 -t suite already accepts, and the source is left as it was.
func TestMigrateRelaysMatchesTheMigratedFixture(t *testing.T) {
	source := fixture(t, "06_legacy_relay.yaml")
	original := bytes.Clone(source)
	got, err := MigrateRelays(source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(source, original) {
		t.Fatal("the source changed")
	}
	if len(got.Refused) != 0 || !reflect.DeepEqual(got.Migrated, []MigratedRelay{{Group: "Relay-Chain", Hops: []string{"Hop-1", "Hop-2"}, Exit: "Relay-Chain » Hop-2"}}) {
		t.Fatalf("%+v", got)
	}
	if want := decodeYAML(t, fixture(t, "06b_legacy_relay_migrated.yaml")); !reflect.DeepEqual(decodeYAML(t, got.YAML), want) {
		t.Fatalf("migrated:\n%s", got.YAML)
	}
	if !bytes.Contains(got.YAML, []byte("# Legacy Clash subscription")) {
		t.Fatal("the document's comments were lost")
	}
}

func TestMigrateRelaysChainsEveryHop(t *testing.T) {
	got, err := MigrateRelays([]byte(`proxies:
  - &base {name: A, type: socks5, server: a.invalid, port: 1}
  - {name: B, type: socks5, server: b.invalid, port: 2}
  - {name: C, type: socks5, server: c.invalid, port: 3, udp: true}
proxy-groups:
  - {name: R, type: Relay, proxies: [A, B, C], icon: r.png}
  - {name: One, type: relay, proxies: [B]}
  - {name: Main, type: select, proxies: [R, One, DIRECT]}
rules: [MATCH,Main]
`))
	if err != nil || len(got.Refused) != 0 || got.YAML == nil {
		t.Fatalf("%+v %v", got, err)
	}
	doc := decodeYAML(t, got.YAML)
	proxies := map[string]map[string]any{}
	for _, p := range doc["proxies"].([]any) {
		m := p.(map[string]any)
		proxies[m["name"].(string)] = m
	}
	if len(proxies) != 5 || proxies["R » B"]["dialer-proxy"] != "A" || proxies["R » C"]["dialer-proxy"] != "R » B" ||
		proxies["R » C"]["server"] != "c.invalid" || proxies["R » C"]["udp"] != true || proxies["A"]["dialer-proxy"] != nil {
		t.Fatalf("proxies: %v", proxies)
	}
	groups := map[string]map[string]any{}
	for _, g := range doc["proxy-groups"].([]any) {
		m := g.(map[string]any)
		groups[m["name"].(string)] = m
	}
	if !reflect.DeepEqual(groups["R"], map[string]any{"name": "R", "type": "select", "proxies": []any{"R » C"}, "icon": "r.png"}) ||
		!reflect.DeepEqual(groups["One"]["proxies"], []any{"B"}) || groups["One"]["type"] != "select" ||
		!reflect.DeepEqual(groups["Main"]["proxies"], []any{"R", "One", "DIRECT"}) {
		t.Fatalf("groups: %v", groups)
	}
	if strings.Count(string(got.YAML), "&base") != 1 {
		t.Fatal("a copy redefined an anchor")
	}
}

// A relay with no exact dialer-proxy equivalent is refused with its
// reason, and then nothing is migrated: a document still holding a relay
// would not run.
func TestMigrateRelaysRefusesWhatHasNoExactEquivalent(t *testing.T) {
	const head = `proxies:
  - {name: A, type: socks5, server: a.invalid, port: 1}
  - {name: B, type: socks5, server: b.invalid, port: 2}
  - {name: D, type: socks5, server: d.invalid, port: 4, dialer-proxy: A}
  - {name: "Taken » B", type: socks5, server: t.invalid, port: 5}
proxy-providers:
  P: {type: file, path: ./p.yaml}
proxy-groups:
  - {name: Sel, type: select, proxies: [A]}
  - {name: Good, type: relay, proxies: [A, B]}
`
	for reason, group := range map[string]string{
		"dynamic-members":    `{name: X, type: relay, use: [P], proxies: [A]}`,
		"empty":              `{name: X, type: relay, proxies: []}`,
		"group-member":       `{name: X, type: relay, proxies: [A, Sel]}`,
		"builtin-member":     `{name: X, type: relay, proxies: [DIRECT, A]}`,
		"missing-member":     `{name: X, type: relay, proxies: [A, Nowhere]}`,
		"repeated-hop":       `{name: X, type: relay, proxies: [A, B, A]}`,
		"has-dialer-proxy":   `{name: X, type: relay, proxies: [A, D]}`,
		"name-conflict":      `{name: Taken, type: relay, proxies: [A, B]}`,
		"shared-member-list": "{name: Y, type: select, proxies: &chain [A, B]}\n  - {name: X, type: relay, proxies: *chain}",
	} {
		got, err := MigrateRelays([]byte(head + "  - " + group + "\nrules: [MATCH,Sel]\n"))
		if err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		if len(got.Refused) != 1 || got.Refused[0].Reason != reason || got.YAML != nil || len(got.Migrated) != 1 {
			t.Errorf("%s: %+v", reason, got)
		}
	}
	got, err := MigrateRelays([]byte("proxies: []\nproxy-groups:\n  - {name: S, type: select, proxies: [DIRECT]}\n"))
	if err != nil || len(got.Migrated) != 0 || got.YAML != nil {
		t.Fatalf("nothing to migrate: %+v %v", got, err)
	}
	if _, err := MigrateRelays([]byte("- not\n- a mapping\n")); err == nil {
		t.Fatal("migrated a document that is not a mapping")
	}
}
