package compiler

import (
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// e2eResync mirrors the API's node-edit hook: the patch policy, then the
// Xray outbound and engine that follow from the edit.
func e2eResync(current catalog.NodeRecord, edit catalog.NodePatch) (catalog.Config, string, error) {
	e := policy.NodeEdit{MihomoSpec: current.MihomoSpec, OldPatch: current.UserPatch, NewPatch: current.UserPatch,
		StoredXray: current.XrayOutbound, Engine: current.Engine, EngineSet: edit.Engine != nil}
	if edit.UserPatch != nil {
		e.NewPatch, e.PatchChanged = *edit.UserPatch, true
		if err := policy.CheckPatch(current.MihomoSpec, e.NewPatch, current.Source == "user"); err != nil {
			return nil, "", err
		}
	}
	if edit.Engine != nil {
		e.Engine = *edit.Engine
	}
	return policy.ResyncNode(e)
}

func e2eXray(spec catalog.Config) catalog.Config {
	out, _ := policy.XrayFor(spec)
	return out
}

// TestImportToCompileEndToEnd runs real imports through storage, user
// edits, engine choice and the compiler, and checks what each engine is
// handed.
func TestImportToCompileEndToEnd(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	reality := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\x31", 32)))
	wgPrivate := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x32", 32)))
	wgPublic := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x33", 32)))
	uuid := "11111111-2222-4333-8444-555555555555"
	const secret = "e2e-secret-password"
	config := `{"outbounds":[
	  {"type":"vless","tag":"R","server":"r.example.com","server_port":443,"uuid":"` + uuid + `","flow":"xtls-rprx-vision",
	   "tls":{"enabled":true,"server_name":"www.example.com","utls":{"enabled":true,"fingerprint":"chrome"},
	          "reality":{"enabled":true,"public_key":"` + reality + `","short_id":"0123abcd"}}},
	  {"type":"vless","tag":"V","server":"v.example.com","server_port":443,"uuid":"` + uuid + `",
	   "tls":{"enabled":true,"server_name":"v.example.com","alpn":["h2","http/1.1"],"utls":{"enabled":true,"fingerprint":"firefox"}},
	   "transport":{"type":"ws","path":"/ws"}},
	  {"type":"trojan","tag":"T","server":"t.example.com","server_port":443,"password":"` + secret + `",
	   "tls":{"enabled":true,"server_name":"t.example.com","alpn":["http/1.1"]}},
	  {"type":"hysteria2","tag":"H","server":"h.example.com","server_ports":["20000:30000"],"hop_interval":"30s","up_mbps":100,"down_mbps":200,
	   "password":"` + secret + `","tls":{"enabled":true,"server_name":"h.example.com"}},
	  {"type":"shadowsocks","tag":"S","server":"s.example.com","server_port":8388,"method":"aes-128-gcm","password":"` + secret + `",
	   "plugin":"obfs-local","plugin_opts":"obfs=tls;obfs-host=bing.example.com"},
	  {"type":"socks","tag":"K","server":"k.example.com","server_port":1080,"username":"u","password":"` + secret + `"}
	],"endpoints":[{"type":"wireguard","tag":"W","address":["10.0.0.2/32"],"private_key":"` + wgPrivate + `",
	  "peers":[{"address":"wg.example.com","port":51820,"public_key":"` + wgPublic + `","allowed_ips":["0.0.0.0/0"]}]}]}`
	nodes, warnings, err := catalog.ParseNodeImport(config, e2eXray)
	if err != nil || len(warnings) != 0 || len(nodes) != 7 {
		t.Fatalf("import: %v %q %d", err, warnings, len(nodes))
	}
	lib, ids, err := store.ImportOwnNodes(ctx, nodes, catalog.ImportTarget{Pick: true})
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]int64{}
	for i, n := range nodes {
		id[n.Name] = ids[i]
	}
	edit := func(name string, patch catalog.Config, engine string) error {
		e := catalog.NodePatch{Resync: e2eResync}
		if patch != nil {
			e.UserPatch = &patch
		}
		if engine != "" {
			e.Engine = &engine
		}
		return store.PatchNode(ctx, id[name], e)
	}
	for _, step := range []struct {
		name, engine string
		patch        catalog.Config
	}{
		{"R", "xray", nil},
		{"V", "xray", nil},
		{"T", "", catalog.Config{catalog.FrontProxyKey: catalog.Config{"type": "http", "server": "front.example.org", "port": int64(3128), "tls": true}}},
		{"K", "", catalog.Config{"udp": false}},
	} {
		if err := edit(step.name, step.patch, step.engine); err != nil {
			t.Fatalf("edit %s: %v", step.name, err)
		}
	}
	// Engines that cannot run a node are refused at the edit.
	for name, engine := range map[string]string{"T": "xray", "S": "xray", "K": "xray"} {
		if err := edit(name, nil, engine); !errors.Is(err, catalog.ErrInvalidEdit) || strings.Contains(err.Error(), secret) {
			t.Errorf("%s on %s: want ErrInvalidEdit without secrets, got %v", engine, name, err)
		}
	}
	if err := edit("T", catalog.Config{"type": "vless"}, ""); !errors.Is(err, catalog.ErrInvalidEdit) {
		t.Errorf("a type patch must be refused: %v", err)
	}

	snap, err := store.Snapshot(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	snap.Overrides = []catalog.Override{{ID: 1, Kind: "yaml_merge", Content: `append-proxy-groups: [{name: Every, type: select, include-all: true}]`}}
	r, err := Compile(ctx, snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	for _, w := range r.Warnings {
		if strings.Contains(w.Message, secret) || strings.Contains(w.Message, wgPrivate) {
			t.Fatalf("a warning leaks a secret: %s", w.Message)
		}
	}

	proxies := map[string]catalog.Config{}
	for _, p := range listOf(r.Config["proxies"]) {
		proxies[text(asMap(p)["name"])] = asMap(p)
	}
	name := func(n string) string { return r.NameByNodeID[id[n]] }
	frontName := name("T") + " · 前置"
	tr := proxies[name("T")]
	if tr["dialer-proxy"] != frontName || tr["sni"] != "t.example.com" || joinList(tr["alpn"]) != "http/1.1" || tr[catalog.FrontProxyKey] != nil {
		t.Errorf("trojan on mihomo behind its front: %v", tr)
	}
	if f := proxies[frontName]; f["type"] != "http" || f["tls"] != true {
		t.Errorf("front proxy outbound: %v", f)
	}
	if h := proxies[name("H")]; h["ports"] != "20000-30000" || h["hop-interval"] != "30" || h["up"] != "100 Mbps" {
		t.Errorf("hysteria2: %v", h)
	}
	if s := proxies[name("S")]; s["plugin"] != "obfs" || asMap(s["plugin-opts"])["mode"] != "tls" {
		t.Errorf("shadowsocks obfs: %v", s)
	}
	if w := proxies[name("W")]; w["private-key"] != wgPrivate || w["public-key"] != wgPublic || w["ip"] != "10.0.0.2" {
		t.Errorf("wireguard: %v", w)
	}
	if k := proxies[name("K")]; k["udp"] != false || k["username"] != "u" {
		t.Errorf("socks5 with its patch: %v", k)
	}
	for _, n := range []string{"R", "V"} {
		if p := proxies[name(n)]; p["type"] != "socks5" || p["server"] != "127.0.0.1" {
			t.Errorf("%s runs on Xray behind a local socks: %v", n, p)
		}
	}

	plugin := asMap(r.Config[xrayKey])
	outbounds := listOf(plugin["outbounds"])
	if len(outbounds) != 2 {
		t.Fatalf("want 2 Xray outbounds, got %d", len(outbounds))
	}
	byAddress := map[string]catalog.Config{}
	for _, o := range outbounds {
		vnext := listOf(asMap(asMap(o)["settings"])["vnext"])
		byAddress[text(asMap(vnext[0])["address"])] = asMap(o)
	}
	ro := byAddress["r.example.com"]
	user := asMap(listOf(asMap(listOf(asMap(ro["settings"])["vnext"])[0])["users"])[0])
	rs := asMap(asMap(ro["streamSettings"])["realitySettings"])
	if user["flow"] != "xtls-rprx-vision" || user["id"] != uuid || rs["publicKey"] != reality || rs["shortId"] != "0123abcd" ||
		rs["fingerprint"] != "chrome" || rs["serverName"] != "www.example.com" {
		t.Errorf("REALITY, uTLS and flow reach Xray: %v", ro)
	}
	vs := byAddress["v.example.com"]
	tls := asMap(asMap(vs["streamSettings"])["tlsSettings"])
	if joinList(tls["alpn"]) != "h2,http/1.1" || tls["fingerprint"] != "firefox" || text(asMap(vs["streamSettings"])["network"]) != "ws" {
		t.Errorf("ALPN, uTLS and transport reach Xray: %v", vs)
	}

	for _, g := range listOf(r.Config["proxy-groups"]) {
		group := asMap(g)
		for _, member := range stringsOf(group["proxies"]) {
			if member == frontName {
				t.Errorf("group %v lists the front proxy", group["name"])
			}
		}
		if group["name"] == "Every" && !excluded(t, text(group["exclude-filter"]), frontName) {
			t.Errorf("include-all group does not exclude the front proxy: %v", group)
		}
	}
}

func joinList(v any) string { return strings.Join(stringsOf(v), ",") }
