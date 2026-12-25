package policy_test

// The parsers live in catalog; they are tested here with the real Xray
// converter the product passes them, which catalog may not import.

import (
	"encoding/base64"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// Synthetic key material: well-formed, never real.
var (
	testWGPrivate = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x11", 32)))
	testWGPublic  = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x12", 32)))
	testReality   = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\x13", 32)))
)

func xrayOf(spec catalog.Config) catalog.Config {
	out, _ := policy.XrayFor(spec)
	return out
}

func importNodes(t *testing.T, text string) ([]catalog.SubscriptionNode, []string) {
	t.Helper()
	nodes, warnings, err := catalog.ParseNodeImport(text, xrayOf)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	return nodes, warnings
}

func byName(nodes []catalog.SubscriptionNode) map[string]catalog.SubscriptionNode {
	out := map[string]catalog.SubscriptionNode{}
	for _, n := range nodes {
		out[n.Name] = n
	}
	return out
}

func TestImportSingboxOutbounds(t *testing.T) {
	config := `{"log":{"level":"warn"},"outbounds":[
	  {"type":"selector","tag":"select","outbounds":["r"]},
	  {"type":"direct","tag":"direct"},
	  {"type":"vless","tag":"r","server":"r.invalid","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555","flow":"xtls-rprx-vision",
	   "tls":{"enabled":true,"server_name":"www.example.invalid","utls":{"enabled":true,"fingerprint":"chrome"},
	          "reality":{"enabled":true,"public_key":"` + testReality + `","short_id":"0123abcd"}}},
	  {"type":"vmess","tag":"w","server":"w.invalid","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555","security":"auto",
	   "tls":{"enabled":true,"server_name":"w.invalid","ech":{"enabled":true,"query_server_name":"ech.invalid"}},
	   "transport":{"type":"ws","path":"/ws","headers":{"Host":"cdn.invalid"}}},
	  {"type":"trojan","tag":"g","server":"g.invalid","server_port":443,"password":"synthetic","transport":{"type":"grpc","service_name":"svc"}},
	  {"type":"shadowsocks","tag":"s","server":"s.invalid","server_port":8388,"method":"aes-128-gcm","password":"synthetic",
	   "plugin":"obfs-local","plugin_opts":"obfs=http;obfs-host=bing.invalid"},
	  {"type":"hysteria2","tag":"h","server":"h.invalid","server_ports":["20000:30000"],"hop_interval":"30s","up_mbps":100,"down_mbps":200,
	   "password":"synthetic","obfs":{"type":"salamander","password":"synthetic"},"tls":{"enabled":true,"server_name":"h.invalid"}},
	  {"type":"tuic","tag":"t","server":"t.invalid","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555","password":"synthetic","congestion_control":"bbr","heartbeat":"10s"},
	  {"type":"socks","tag":"k","server":"k.invalid","server_port":1080,"username":"u","password":"synthetic","detour":"r"},
	  {"type":"http","tag":"p","server":"p.invalid","server_port":8443,"tls":{"enabled":true}},
	  {"type":"vless","tag":"broken","server":"b.invalid","server_port":443}
	],"endpoints":[{"type":"wireguard","tag":"wg","address":["10.0.0.2/32"],"private_key":"` + testWGPrivate + `",
	  "peers":[{"address":"wg.invalid","port":51820,"public_key":"` + testWGPublic + `","allowed_ips":["0.0.0.0/0"]}]}]}`
	nodes, warnings := importNodes(t, config)
	got := byName(nodes)
	if len(nodes) != 9 || len(warnings) != 1 || !strings.Contains(warnings[0], "outbound 11 (vless)") || !strings.Contains(warnings[0], "uuid") {
		t.Fatalf("want 9 nodes and one warning for the broken outbound: %d %q", len(nodes), warnings)
	}
	r := got["r"].Spec
	if r["flow"] != "xtls-rprx-vision" || r["client-fingerprint"] != "chrome" || r["servername"] != "www.example.invalid" ||
		r["reality-opts"].(catalog.Config)["public-key"] != testReality || got["r"].XrayOutbound == nil {
		t.Fatalf("REALITY/uTLS/vision mapping: %v", r)
	}
	if w := got["w"].Spec; w["network"] != "ws" || w["tls"] != true || w["ech-opts"].(catalog.Config)["query-server-name"] != "ech.invalid" {
		t.Fatalf("ws/ECH mapping: %v", w)
	}
	if g := got["g"].Spec; g["network"] != "grpc" || g["grpc-opts"].(catalog.Config)["grpc-service-name"] != "svc" {
		t.Fatalf("grpc mapping: %v", g)
	}
	if s := got["s"]; s.Spec["plugin"] != "obfs" || s.XrayOutbound != nil {
		t.Fatalf("SS obfs runs on mihomo only: %v %v", s.Spec, s.XrayOutbound)
	}
	// mihomo reads milliseconds; as text the whole config fails to load.
	if u := got["t"].Spec; u["heartbeat-interval"] != int64(10000) {
		t.Fatalf("TUIC heartbeat: %v", u)
	}
	h := got["h"].Spec
	if h["ports"] != "20000-30000" || h["hop-interval"] != "30" || h["up"] != "100 Mbps" || h["obfs"] != "salamander" || h["port"] != int64(20000) {
		t.Fatalf("Hysteria2 mapping: %v", h)
	}
	if k := got["k"].Spec; k["type"] != "socks5" || k["dialer-proxy"] != "r" {
		t.Fatalf("SOCKS detour mapping: %v", k)
	}
	if p := got["p"].Spec; p["type"] != "http" || p["tls"] != true {
		t.Fatalf("HTTPS mapping: %v", p)
	}
	if wg := got["wg"].Spec; wg["type"] != "wireguard" || wg["ip"] != "10.0.0.2" || wg["public-key"] != testWGPublic {
		t.Fatalf("WireGuard endpoint mapping: %v", wg)
	}
}

func TestImportXrayConfig(t *testing.T) {
	config := `{"routing":{"rules":[]},"outbounds":[
	  {"protocol":"freedom","tag":"direct"},{"protocol":"blackhole","tag":"block"},{"protocol":"dns","tag":"dns-out"},
	  {"protocol":"vless","tag":"proxy","settings":{"vnext":[{"address":"r.invalid","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","encryption":"none","flow":"xtls-rprx-vision"}]}]},
	   "streamSettings":{"network":"tcp","security":"reality","realitySettings":{"publicKey":"` + testReality + `","fingerprint":"chrome","serverName":"www.example.invalid","shortId":"0123abcd"}}},
	  {"protocol":"vless","tag":"xonly","settings":{"vnext":[{"address":"x.invalid","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","encryption":"none"}]}]},
	   "streamSettings":{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"x.invalid"},"xhttpSettings":{"path":"/x","mode":"auto","extra":{"xPaddingBytes":"100-1000"}}}},
	  {"protocol":"trojan","tag":"chained","settings":{"servers":[{"address":"c.invalid","port":443,"password":"synthetic"}]},"proxySettings":{"tag":"proxy"}},
	  {"protocol":"socks","tag":"sock","settings":{"servers":[{"address":"k.invalid","port":1080,"users":[{"user":"u","pass":"synthetic"}]}]}}
	]}`
	nodes, warnings := importNodes(t, config)
	got := byName(nodes)
	if len(nodes) != 3 || len(warnings) != 1 || !strings.Contains(warnings[0], "chained") {
		t.Fatalf("want 3 proxies, freedom/blackhole/dns skipped and the chain warned: %d %q", len(nodes), warnings)
	}
	proxy := got["proxy"]
	if proxy.Spec == nil || proxy.XrayOutbound == nil || proxy.XrayOutbound["tag"] != nil || proxy.Spec["flow"] != "xtls-rprx-vision" {
		t.Fatalf("a lossless outbound gets both specs: %+v", proxy)
	}
	if x := got["xonly"]; x.Spec != nil || x.XrayOutbound == nil {
		t.Fatalf("an outbound mihomo cannot copy exactly stays Xray-only: %+v", x)
	}
	if s := got["sock"].Spec; s["type"] != "socks5" || s["username"] != "u" {
		t.Fatalf("SOCKS outbound: %v", s)
	}
}

func TestImportWireGuardConf(t *testing.T) {
	conf := "[Interface]\nPrivateKey = " + testWGPrivate + "\nAddress = 10.8.0.2/32\nDNS = 1.1.1.1\nJc = 4\nJmin = 40\nJmax = 70\nS1 = 0\nH1 = 1\n\n" +
		"[Peer]\nPublicKey = " + testWGPublic + "\nAllowedIPs = 0.0.0.0/0\nEndpoint = wg.invalid:51820 # comment\nPersistentKeepalive = 25\n"
	nodes, _ := importNodes(t, conf)
	spec := nodes[0].Spec
	if len(nodes) != 1 || spec["mtu"] != int64(1280) || spec["ip-version"] != "ipv4" || spec["ip"] != "10.8.0.2" || spec["persistent-keepalive"] != int64(25) {
		t.Fatalf("WireGuard defaults: %v", spec)
	}
	awg, _ := spec["amnezia-wg-option"].(catalog.Config)
	if awg["jc"] != int64(4) || awg["h1"] != int64(1) || awg["s1"] != int64(0) || nodes[0].XrayOutbound != nil {
		t.Fatalf("AmneziaWG options and mihomo-only: %v %v", awg, nodes[0].XrayOutbound)
	}
	if err := catalog.CheckNodeSpec(spec); err != nil {
		t.Fatalf("imported WireGuard fails the entry check: %v", err)
	}
	dual := strings.Replace(strings.Replace(conf, "Address = 10.8.0.2/32", "Address = 10.8.0.2/32, fd00::2/128\nMTU = 1400", 1), "DNS = 1.1.1.1\n", "", 1)
	dual = strings.NewReplacer("Jc = 4\n", "", "Jmin = 40\n", "", "Jmax = 70\n", "", "S1 = 0\n", "", "H1 = 1\n", "").Replace(dual)
	nodes, _ = importNodes(t, dual)
	if s := nodes[0].Spec; s["ip-version"] != nil || s["ipv6"] != "fd00::2" || s["mtu"] != int64(1400) || nodes[0].XrayOutbound == nil {
		t.Fatalf("dual-stack WireGuard: %v %v", s, nodes[0].XrayOutbound)
	}
	for _, bad := range []string{
		strings.Replace(conf, testWGPrivate, "bm90LWEta2V5", 1),
		strings.Replace(conf, "Address = 10.8.0.2/32", "Address = 10.8.0.999", 1),
		strings.Replace(conf, testWGPublic, testWGPublic[:20], 1),
	} {
		_, _, err := catalog.ParseNodeImport(bad, xrayOf)
		if err == nil || strings.Contains(err.Error(), "bm90") || strings.Contains(err.Error(), testWGPublic[:20]) {
			t.Fatalf("a bad WireGuard config must fail without echoing keys: %v", err)
		}
	}
}

// AmneziaWG 2 pads all four message types, takes ranges as headers and sends
// packets before the handshake. Losing one gives a node that cannot connect.
func TestImportAmneziaWG2Conf(t *testing.T) {
	iface := "[Interface]\nPrivateKey = " + testWGPrivate + "\nAddress = 10.8.0.2/32\n"
	peer := "[Peer]\nPublicKey = " + testWGPublic + "\nAllowedIPs = 0.0.0.0/0\nEndpoint = wg.invalid:51820\n"
	nodes, _ := importNodes(t, iface+"Jc = 4\nS3 = 20\nS4 = 8\nH1 = 100-200\nH2 = 300\nI1 = <b 0x0a1b><r 16><t>\n"+peer)
	want := catalog.Config{"jc": int64(4), "s3": int64(20), "s4": int64(8), "h1": "100-200", "h2": int64(300), "i1": "<b 0x0a1b><r 16><t>"}
	if awg, _ := nodes[0].Spec["amnezia-wg-option"].(catalog.Config); !maps.Equal(awg, want) {
		t.Fatalf("AmneziaWG 2 options = %v, want %v", awg, want)
	}
	for _, bad := range []string{"S3 = x", "S4 = 1281", "H1 = 200-100", "H1 = 1-4294967296", "H1 = -5", "I1 = plain", "I1 = <b 0x0a", "HeaderProtectionKey = " + testWGPublic} {
		if _, _, err := catalog.ParseNodeImport(iface+bad+"\n"+peer, xrayOf); err == nil || strings.Contains(err.Error(), testWGPublic) {
			t.Errorf("%.20s: must be refused without echoing it: %v", bad, err)
		}
	}
	// The engine reads its options line by line.
	if err := policy.CheckPatch(nodes[0].Spec, catalog.Config{"amnezia-wg-option": catalog.Config{"i1": "<t>\nprivate_key=0"}}, false); err == nil {
		t.Error("a packet with a line break was accepted")
	}
}

func TestWireGuardSinglePeerAndStrictFields(t *testing.T) {
	iface := "[Interface]\nPrivateKey = " + testWGPrivate + "\nAddress = 10.8.0.2/32\n"
	peer := "[Peer]\nPublicKey = " + testWGPublic + "\nAllowedIPs = 0.0.0.0/0\nEndpoint = wg.invalid:51820\n"
	if nodes, _ := importNodes(t, iface+peer); len(nodes) != 1 || nodes[0].Spec["peers"] != nil {
		t.Fatalf("one peer: %+v", nodes)
	}
	for name, text := range map[string]string{
		"two peers":       iface + peer + peer,
		"no peer":         iface + "[Peer]\n",
		"bad allowed-ips": iface + strings.Replace(peer, "0.0.0.0/0", "0.0.0.0/33", 1),
		"bad reserved":    strings.Replace(iface, "Address", "Reserved = 1,2\nAddress", 1) + peer,
		"jc too large":    iface + "Jc = 129\n" + peer,
		"jmin over jmax":  iface + "Jmin = 90\nJmax = 40\n" + peer,
		"h1 over uint32":  iface + "H1 = 4294967296\n" + peer,
	} {
		_, _, err := catalog.ParseNodeImport(text, xrayOf)
		if err == nil || strings.Contains(err.Error(), testWGPrivate[:12]) || strings.Contains(err.Error(), testWGPublic[:12]) {
			t.Errorf("%s: must be refused without echoing keys: %v", name, err)
		}
	}
	base := catalog.Config{"name": "W", "type": "wireguard", "server": "wg.invalid", "port": int64(51820),
		"private-key": testWGPrivate, "public-key": testWGPublic, "ip": "10.0.0.2"}
	for name, bad := range map[string]catalog.Config{
		"allowed-ips string": {"allowed-ips": "0.0.0.0/0"},
		"allowed-ips number": {"allowed-ips": int64(0)},
		"allowed-ips empty":  {"allowed-ips": []any{}},
		"allowed-ips blank":  {"allowed-ips": []any{""}},
		"reserved too big":   {"reserved": []any{int64(1), int64(2), int64(256)}},
		"reserved as string": {"reserved": "AAAA"},
		"pre-shared-key bad": {"pre-shared-key": "c2hvcnQ="},
		"awg negative":       {"amnezia-wg-option": catalog.Config{"s1": int64(-1)}},
		"awg s2 too large":   {"amnezia-wg-option": catalog.Config{"s2": int64(1281)}},
		"awg jmin over jmax": {"amnezia-wg-option": catalog.Config{"jmin": int64(80), "jmax": int64(10)}},
	} {
		spec := maps.Clone(base)
		maps.Copy(spec, bad)
		if err := catalog.CheckNodeSpec(spec); err == nil || strings.Contains(err.Error(), testWGPrivate[:12]) {
			t.Errorf("%s: want refusal without key material, got %v", name, err)
		}
	}
	good := maps.Clone(base)
	good["allowed-ips"] = []any{"0.0.0.0/0", "::/0"}
	good["amnezia-wg-option"] = catalog.Config{"jc": int64(128), "jmin": int64(0), "jmax": int64(1280), "h4": int64(4294967295)}
	if err := catalog.CheckNodeSpec(good); err != nil {
		t.Fatalf("edge values are legal: %v", err)
	}
}

// Every format passes the same entry check: a sing-box outbound the
// matrix refuses is dropped with a warning, not stored.
func TestEveryImportFormatMeetsTheEntryCheck(t *testing.T) {
	config := `{"outbounds":[
	  {"type":"hysteria2","tag":"hop","server":"h.invalid","server_port":443,"password":"synthetic","hop_interval":"2s","server_ports":["20000:30000"]},
	  {"type":"trojan","tag":"ok","server":"t.invalid","server_port":443,"password":"synthetic"}]}`
	nodes, warnings := importNodes(t, config)
	if len(nodes) != 1 || nodes[0].Name != "ok" || len(warnings) != 1 || !strings.Contains(warnings[0], "hop-interval") {
		t.Fatalf("the matrix applies to sing-box imports: %d %q", len(nodes), warnings)
	}
	if _, _, err := catalog.ParseNodeImport("ss://aes-128-gcm:synthetic@one.invalid:99999#Bad", xrayOf); err == nil {
		t.Fatal("a share link the matrix refuses must not import")
	}
}

func TestImportOpenVPN(t *testing.T) {
	m := policy.NewOpenVPNMaterial(t)
	profile := func(extra string) string {
		return "client\ndev tun\nproto udp\nremote vpn.invalid 1194\ncipher AES-256-GCM\nauth SHA256\nauth-user-pass\n" +
			"<ca>\n" + m.CA + "</ca>\n" + extra
	}
	nodes, _ := importNodes(t, profile("<tls-crypt>\n"+m.StaticKey+"</tls-crypt>\n"))
	spec := nodes[0].Spec
	if spec["type"] != "openvpn" || spec["server"] != "vpn.invalid" || spec["port"] != int64(1194) || spec["tls-crypt"] == nil || nodes[0].XrayOutbound != nil {
		t.Fatalf("native OpenVPN outbound: %v", spec)
	}
	nodes, _ = importNodes(t, profile("key-direction 1\n<tls-auth>\n"+m.StaticKey+"</tls-auth>\n<auth-user-pass>\nuser\nsynthetic\n</auth-user-pass>\n"))
	if s := nodes[0].Spec; s["key-direction"] != "1" || s["username"] != "user" {
		t.Fatalf("tls-auth and inline credentials: %v", s)
	}
	nodes, _ = importNodes(t, profile("<cert>\n"+m.Cert+"</cert>\n<key>\n"+m.Key+"</key>\n<tls-crypt-v2>\n"+m.TLSCryptV2+"</tls-crypt-v2>\n"))
	if s := nodes[0].Spec; s["cert"] == nil || s["key"] == nil || s["tls-crypt-v2"] == nil {
		t.Fatalf("client certificate and tls-crypt-v2: %v", s)
	}
	keyBody := strings.Split(m.Key, "\n")[1]
	for name, extra := range map[string]string{
		"malformed static key": "<tls-crypt>\n-----BEGIN OpenVPN Static key V1-----\nsecret-material\n-----END OpenVPN Static key V1-----\n</tls-crypt>\n",
		"static key unmarked":  "<tls-crypt>\n" + strings.Repeat(strings.Repeat("0e", 16)+"\n", 16) + "</tls-crypt>\n",
		"two control keys":     "<tls-auth>\n" + m.StaticKey + "</tls-auth>\n<tls-crypt>\n" + m.StaticKey + "</tls-crypt>\n",
		"tls-crypt-v2 shape":   "<tls-crypt-v2>\n" + m.StaticKey + "</tls-crypt-v2>\n",
		"key of another cert":  "<cert>\n" + m.Cert + "</cert>\n<key>\n" + m.StrangerKey + "</key>\n",
		"truncated cert":       "<cert>\n" + m.Cert[:len(m.Cert)-30] + "\n</cert>\n<key>\n" + m.Key + "</key>\n",
		"external key file":    "tls-crypt /etc/secret/ta.key\n",
		"unclosed tag":         "<cert>\n" + m.Cert,
		"x509 constraint":      "verify-x509-name server name\n",
	} {
		_, _, err := catalog.ParseNodeImport(profile(extra), xrayOf)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "0e0e") || strings.Contains(err.Error(), keyBody) {
			t.Errorf("%s: must be refused without echoing key material: %v", name, err)
		}
	}
	truncatedCA := strings.Replace(profile(""), m.CA, m.CA[:len(m.CA)/2], 1)
	if _, _, err := catalog.ParseNodeImport(truncatedCA, xrayOf); err == nil {
		t.Error("a truncated CA must be refused")
	}
}

func TestImportKeepsShareLinkBehaviour(t *testing.T) {
	links := "ss://aes-128-gcm:synthetic@one.invalid:8388#One\nvless://not-a-link\nss://aes-128-gcm:synthetic@two.invalid:8388#Two\n"
	nodes, warnings := importNodes(t, links)
	if len(nodes) != 2 || len(warnings) != 1 || !strings.HasPrefix(warnings[0], "line 2") || strings.Contains(warnings[0], "not-a-link") {
		t.Fatalf("a bad line is a warning: %d %q", len(nodes), warnings)
	}
	wrapped := base64.StdEncoding.EncodeToString([]byte(links))
	if nodes, _ := importNodes(t, wrapped); len(nodes) != 2 {
		t.Fatalf("base64-wrapped list: %d nodes", len(nodes))
	}
	if _, _, err := catalog.ParseNodeImport(strings.Repeat("a", catalog.MaxNodeImportBytes+1), xrayOf); err == nil {
		t.Fatal("an oversized import must be refused")
	}
	if _, _, err := catalog.ParseNodeImport(`{"inbounds":[]}`, xrayOf); err == nil {
		t.Fatal("JSON without outbounds must be refused")
	}
}

func TestExportShareLinkRoundTripsAndListsLostFields(t *testing.T) {
	specs := []catalog.Config{
		{"name": "R", "type": "vless", "server": "r.invalid", "port": int64(443), "uuid": "11111111-2222-4333-8444-555555555555", "flow": "xtls-rprx-vision",
			"tls": true, "servername": "www.example.invalid", "client-fingerprint": "chrome", "reality-opts": catalog.Config{"public-key": testReality, "short-id": "0123abcd"}},
		{"name": "H", "type": "hysteria2", "server": "h.invalid", "port": int64(443), "password": "synthetic", "ports": "20000-30000", "hop-interval": "30", "sni": "h.invalid"},
		{"name": "W", "type": "wireguard", "server": "wg.invalid", "port": int64(51820), "private-key": testWGPrivate, "public-key": testWGPublic, "ip": "10.0.0.2", "mtu": int64(1280), "udp": true},
		{"name": "S", "type": "socks5", "server": "k.invalid", "port": int64(1080), "username": "u", "password": "synthetic", "udp": true},
		{"name": "A", "type": "anytls", "server": "a.invalid", "port": int64(443), "password": "synthetic", "sni": "a.invalid", "udp": true},
	}
	for _, spec := range specs {
		e := catalog.ExportShareLink(spec)
		nodes, warnings, err := catalog.ParseShareLinks(e.Link)
		if err != nil || len(warnings) != 0 || len(nodes) != 1 {
			t.Fatalf("%s: exported link does not parse: %v %q", spec["name"], err, warnings)
		}
		back := nodes[0].Spec
		for key, want := range spec {
			if strings.Contains(strings.Join(e.LostFields, ","), key) {
				continue
			}
			if got := back[key]; key != "udp" && !sameJSON(got, want) {
				t.Errorf("%s: %s came back as %v, want %v", spec["name"], key, got, want)
			}
		}
	}
	if e := catalog.ExportShareLink(specs[1]); strings.Join(e.LostFields, ",") != "hop-interval" {
		t.Fatalf("hop-interval has no link form: %v", e.LostFields)
	}
	if e := catalog.ExportShareLink(catalog.Config{"name": "O", "type": "openvpn", "ca": "ca"}); e.Link != "" || strings.Join(e.LostFields, ",") != "ca" {
		t.Fatalf("OpenVPN has no link: %+v", e)
	}
}

func sameJSON(a, b any) bool {
	x, e1 := catalog.CanonicalJSON(a)
	y, e2 := catalog.CanonicalJSON(b)
	return e1 == nil && e2 == nil && x == y
}

func TestExportListsEveryUnwrittenSubfield(t *testing.T) {
	uuid := "11111111-2222-4333-8444-555555555555"
	for name, c := range map[string]struct {
		spec catalog.Config
		want string
	}{
		"reality extras": {catalog.Config{"name": "R", "type": "vless", "server": "r.invalid", "port": int64(443), "uuid": uuid, "tls": true,
			"reality-opts": catalog.Config{"public-key": testReality, "short-id": "ab", "spider-x": "/x", "support-x25519mlkem768": true}},
			"reality-opts.spider-x,reality-opts.support-x25519mlkem768"},
		"ech extras": {catalog.Config{"name": "E", "type": "vless", "server": "e.invalid", "port": int64(443), "uuid": uuid, "tls": true,
			"ech-opts": catalog.Config{"enable": true, "config": "AEX+", "query-server-name": "q.invalid"}},
			"ech-opts.query-server-name"},
		"ech under reality": {catalog.Config{"name": "E", "type": "vless", "server": "e.invalid", "port": int64(443), "uuid": uuid, "tls": true,
			"reality-opts": catalog.Config{"public-key": testReality}, "ech-opts": catalog.Config{"enable": true}},
			"ech-opts"},
		"ss plugin unknown option": {catalog.Config{"name": "S", "type": "ss", "server": "s.invalid", "port": int64(8388), "cipher": "aes-128-gcm",
			"password": "synthetic", "plugin": "obfs", "plugin-opts": catalog.Config{"mode": "tls", "host": "h.invalid", "fast-open": true}},
			"plugin-opts.fast-open"},
		"ss plugin unsupported": {catalog.Config{"name": "S", "type": "ss", "server": "s.invalid", "port": int64(8388), "cipher": "aes-128-gcm",
			"password": "synthetic", "plugin": "kcptun", "plugin-opts": catalog.Config{"key": "k"}},
			"plugin,plugin-opts"},
		"xhttp extras": {catalog.Config{"name": "X", "type": "vless", "server": "x.invalid", "port": int64(443), "uuid": uuid, "tls": true, "network": "xhttp",
			"xhttp-opts": catalog.Config{"path": "/x", "mode": "auto", "extra": catalog.Config{"xPaddingBytes": "100-1000"}, "no-grpc-header": true}},
			"xhttp-opts.extra,xhttp-opts.no-grpc-header"},
		"ws headers and empties": {catalog.Config{"name": "W", "type": "vless", "server": "w.invalid", "port": int64(443), "uuid": uuid, "network": "ws",
			"ws-opts": catalog.Config{"path": "/ws", "headers": catalog.Config{"Host": "cdn.invalid", "User-Agent": "ua"}, "early-data-header-name": "",
				"empty": catalog.Config{}}, "alpn": []any{}},
			"ws-opts.headers.User-Agent"},
	} {
		e := catalog.ExportShareLink(c.spec)
		if got := strings.Join(e.LostFields, ","); got != c.want || e.Link == "" {
			t.Errorf("%s: lostFields %q, want %q (link %t)", name, got, c.want, e.Link != "")
		}
	}
}

func TestJSONImportIsStrict(t *testing.T) {
	valid := `{"outbounds":[{"type":"trojan","tag":"T","server":"t.invalid","server_port":443,"password":"synthetic"}]}`
	if nodes, _ := importNodes(t, valid); len(nodes) != 1 {
		t.Fatal("the valid config imports")
	}
	for name, text := range map[string]string{
		"extra brace":    valid + "}",
		"trailing word":  valid + " garbage",
		"second object":  valid + `{"outbounds":[]}`,
		"too deep":       `{"outbounds":[{"type":"trojan","x":` + strings.Repeat("[", 64) + strings.Repeat("]", 64) + `}]}`,
		"deep in string": `{"outbounds":[{"type":"trojan","tag":"` + strings.Repeat("[", 100) + `"}]` + strings.Repeat("]", 70) + `}`,
	} {
		if _, _, err := catalog.ParseNodeImport(text, xrayOf); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
	// Brackets inside strings do not count toward the depth.
	quoted := `{"outbounds":[{"type":"trojan","tag":"` + strings.Repeat("[{", 50) + `","server":"t.invalid","server_port":443,"password":"synthetic"}]}`
	if nodes, _ := importNodes(t, quoted); len(nodes) != 1 {
		t.Fatal("brackets in strings are text")
	}
}

func TestWireGuardAllowedIPsAtEveryEntry(t *testing.T) {
	conf := "[Interface]\nPrivateKey = " + testWGPrivate + "\nAddress = 10.8.0.2/32\n[Peer]\nPublicKey = " + testWGPublic + "\nEndpoint = wg.invalid:51820\n"
	if _, _, err := catalog.ParseNodeImport(conf, xrayOf); err == nil || !strings.Contains(err.Error(), "AllowedIPs") {
		t.Errorf(".conf without AllowedIPs: %v", err)
	}
	if _, _, err := catalog.ParseNodeImport(conf+"AllowedIPs =\n", xrayOf); err == nil {
		t.Error(".conf with empty AllowedIPs must be refused")
	}
	singbox := func(allowed string) string {
		return `{"endpoints":[{"type":"wireguard","tag":"W","address":["10.0.0.2/32"],"private_key":"` + testWGPrivate +
			`","peers":[{"address":"wg.invalid","port":51820,"public_key":"` + testWGPublic + `"` + allowed + `}]}]}`
	}
	for name, allowed := range map[string]string{"missing": "", "empty": `,"allowed_ips":[]`, "invalid": `,"allowed_ips":["10.0.0.0/40"]`} {
		if nodes, _, err := catalog.ParseNodeImport(singbox(allowed), xrayOf); err == nil && len(nodes) > 0 {
			t.Errorf("sing-box WireGuard with %s allowed_ips must not import: %+v", name, nodes)
		}
	}
	if nodes, _ := importNodes(t, singbox(`,"allowed_ips":["10.0.0.0/8"]`)); len(nodes) != 1 {
		t.Error("sing-box WireGuard with allowed_ips imports")
	}
	link := "wireguard://" + url.QueryEscape(testWGPrivate) + "@wg.invalid:51820?publickey=" + url.QueryEscape(testWGPublic) + "&address=10.0.0.2"
	nodes, _ := importNodes(t, link+"#W")
	if got := nodes[0].Spec["allowed-ips"]; !sameJSON(got, []any{"0.0.0.0/0", "::/0"}) {
		t.Errorf("a link without allowed IPs is the full tunnel: %v", got)
	}
	nodes, _ = importNodes(t, link+"&allowedips=10.0.0.0/8,fd00::/8#W")
	if got := nodes[0].Spec["allowed-ips"]; !sameJSON(got, []any{"10.0.0.0/8", "fd00::/8"}) {
		t.Errorf("listed allowed IPs are kept: %v", got)
	}
	if e := catalog.ExportShareLink(nodes[0].Spec); !strings.Contains(e.Link, "allowedips=") || slices.Contains(e.LostFields, "allowed-ips") {
		t.Errorf("export writes allowed IPs: %+v", e)
	}
	for _, bad := range []string{link + "&allowedips=#W", link + "&allowedips=10.0.0.0/40#W"} {
		if _, _, err := catalog.ParseNodeImport(bad, xrayOf); err == nil {
			t.Errorf("%s must be refused", bad[len(bad)-25:])
		}
	}
}

func TestOpenVPNCAAndCredentialsAtTheParser(t *testing.T) {
	m := policy.NewOpenVPNMaterial(t)
	profile := "client\nproto udp\nremote vpn.invalid 1194\nauth-user-pass\n<ca>\n" + m.CA + "</ca>\n"
	nodes, warnings := importNodes(t, profile)
	if !nodes[0].NeedsReview || len(warnings) != 0 {
		t.Fatalf("bare auth-user-pass is imported for review: %+v %q", nodes[0], warnings)
	}
	if err := catalog.CheckNodeSpec(nodes[0].Spec); err == nil {
		t.Fatal("the node cannot pass the entry check until it has credentials")
	}
	leafAsCA := strings.Replace(profile, m.CA, m.Cert, 1)
	if _, _, err := catalog.ParseNodeImport(leafAsCA, xrayOf); err == nil || !strings.Contains(err.Error(), "not a CA") {
		t.Fatalf("a leaf certificate as CA: %v", err)
	}
}

func TestJSONImportDepthBoundary(t *testing.T) {
	// The document, outbounds and the outbound make three levels; the
	// arrays under "x" make up the rest.
	nested := func(depth int) string {
		return `{"outbounds":[{"type":"trojan","tag":"T","server":"t.invalid","server_port":443,"password":"synthetic","x":` +
			strings.Repeat("[", depth-3) + strings.Repeat("]", depth-3) + `}]}`
	}
	if nodes, _ := importNodes(t, nested(64)); len(nodes) != 1 {
		t.Fatal("64 levels import")
	}
	if _, _, err := catalog.ParseNodeImport(nested(65), xrayOf); err == nil || !strings.Contains(err.Error(), "64") {
		t.Fatalf("65 levels must be refused: %v", err)
	}
}
