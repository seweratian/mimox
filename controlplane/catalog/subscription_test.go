package catalog

import (
	"encoding/base64"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestParseClashSubscription(t *testing.T) {
	raw := `proxies:
  - {name: First, type: vless, server: one.invalid, port: 00443, uuid: fixture, x-id: upstream-1}
  - {name: Last, type: ss, server: two.invalid, port: 443, cipher: aes-128-gcm, password: secret}
proxy-groups:
  - {name: Relay, type: relay, proxies: [First, Last]}
  - {name: Main, type: select, proxies: [Relay, DIRECT]}
rules: [MATCH]
rule-providers:
  zebra: {type: http, path: ./zebra.yml}
  alpha: {type: file, path: ./alpha.yml}
proxy-providers:
  External: {type: file, path: ./external.yml}
x-source-extension:
  date: 2026-12-07
  nested: [on, YES, "yes", null, 4.0]
`
	got, err := ParseSubscription([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != "clash_yaml" || len(got.Nodes) != 2 || len(got.Groups) != 2 {
		t.Fatalf("unexpected source layers: %#v", got)
	}
	first := got.Nodes[0]
	if first.Spec["port"] != int64(443) || first.UpstreamID == nil || *first.UpstreamID != "upstream-1" || first.Caps != 23 || first.XrayOutbound != nil {
		t.Fatalf("wrong YAML proxy: %#v", first)
	}
	// Legacy type: relay must be preserved verbatim at import time (never silently rewritten).
	if got.Groups[0].Name != "Relay" || got.Groups[0].Spec["type"] != "relay" || !reflect.DeepEqual(got.Groups[0].Members, []string{"First", "Last"}) {
		t.Fatalf("relay group must be preserved verbatim: %#v", got.Groups[0])
	}
	extension := got.BaseExtra["x-source-extension"].(Config)
	if extension["date"] != "2026-12-07" || !reflect.DeepEqual(extension["nested"], []any{"on", "YES", "yes", nil, float64(4)}) {
		t.Fatalf("upstream extension was parsed with different scalar semantics: %#v", extension)
	}
	if !reflect.DeepEqual(got.RuleProviderOrder, []string{"zebra", "alpha"}) || got.ProxyProviders["External"]["path"] != "./external.yml" {
		t.Fatalf("wrong provider ordering: %#v %#v", got.RuleProviderOrder, got.ProxyProviders)
	}
}

func TestParseLinkSubscription(t *testing.T) {
	vmess := base64.RawStdEncoding.EncodeToString([]byte(`{"ps":"VM","add":"vm.invalid","port":"443","id":"vm-fixture","net":"ws","host":"edge.invalid","path":"/v","tls":"tls"}`))
	raw := strings.Join([]string{
		"# ignored",
		"ss://YWVzLTEyOC1nY206c2VjcmV0@ss.invalid:8388#SS",
		"vmess://" + vmess,
		"vless://vl-fixture@vl.invalid:443?type=grpc&security=reality&pbk=fixture-key&sid=01&serviceName=front#VL",
		"trojan://sec%2Bret@tr.invalid:443?type=ws&host=example.invalid&path=%2Fws#TR",
		"hysteria2://hy-fixture@hy.invalid:443,50000-50002?up=5&obfs=salamander&obfs-password=fixture#HY",
		"tuic://tu-id:tu-pass@tu.invalid:443?disable_sni=1&alpn=h3#TU",
		"vless://xr-fixture@xr.invalid:443?type=kcp#Xray%20only",
		"vless://secret-without-port@invalid",
	}, "\n")
	encoded := base64.RawURLEncoding.EncodeToString([]byte(raw))
	got, err := ParseSubscription([]byte(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if got.Format != "base64_links" || len(got.Nodes) != 7 || len(got.Warnings) != 1 {
		t.Fatalf("wrong list classification: %#v", got)
	}
	for i, want := range []string{"ss", "vmess", "vless", "trojan", "hysteria2", "tuic", "vless"} {
		if got.Nodes[i].Type != want {
			t.Errorf("proxy %d type=%s, want %s", i, got.Nodes[i].Type, want)
		}
	}
	ss, vm, vl, tr, hy, tu, x := got.Nodes[0], got.Nodes[1], got.Nodes[2], got.Nodes[3], got.Nodes[4], got.Nodes[5], got.Nodes[6]
	if ss.Caps != 31 || ss.Spec["cipher"] != "aes-128-gcm" || ss.SourceRaw != nil {
		t.Errorf("wrong ss projection: %#v", ss)
	}
	if vm.Spec["client-fingerprint"] != "chrome" || vm.XrayOutbound["streamSettings"].(Config)["tlsSettings"].(Config)["fingerprint"] != nil {
		t.Errorf("vmess native and Xray TLS defaults must remain distinct: %#v", vm)
	}
	if vl.XrayOutbound["streamSettings"].(Config)["realitySettings"].(Config)["publicKey"] != "fixture-key" {
		t.Errorf("missing Reality fields: %#v", vl)
	}
	if tr.Spec["password"] != "sec+ret" || tr.Spec["tls"] != nil || tr.XrayOutbound["protocol"] != "trojan" {
		t.Errorf("wrong trojan projection: %#v", tr)
	}
	if hy.Spec["ports"] != "443,50000-50002" || hy.XrayOutbound["protocol"] != "hysteria" {
		t.Errorf("wrong Hysteria port hopping: %#v", hy)
	}
	if tu.Caps != 23 || tu.XrayOutbound != nil || tu.Spec["disable-sni"] != true {
		t.Errorf("wrong TUIC projection: %#v", tu)
	}
	if x.Spec != nil || x.Caps != 9 || x.Name != "Xray only" || x.Summary["uuid"] != "xr-fixture" {
		t.Errorf("wrong Xray-only projection: %#v", x)
	}
}

func TestParseSubscriptionRejectsUnavailableContent(t *testing.T) {
	for _, body := range []string{
		"",
		"vless://credential-must-not-leak@fixture.invalid",
		"proxies:\n  - {name: node, type: ss}\n  - {name: node, type: ss}",
	} {
		if _, err := ParseSubscription([]byte(body)); err == nil || strings.Contains(err.Error(), "credential-must-not-leak") {
			t.Fatalf("expected redacted rejection, got %v", err)
		}
	}
}

// P3-01: YAML integers are int64 in the catalog; one past either end is
// refused, not wrapped or truncated.
func TestSubscriptionYAMLIntegerRange(t *testing.T) {
	for raw, want := range map[string]any{
		"0x7fffffffffffffff":      int64(math.MaxInt64),
		"0o777777777777777777777": int64(math.MaxInt64),
		"9223372036854775807":     int64(math.MaxInt64),
		"-9223372036854775808":    int64(math.MinInt64),
		"!!int 42":                int64(42),
		"1.5":                     1.5, // a point or an exponent: a float
		"1e20":                    1e20,
		"-2.5E3":                  -2500.0,
		"9223372036854775808.0":   9223372036854775808.0,
		"0xzz":                    "0xzz", // not a number at all
	} {
		m, err := decodeSubscriptionYAML("v: " + raw + "\n")
		if err != nil || m.plain()["v"] != want {
			t.Errorf("%s = %#v, %v; want %#v", raw, m.plain()["v"], err, want)
		}
	}
	for _, raw := range []string{
		"0x8000000000000000", "0xffffffffffffffff", "0x10000000000000000",
		"0o1000000000000000000000", "!!int 9223372036854775808", "!!int -9223372036854775809",
		// Untagged too: read as a float, 9223372036854775809 would come
		// back as ...808.
		"9223372036854775808", "9223372036854775809", "-9223372036854775809", "+9223372036854775808",
		"123456789012345678901234567890",
	} {
		if _, err := decodeSubscriptionYAML("v: " + raw + "\n"); err == nil || !strings.Contains(err.Error(), "exceeds catalog range") {
			t.Errorf("%s accepted: %v", raw, err)
		}
	}
}

// A provider entry that is not a mapping makes mihomo refuse the whole
// file, so the import refuses it too instead of dropping that provider.
func TestParseSubscriptionRefusesAProviderThatIsNotAMapping(t *testing.T) {
	for _, key := range []string{"proxy-providers", "rule-providers"} {
		doc := "proxies:\n  - {name: A, type: socks5, server: s.invalid, port: 1080}\n" + key + ":\n  good: {type: inline, payload: []}\n  broken: https://p.invalid/list\n"
		if _, err := ParseSubscription([]byte(doc)); err == nil || !strings.Contains(err.Error(), key+".broken is not a mapping") {
			t.Errorf("%s: %v", key, err)
		}
	}
}

// mihomo's Trojan always runs over TLS, so a link without it is Xray's alone.
func TestTrojanLinkWithoutTLSIsXrayOnly(t *testing.T) {
	for query, native := range map[string]bool{"": true, "?security=tls": true, "?security=none": false, "?security=none&type=ws&path=%2Fw": false} {
		got, err := ParseSubscription([]byte("trojan://synthetic@tr.invalid:443" + query + "#TR"))
		if err != nil || len(got.Nodes) != 1 {
			t.Fatalf("%q: %#v, %v", query, got, err)
		}
		if n := got.Nodes[0]; (n.Spec != nil) != native || n.Type != "trojan" || n.XrayOutbound == nil {
			t.Errorf("%q: %#v", query, n)
		}
	}
}
