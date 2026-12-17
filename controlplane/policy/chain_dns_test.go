package policy

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// D17: EffectiveSpec trusts the setting only from the user patch and
// leaves the caller's mihomoSpec alone.
func TestEffectiveSpecTrustsOnlyTheUserPatch(t *testing.T) {
	spec := catalog.Config{"name": "A", "type": "socks5", "server": "a.example.com", "port": int64(1), catalog.ChainDNSKey: catalog.Config{"enabled": true}}
	n := catalog.Node{MihomoSpec: spec}
	if got := EffectiveSpec(n); got[catalog.ChainDNSKey] != nil || got["server"] != "a.example.com" {
		t.Fatalf("mihomoSpec's setting must be dropped: %v", got)
	}
	if spec[catalog.ChainDNSKey] == nil {
		t.Fatal("EffectiveSpec must not change the caller's mihomoSpec")
	}
	n.UserPatch = catalog.Config{catalog.ChainDNSKey: catalog.Config{"enabled": false}}
	if got := EffectiveSpec(n)[catalog.ChainDNSKey]; !reflect.DeepEqual(got, catalog.Config{"enabled": false}) {
		t.Fatalf("the user patch's setting is the one kept: %v", got)
	}
	if err := CheckPatch(spec, catalog.Config{catalog.ChainDNSKey: catalog.Config{"enabled": true}}, true); err != nil {
		t.Fatalf("a patch may set the chain DNS setting: %v", err)
	}
	if err := CheckPatch(spec, catalog.Config{catalog.ChainDNSKey: catalog.Config{"enabled": true, "nameservers": []any{catalog.Config{"url": "https://dns.google/dns-query"}}}}, true); err == nil {
		t.Fatal("a bad setting in a patch must be refused")
	}
	if err := CheckPatch(spec, catalog.Config{"x-other": true}, true); err == nil {
		t.Fatal("other reserved fields stay refused")
	}
}

// D23: the setting never changes what Xray can run.
func TestChainDNSDoesNotChangeTheEngine(t *testing.T) {
	trojan := with(with(auditBase("trojan"), "password", "synthetic"), "sni", "edge.invalid")
	vless := with(auditBase("vless"), "uuid", auditUUID)
	vmess := with(with(auditBase("vmess"), "uuid", auditUUID), "cipher", "auto")
	ss := with(with(auditBase("ss"), "cipher", "aes-128-gcm"), "password", "synthetic")
	hy2 := with(with(auditBase("hysteria2"), "password", "synthetic"), "sni", "edge.invalid")
	wg := catalog.Config{"name": "W", "type": "wireguard", "server": "wg.invalid", "port": int64(51820), "private-key": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x11", 32))),
		"public-key": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x12", 32))), "ip": "10.0.0.2", "mtu": int64(1280), "udp": true}
	on := catalog.Config{catalog.ChainDNSKey: catalog.Config{"enabled": true}}
	off := catalog.Config{catalog.ChainDNSKey: catalog.Config{"enabled": false}}
	front := catalog.Config{"dialer-proxy": "F"}
	for _, spec := range []catalog.Config{vless, vmess, trojan, ss, hy2, wg} {
		proto := textValue(spec["type"])
		stored, reason := XrayFor(spec)
		if stored == nil {
			t.Fatalf("%s: fixture must run on Xray: %s", proto, reason)
		}
		base := catalog.Node{MihomoSpec: spec, XrayOutbound: stored, Engine: "auto"}
		want := UsableEngines(base, EngineOptions{})
		wantXray, wantIssue := DecideEngine(base, EngineOptions{})
		for name, patch := range map[string]catalog.Config{"on": on, "off": off} {
			n := base
			n.UserPatch = patch
			if got := UsableEngines(n, EngineOptions{}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s: usable %v, want %v", proto, name, got, want)
			}
			if got, issue := DecideEngine(n, EngineOptions{}); !reflect.DeepEqual(got, wantXray) || !reflect.DeepEqual(issue, wantIssue) {
				t.Errorf("%s %s: engine %v %v", proto, name, got, issue)
			}
		}
		// A front removed with the setting kept brings Xray back, and
		// asking for Xray is saved.
		withFront := catalog.MergePatch(front, on)
		xray, engine, err := ResyncNode(NodeEdit{MihomoSpec: spec, OldPatch: withFront, NewPatch: on, PatchChanged: true, Engine: "xray", EngineSet: true})
		if err != nil || xray == nil || engine != "xray" {
			t.Errorf("%s: removing the front must restore Xray: %v %s %v", proto, xray, engine, err)
		}
		// The setting in the imported spec itself changes nothing either.
		imported := catalog.MergePatch(spec, on)
		if got, _ := XrayFor(imported); !reflect.DeepEqual(got, stored) {
			t.Errorf("%s: a spec carrying the setting must convert the same: %v", proto, got)
		}
		n := catalog.Node{MihomoSpec: imported, XrayOutbound: stored, Engine: "auto"}
		if got := UsableEngines(n, EngineOptions{}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s imported: usable %v, want %v", proto, got, want)
		}
		// Another field edited next to the setting still rebuilds Xray.
		n.UserPatch = catalog.Config{"server": "moved.invalid"}
		if got, _ := xrayForEdits(n); got == nil {
			t.Errorf("%s: an edit beside the setting must rebuild Xray", proto)
		}
		if changed := changedXrayFields(spec, imported); len(changed) != 0 {
			t.Errorf("%s: the setting is no Xray field: %v", proto, changed)
		}
	}
}
