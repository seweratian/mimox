package policy

import (
	"errors"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestResyncNodeFollowsTheEffectiveSpec(t *testing.T) {
	spec := auditBase("trojan")
	spec["password"], spec["sni"] = "synthetic", "edge.invalid"
	stored, _ := XrayFor(spec)
	// A richer stored outbound (a field the rebuild does not write) must
	// survive an edit that leaves Xray's fields alone.
	stored = with(stored, "settings", catalog.Config{"servers": []any{catalog.Config{"address": "edge.invalid", "port": int64(443), "password": "synthetic", "level": int64(1)}}})
	front := catalog.Config{catalog.FrontProxyKey: catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080)}}

	xray, engine, err := ResyncNode(NodeEdit{MihomoSpec: spec, NewPatch: catalog.Config{"udp": false}, PatchChanged: true, StoredXray: stored, Engine: "auto:xray"})
	if err != nil || engine != "auto:xray" || mapValue(listValue(mapValue(xray["settings"])["servers"])[0])["level"] == nil {
		t.Fatalf("an edit outside Xray's fields must keep the stored outbound: %v %s %v", xray, engine, err)
	}
	xray, engine, err = ResyncNode(NodeEdit{MihomoSpec: spec, NewPatch: catalog.Config{"server": "moved.invalid"}, PatchChanged: true, StoredXray: stored, Engine: "xray"})
	if err != nil || engine != "xray" || listValue(mapValue(xray["settings"])["servers"])[0].(catalog.Config)["address"] != "moved.invalid" {
		t.Fatalf("an Xray field edit must rebuild the outbound: %v %s %v", xray, engine, err)
	}

	xray, engine, err = ResyncNode(NodeEdit{MihomoSpec: spec, NewPatch: front, PatchChanged: true, StoredXray: stored, Engine: "auto:xray"})
	if err != nil || xray != nil || engine != "auto" {
		t.Fatalf("a front proxy must clear Xray and fall back to auto: %v %s %v", xray, engine, err)
	}
	xray, engine, err = ResyncNode(NodeEdit{MihomoSpec: spec, NewPatch: front, PatchChanged: true, StoredXray: stored, Engine: "xray"})
	if err != nil || xray != nil || engine != "mihomo" {
		t.Fatalf("a stored xray choice must move to mihomo: %v %s %v", xray, engine, err)
	}
	if _, _, err = ResyncNode(NodeEdit{MihomoSpec: spec, NewPatch: front, PatchChanged: true, StoredXray: stored, Engine: "xray", EngineSet: true}); !errors.Is(err, ErrNoEngine) {
		t.Fatalf("asking for Xray with a front proxy must be refused: %v", err)
	}

	// Removing the front proxy brings Xray back.
	xray, engine, err = ResyncNode(NodeEdit{MihomoSpec: spec, OldPatch: front, PatchChanged: true, Engine: "auto"})
	if err != nil || xray == nil || engine != "auto" {
		t.Fatalf("clearing the front proxy must restore Xray: %v %s %v", xray, engine, err)
	}

	// Without a mihomo spec there is nothing mihomo can run.
	if _, _, err = ResyncNode(NodeEdit{StoredXray: stored, Engine: "mihomo", EngineSet: true}); !errors.Is(err, ErrNoEngine) {
		t.Fatalf("mihomo for an Xray-only node must be refused: %v", err)
	}
	vmess := auditBase("vmess")
	vmess["uuid"], vmess["network"], vmess["xhttp-opts"] = auditUUID, "xhttp", catalog.Config{"path": "/x"}
	if _, _, err = ResyncNode(NodeEdit{MihomoSpec: vmess, NewPatch: front, PatchChanged: true, Engine: "auto"}); !errors.Is(err, ErrNoEngine) {
		t.Fatalf("VMess over XHTTP behind a front proxy has no engine: %v", err)
	}
}

func TestXrayForGivesReasons(t *testing.T) {
	hy := auditBase("hysteria2")
	hy["password"], hy["up"] = "synthetic", "0.1 Mbps"
	wg := auditBase("wireguard")
	wg["private-key"], wg["public-key"], wg["ip"] = auditWGPrivate, auditWGPublic, "10.0.0.2"
	for _, c := range []struct {
		spec catalog.Config
		want string
	}{
		{hy, "65536"},
		{with(wg, "amnezia-wg-option", catalog.Config{"jc": int64(3)}), "AmneziaWG"},
		{with(auditBase("anytls"), "password", "synthetic"), "anytls"},
		{with(with(auditBase("trojan"), "password", "synthetic"), "skip-cert-verify", true), "skip-cert-verify"},
		{with(wg, "dialer-proxy", "Front"), "dialer-proxy"},
	} {
		if out, reason := XrayFor(c.spec); out != nil || !strings.Contains(reason, c.want) {
			t.Errorf("%v: want refusal naming %q, got %v %q", c.spec["type"], c.want, out, reason)
		}
	}
	if out, _ := XrayFor(with(wg, "ip-version", "ipv4")); mapValue(out["settings"])["domainStrategy"] != "ForceIPv4" {
		t.Fatalf("an IPv4-only WireGuard must force IPv4 on Xray: %v", out)
	}
}
