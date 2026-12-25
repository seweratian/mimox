package policy

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestBorrowFollowsMainWithoutChangingBuiltinDefault(t *testing.T) {
	lender := []catalog.Group{
		{Name: "main", Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{builtInRef("DIRECT"), nodeRef(12)}},
		{Name: "other", Spec: catalog.Config{"type": "url-test", "interval": 30, "use": []any{"provider"}}, Members: []catalog.Member{builtInRef("REJECT"), nodeRef(12)}},
	}
	groups, rules, subRules, issues := Borrow(lender, []string{"DOMAIN,test.invalid,airport", "DOMAIN,typo.invalid,Mian", "DOMAIN,direct.invalid,DIRECT", "MATCH,main"},
		catalog.Config{"lan": []any{"DOMAIN,a.invalid,airport", "DOMAIN,b.invalid,main", "MATCH,airport"}}, []catalog.Node{{ID: 1}}, nil,
		map[string]bool{"airport": true, "DIRECT": true})
	if got := groups[1].Members; !reflect.DeepEqual(got, []catalog.Member{builtInRef("REJECT"), groupRef("main")}) {
		t.Fatalf("follow-main members = %v", got)
	}
	if rules[0] != "DOMAIN,test.invalid,main" || len(issues) != 2 || !reflect.DeepEqual(groups[1].Spec, catalog.Config{"type": "select"}) {
		t.Fatalf("group spec %v; issues %v", groups[1].Spec, issues)
	}
	if want := (catalog.Config{"lan": []any{"DOMAIN,a.invalid,main", "DOMAIN,b.invalid,main", "MATCH,main"}}); !reflect.DeepEqual(subRules, want) {
		t.Fatalf("sub-rules %v", subRules)
	}
	// Only a target that was one of the lender's nodes moves to main; a
	// name that never existed stays for the engine's check to report.
	// nor does a built-in, even when a lender node carried its name.
	if rules[1] != "DOMAIN,typo.invalid,Mian" || rules[2] != "DOMAIN,direct.invalid,DIRECT" {
		t.Fatalf("rewritten: %q", rules[1:3])
	}
}

func TestRealityEditPreservesFieldsForSameKey(t *testing.T) {
	base := catalog.Config{
		"name": "sample", "type": "vless", "server": "sample.invalid", "port": 443,
		"uuid": "00000000-0000-4000-8000-000000000001", "network": "xhttp", "tls": true,
		"xhttp-opts":   catalog.Config{"path": "/example"},
		"reality-opts": catalog.Config{"public-key": "test-key", "short-id": "ab"},
	}
	node := catalog.Node{ID: 5, Engine: "auto", MihomoSpec: base, XrayOutbound: catalog.Config{
		"streamSettings": catalog.Config{"network": "xhttp", "realitySettings": catalog.Config{
			"publicKey": "test-key", "spiderX": "/example-spider", "mldsa65Verify": "test-mldsa",
		}},
	}}
	node.UserPatch = catalog.Config{"servername": "updated.invalid"}
	got, issue := DecideEngine(node)
	if issue != nil {
		t.Fatalf("editing SNI blocked Xray: %+v", issue)
	}
	want := `{"protocol":"vless","settings":{"vnext":[{"address":"sample.invalid","port":443,"users":[{"encryption":"none","id":"00000000-0000-4000-8000-000000000001"}]}]},"streamSettings":{"network":"xhttp","realitySettings":{"fingerprint":"chrome","mldsa65Verify":"test-mldsa","publicKey":"test-key","serverName":"updated.invalid","shortId":"ab","spiderX":"/example-spider"},"security":"reality","xhttpSettings":{"mode":"auto","path":"/example"}}}`
	gotJSON, err := json.Marshal(got)
	if err != nil || string(gotJSON) != want {
		t.Fatalf("edited outbound = %s, marshal error = %v", gotJSON, err)
	}
}

func TestWireguardEditCannotSilentlyRunAnUnrepresentableField(t *testing.T) {
	node := catalog.Node{
		ID: 6, Engine: "xray",
		MihomoSpec: catalog.Config{"type": "wireguard", "server": "wg.invalid", "port": 51820,
			"private-key": "test-secret", "public-key": "test-peer", "ip": "192.0.2.1"},
		XrayOutbound: catalog.Config{"protocol": "wireguard"},
		UserPatch:    catalog.Config{"amnezia-wg-option": catalog.Config{"jc": 4}},
	}
	got, issue := DecideEngine(node)
	if got != nil || issue == nil || issue.Code != "engine_unsupported" || issue.Field == nil || *issue.Field != "amnezia-wg-option" {
		t.Fatalf("locked engine accepted unrepresentable WireGuard fields: %v, %+v", got, issue)
	}
}

func TestVMessXHTTPRebuildKeepsItsMode(t *testing.T) {
	node := catalog.Node{
		ID: 7, Engine: "xray",
		MihomoSpec: catalog.Config{"type": "vmess", "server": "old.invalid", "port": 443,
			"uuid": "00000000-0000-4000-8000-000000000001", "network": "xhttp",
			"xhttp-opts": catalog.Config{"path": "/example", "mode": "stream-up"}},
		XrayOutbound: catalog.Config{"protocol": "vmess"},
		UserPatch:    catalog.Config{"server": "new.invalid"},
	}
	got, issue := DecideEngine(node)
	settings := mapValue(mapValue(got["streamSettings"])["xhttpSettings"])
	if issue != nil || settings["mode"] != "stream-up" {
		t.Fatalf("edited VMess XHTTP settings = %v, issue = %+v", settings, issue)
	}
}

func TestLockedEngineRefusesFallback(t *testing.T) {
	native := catalog.Config{"type": "ss", "server": "a.invalid", "port": 443, "cipher": "aes-128-gcm", "password": "example"}
	outbound := catalog.Config{"protocol": "shadowsocks"}
	node := catalog.Node{ID: 23, Engine: "xray", MihomoSpec: native, XrayOutbound: outbound}
	node.UserPatch = catalog.Config{"server": "updated.invalid"}
	got, issue := DecideEngine(node)
	if issue != nil || got == nil {
		t.Fatalf("expected supported edited outbound, got %v, %+v", got, issue)
	}
	settings := got["settings"].(map[string]any)
	if rebuilt := settings["servers"].([]any)[0].(map[string]any); rebuilt["address"] != "updated.invalid" {
		t.Fatalf("outbound retained the old address: %v", rebuilt)
	}
	node.UserPatch = catalog.Config{"dialer-proxy": "another"}
	got, issue = DecideEngine(node)
	if got != nil || issue == nil || issue.Field == nil || *issue.Field != "dialer-proxy" || issue.Code != "engine_unsupported" {
		t.Fatalf("expected chain refusal, got %v, %+v", got, issue)
	}
}

// The target sits where mihomo reads it: last after a payload that may hold
// commas, whatever parentheses the names have.
func TestRuleTargetIsReadAsMihomoDoes(t *testing.T) {
	for rule, want := range map[string]string{
		"DOMAIN,example.invalid,Exit (Tokyo)":                       "Exit (Tokyo)",
		"IP-CIDR,192.0.2.0/24, Exit ,no-resolve":                    "Exit",
		"MATCH,Exit":                                                "Exit",
		"AND,((DOMAIN,example.invalid),(NETWORK,TCP)),Exit (Tokyo)": "Exit (Tokyo)",
		"NOT,((DOMAIN,example.invalid)),(Tokyo) Exit":               "(Tokyo) Exit",
		"DOMAIN-REGEX,^a{1,3}\\.invalid$,Exit":                      "Exit",
		"AND,((DOMAIN,example.invalid),(NETWORK,TCP))":              "",
		"OR":                         "",
		"DOMAIN,example.invalid":     "",
		"DOMAIN-REGEX,^a$":           "",
		"SUB-RULE,(NETWORK,TCP),sub": "",
	} {
		got := ""
		if target := RuleTarget(rule); target != nil {
			got = *target
		}
		if got != want {
			t.Errorf("RuleTarget(%q) = %q, want %q", rule, got, want)
		}
	}
	_, rules, _, _ := Borrow([]catalog.Group{{Name: "Main", Spec: catalog.Config{"type": "select"}}},
		[]string{"AND,((DOMAIN,example.invalid),(NETWORK,TCP)),Exit (Tokyo)", "MATCH,Main"},
		nil, nil, nil, map[string]bool{"Exit (Tokyo)": true})
	if rules[0] != "AND,((DOMAIN,example.invalid),(NETWORK,TCP)),Main" {
		t.Errorf("a borrowed logical rule kept the lender's node: %q", rules[0])
	}
}
