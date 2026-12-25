package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func decoded(t *testing.T, text string) catalog.Config {
	t.Helper()
	var out catalog.Config
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// storedForms are outbounds as catalogs hold them, beside what the pinned
// Xray has to be given.
var storedForms = []struct{ label, stored, want string }{
	{"vless", `{"protocol":"vless","settings":{"vnext":[{"address":"a.invalid","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","encryption":"none","level":1}]}]}}`,
		`{"protocol":"vless","settings":{"address":"a.invalid","port":443,"id":"11111111-2222-4333-8444-555555555555","encryption":"none","level":1}}`},
	{"trojan", `{"protocol":"trojan","settings":{"servers":[{"address":"a.invalid","port":443,"password":"p"}]}}`,
		`{"protocol":"trojan","settings":{"address":"a.invalid","port":443,"password":"p"}}`},
	{"http with an account", `{"protocol":"http","settings":{"headers":{"X":"y"},"servers":[{"address":"a.invalid","port":80,"users":[{"user":"u","pass":"p"}]}]}}`,
		`{"protocol":"http","settings":{"headers":{"X":"y"},"address":"a.invalid","port":80,"user":"u","pass":"p"}}`},
	{"already flat", `{"protocol":"vless","settings":{"address":"a.invalid","port":443,"id":"11111111-2222-4333-8444-555555555555","encryption":"none"}}`,
		`{"protocol":"vless","settings":{"address":"a.invalid","port":443,"id":"11111111-2222-4333-8444-555555555555","encryption":"none"}}`},
	{"hysteria2 port hopping", `{"protocol":"hysteria","settings":{"version":2,"address":"a.invalid","port":443},"streamSettings":{"network":"hysteria","security":"tls","hysteriaSettings":{"version":2,"auth":"p"},"finalmask":{"udp":[{"type":"salamander","settings":{"password":"pppp"}}],"quicParams":{"brutalUp":"50 mbps","udpHop":{"ports":"20000-30000","interval":"10-20"}}}}}`,
		`{"protocol":"hysteria","settings":{"version":2,"address":"a.invalid","port":443},"streamSettings":{"network":"hysteria","security":"tls","hysteriaSettings":{"version":2,"auth":"p"},"finalmask":{"udp":[{"type":"udphop","settings":{"mode":"intervalLocal,intervalRemote","remotePorts":"20000-30000","interval":"10-20"}},{"type":"salamander","settings":{"password":"pppp"}}],"quicParams":{"brutalUp":"50 mbps"}}}}`},
	{"wireguard IPv4 interface", `{"protocol":"wireguard","settings":{"secretKey":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","address":["10.0.0.2/32"],"peers":[{"publicKey":"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=","endpoint":"a.invalid:51820"}]}}`,
		`{"protocol":"wireguard","targetStrategy":"ForceIPv4","settings":{"secretKey":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","address":["10.0.0.2/32"],"peers":[{"publicKey":"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=","endpoint":"a.invalid:51820"}]},"streamSettings":{"sockopt":{"domainStrategy":"ForceIPv4"}}}`},
	{"wireguard with a chosen family", `{"protocol":"wireguard","settings":{"domainStrategy":"ForceIPv6","secretKey":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","address":["10.0.0.2/32","fd00::2/128"],"peers":[{"publicKey":"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=","endpoint":"a.invalid:51820"}]}}`,
		`{"protocol":"wireguard","targetStrategy":"ForceIPv6","settings":{"secretKey":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","address":["10.0.0.2/32","fd00::2/128"],"peers":[{"publicKey":"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=","endpoint":"a.invalid:51820"}]},"streamSettings":{"sockopt":{"domainStrategy":"ForceIPv6"}}}`},
	{"xhttp session names", `{"protocol":"vless","settings":{"vnext":[{"address":"a.invalid","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","encryption":"none"}]}]},"streamSettings":{"network":"xhttp","xhttpSettings":{"path":"/x","extra":{"sessionPlacement":"header","sessionKey":"S","downloadSettings":{"address":"b.invalid","port":443,"network":"xhttp","xhttpSettings":{"path":"/x","sessionKey":"D"}}}}}}`,
		`{"protocol":"vless","settings":{"address":"a.invalid","port":443,"id":"11111111-2222-4333-8444-555555555555","encryption":"none"},"streamSettings":{"network":"xhttp","xhttpSettings":{"path":"/x","extra":{"sessionIDPlacement":"header","sessionIDKey":"S","downloadSettings":{"address":"b.invalid","port":443,"network":"xhttp","xhttpSettings":{"path":"/x","sessionIDKey":"D"}}}}}}`},
}

func TestXrayEngineForm(t *testing.T) {
	for _, c := range storedForms {
		stored := decoded(t, c.stored)
		if got := XrayEngineForm(stored); !sameJSONValue(got, decoded(t, c.want)) {
			text, _ := json.Marshal(got)
			t.Errorf("%s: %s", c.label, text)
		}
		if !sameJSONValue(stored, decoded(t, c.stored)) {
			t.Errorf("%s: the stored outbound was changed", c.label)
		}
	}
}

func TestXrayRefusesPlaintextOnThePublicInternet(t *testing.T) {
	for _, c := range []struct {
		server  string
		refused bool
	}{
		{"edge.example.com", true}, {"8.8.8.8", true}, {"2606:4700::1111", true}, {"notlocal", false},
		{"192.168.1.2", false}, {"127.0.0.1", false}, {"fd00::1", false}, {"nas.lan", false}, {"Box.Local.", false}, {"xlan.com", true},
	} {
		vless := catalog.Config{"name": "n", "type": "vless", "server": c.server, "port": int64(80), "uuid": auditUUID, "network": "ws"}
		xray, reason := XrayFor(vless)
		if (xray == nil) != c.refused || c.refused && !strings.Contains(reason, "没有加密") {
			t.Errorf("%s: %v %q", c.server, xray, reason)
		}
		for key, value := range map[string]any{"tls": true, "encryption": "mlkem768x25519plus.native.1rtt.x"} {
			if xray, reason := XrayFor(with(vless, key, value)); xray == nil {
				t.Errorf("%s with %s: %s", c.server, key, reason)
			}
		}
	}
	if xray, _ := XrayFor(catalog.Config{"name": "n", "type": "ss", "server": "a.invalid", "port": int64(1), "cipher": "none", "password": ""}); xray != nil {
		t.Error("Xray no longer runs Shadowsocks without encryption")
	}
}

// A node stored before Xray refused it goes to mihomo by itself; one that
// only Xray ran is reported, not handed to Xray.
func TestStoredPlaintextNodesLeaveXray(t *testing.T) {
	spec := catalog.Config{"name": "n", "type": "vless", "server": "edge.example.com", "port": int64(80), "uuid": auditUUID, "network": "xhttp"}
	stored := rebuildOutbound(spec)
	for _, engine := range []string{"auto", "auto:xray"} {
		n := catalog.Node{ID: 1, Engine: engine, MihomoSpec: spec, XrayOutbound: stored}
		if xray, issue := DecideEngine(n); xray != nil || issue != nil {
			t.Errorf("%s: %v %v", engine, xray, issue)
		}
		if got := UsableEngines(n); len(got) != 1 || got[0] != "mihomo" {
			t.Errorf("%s: usable engines %v", engine, got)
		}
	}
	if _, issue := DecideEngine(catalog.Node{ID: 1, Engine: "xray", MihomoSpec: spec, XrayOutbound: stored}); issue == nil || issue.Refused() {
		t.Errorf("a node locked to Xray: %v", issue)
	}
	if _, issue := DecideEngine(catalog.Node{ID: 1, Engine: "auto", XrayOutbound: stored}); issue == nil || !issue.Refused() {
		t.Errorf("a node only Xray ran: %v", issue)
	}
	// Renaming either is still possible.
	if _, engine, err := ResyncNode(NodeEdit{MihomoSpec: spec, StoredXray: stored, Engine: "xray"}); err != nil || engine != "mihomo" {
		t.Errorf("%s %v", engine, err)
	}
	if xray, _, err := ResyncNode(NodeEdit{StoredXray: stored, Engine: "auto"}); err != nil || xray == nil {
		t.Errorf("%v %v", xray, err)
	}
}

// TestStockXrayAcceptsEveryOutbound gives the pinned Xray every outbound
// the audit builds and every stored form, to check as it does before a start.
func TestStockXrayAcceptsEveryOutbound(t *testing.T) {
	bin := os.Getenv("MIMOX_XRAY_BIN")
	if bin == "" {
		t.Skip("set MIMOX_XRAY_BIN")
	}
	var outbounds []any
	labels := map[string]string{}
	add := func(label string, stored catalog.Config) {
		out := XrayEngineForm(stored)
		tag := fmt.Sprintf("out-%d", len(outbounds))
		out["tag"], labels[tag] = tag, label
		outbounds = append(outbounds, out)
	}
	for _, c := range append(carrierCases(), otherCases(t)...) {
		if xray, _ := XrayFor(c.spec); c.legal && xray != nil {
			add(c.label, xray)
		}
	}
	for _, c := range storedForms {
		add(c.label, decoded(t, c.stored))
	}
	check := func(outbounds []any) ([]byte, error) {
		text, err := json.Marshal(catalog.Config{"outbounds": outbounds})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, text, 0o600); err != nil {
			t.Fatal(err)
		}
		return exec.Command(bin, "run", "-test", "-c", path).CombinedOutput()
	}
	if _, err := check(outbounds); err == nil {
		return
	}
	for _, o := range outbounds {
		if out, err := check([]any{o}); err != nil {
			t.Errorf("%s: %v\n%s", labels[o.(catalog.Config)["tag"].(string)], err, out)
		}
	}
}
