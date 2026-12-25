package policy

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// Synthetic key material: well-formed, never real.
var (
	auditUUID      = "11111111-2222-4333-8444-555555555555"
	auditWGPrivate = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x01", 32)))
	auditWGPublic  = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x02", 32)))
	auditReality   = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\x03", 32)))
	auditSS2022    = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x04", 16)))
	auditPin       = strings.Repeat("ab", 32)
)

type auditCase struct {
	label string
	spec  catalog.Config
	// legal is this test's own reading of the matrix, written apart from
	// catalog.CheckNodeSpec so the two check each other.
	legal bool
}

func auditBase(proto string) catalog.Config {
	return catalog.Config{"name": "audit", "type": proto, "server": "edge.invalid", "port": int64(443)}
}

// carrierCases enumerates VLESS/VMess/Trojan over every transport, security
// layer, vision, ECH, uTLS and front-proxy form.
func carrierCases() []auditCase {
	var out []auditCase
	transports := []string{"tcp", "ws", "httpupgrade", "grpc", "http", "xhttp"}
	for _, proto := range []string{"vless", "vmess", "trojan"} {
		for _, network := range transports {
			for _, security := range []string{"none", "tls", "reality"} {
				for _, vision := range []bool{false, true} {
					for _, ech := range []bool{false, true} {
						for _, utls := range []bool{false, true} {
							for _, front := range []string{"", "dialer", "embedded"} {
								out = append(out, carrierCase(proto, network, security, vision, ech, utls, front))
							}
						}
					}
				}
			}
		}
	}
	return out
}

func carrierCase(proto, network, security string, vision, ech, utls bool, front string) auditCase {
	p := auditBase(proto)
	sni := "servername"
	switch proto {
	case "vless", "vmess":
		p["uuid"] = auditUUID
	case "trojan":
		p["password"] = "synthetic"
		sni = "sni"
	}
	switch network {
	case "tcp":
	case "ws":
		p["network"], p["ws-opts"] = "ws", catalog.Config{"path": "/ws", "headers": catalog.Config{"Host": "cdn.invalid"}}
	case "httpupgrade":
		p["network"], p["ws-opts"] = "ws", catalog.Config{"path": "/up", "v2ray-http-upgrade": true}
	case "grpc":
		p["network"], p["grpc-opts"] = "grpc", catalog.Config{"grpc-service-name": "svc"}
	case "http":
		p["network"], p["http-opts"] = "http", catalog.Config{"path": []any{"/"}, "headers": catalog.Config{"Host": []any{"cdn.invalid"}}}
	case "xhttp":
		p["network"], p["xhttp-opts"] = "xhttp", catalog.Config{"path": "/x", "mode": "auto"}
	}
	switch security {
	case "tls":
		if proto != "trojan" {
			p["tls"] = true
		}
		p[sni] = "edge.invalid"
	case "reality":
		if proto != "trojan" {
			p["tls"] = true
		}
		p[sni] = "www.example.invalid"
		p["reality-opts"] = catalog.Config{"public-key": auditReality, "short-id": "0123abcd"}
	}
	if vision {
		p["flow"] = "xtls-rprx-vision"
	}
	if ech {
		p["ech-opts"] = catalog.Config{"enable": true, "query-server-name": "ech.invalid"}
	}
	if utls {
		p["client-fingerprint"] = "chrome"
	}
	switch front {
	case "dialer":
		p["dialer-proxy"] = "Front"
	case "embedded":
		p[catalog.FrontProxyKey] = catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080)}
	}
	legal := true
	// Trojan's TLS is implicit: its "none" is TLS without an SNI.
	switch {
	case proto == "trojan" && network == "http":
		legal = false
	case security == "reality" && (proto == "vmess" || network == "ws" || network == "httpupgrade" || network == "http"):
		legal = false
	case security == "reality" && ech:
		legal = false
	}
	if vision && !(proto == "vless" && network == "tcp" && security != "none") {
		legal = false
	}
	// mihomo has no VMess/Trojan over XHTTP, and Xray cannot chain.
	if (proto == "vmess" || proto == "trojan") && network == "xhttp" && front != "" {
		legal = false
	}
	label := fmt.Sprintf("%s/%s/%s vision=%v ech=%v utls=%v front=%q", proto, network, security, vision, ech, utls, front)
	return auditCase{label, p, legal}
}

func otherCases(t *testing.T) []auditCase {
	var out []auditCase
	m := NewOpenVPNMaterial(t)
	add := func(label string, legal bool, p catalog.Config) { out = append(out, auditCase{label, p, legal}) }

	for _, cipher := range []string{"aes-128-gcm", "2022-blake3-aes-128-gcm"} {
		for _, plugin := range []string{"", "obfs-http", "obfs-tls", "v2ray-plugin", "obfs-bad"} {
			p := auditBase("ss")
			p["cipher"], p["password"] = cipher, "synthetic"
			if strings.HasPrefix(cipher, "2022-") {
				p["password"] = auditSS2022
			}
			switch plugin {
			case "obfs-http", "obfs-tls":
				p["plugin"], p["plugin-opts"] = "obfs", catalog.Config{"mode": strings.TrimPrefix(plugin, "obfs-"), "host": "bing.invalid"}
			case "v2ray-plugin":
				p["plugin"], p["plugin-opts"] = "v2ray-plugin", catalog.Config{"mode": "websocket", "host": "cdn.invalid"}
			case "obfs-bad":
				p["plugin"], p["plugin-opts"] = "obfs", catalog.Config{"mode": "quic"}
			}
			add("ss "+cipher+" "+plugin, plugin != "obfs-bad", p)
		}
	}
	ss := auditBase("ss")
	ss["cipher"], ss["password"] = "2022-blake3-aes-256-gcm", auditSS2022
	add("ss 2022 short key", false, ss)

	for _, ports := range []string{"", "20000-30000"} {
		for _, hop := range []any{nil, "30", "30-60", "3", int64(30)} {
			for _, bw := range []string{"", "100 Mbps", "1", "0.1 Mbps", "65536 bps", "fast"} {
				for _, obfs := range []bool{false, true} {
					for _, insecure := range []bool{false, true} {
						p := auditBase("hysteria2")
						p["password"], p["sni"] = "synthetic", "edge.invalid"
						if ports != "" {
							p["ports"] = ports
						}
						if hop != nil {
							p["hop-interval"] = hop
						}
						if bw != "" {
							p["up"], p["down"] = bw, bw
						}
						if obfs {
							p["obfs"], p["obfs-password"] = "salamander", "synthetic"
						}
						if insecure {
							p["skip-cert-verify"] = true
						}
						legal := bw != "fast"
						if hop != nil {
							s, isText := hop.(string)
							legal = legal && isText && ports != "" && s != "3"
						}
						add(fmt.Sprintf("hy2 ports=%q hop=%v bw=%q obfs=%v insecure=%v", ports, hop, bw, obfs, insecure), legal, p)
					}
				}
			}
		}
	}
	hy := auditBase("hysteria2")
	hy["password"], hy["reality-opts"] = "synthetic", catalog.Config{"public-key": auditReality}
	add("hy2+reality", false, hy)
	hy = auditBase("hysteria2")
	hy["password"], hy["obfs"], hy["obfs-password"] = "synthetic", "salamander", "abc"
	add("hy2 short obfs password", false, hy)

	tuic := auditBase("tuic")
	tuic["uuid"], tuic["password"], tuic["sni"] = auditUUID, "synthetic", "edge.invalid"
	add("tuic", true, tuic)
	tuicV4 := auditBase("tuic")
	tuicV4["token"], tuicV4["sni"] = "synthetic", "edge.invalid"
	add("tuic token", true, tuicV4)
	anytls := auditBase("anytls")
	anytls["password"], anytls["client-fingerprint"] = "synthetic", "chrome"
	add("anytls utls", true, anytls)
	add("anytls front", true, with(anytls, "dialer-proxy", "Front"))

	wg := auditBase("wireguard")
	wg["private-key"], wg["public-key"], wg["ip"], wg["udp"] = auditWGPrivate, auditWGPublic, "10.0.0.2", true
	add("wg without allowed-ips", false, maps.Clone(wg))
	wg["allowed-ips"] = []any{"0.0.0.0/0", "::/0"}
	add("wg", true, wg)
	add("wg ipv4-only", true, with(wg, "ip-version", "ipv4"))
	add("wg mtu", true, with(wg, "mtu", int64(1280)))
	add("wg awg", true, with(wg, "amnezia-wg-option", catalog.Config{"jc": int64(4), "jmin": int64(40), "jmax": int64(70), "h1": int64(1)}))
	add("wg awg non-integer", false, with(wg, "amnezia-wg-option", catalog.Config{"jc": "four"}))
	add("wg bad private key", false, with(wg, "private-key", "c2hvcnQ="))
	add("wg ipv6 in ip", false, with(wg, "ip", "fd00::2"))
	add("wg mtu too small", false, with(wg, "mtu", int64(500)))
	add("wg front", true, with(wg, catalog.FrontProxyKey, catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080)}))

	ovpn := auditBase("openvpn")
	ovpn["ca"], ovpn["username"], ovpn["password"], ovpn["proto"] = m.CA, "user", "synthetic", "udp"
	add("ovpn plain", true, ovpn)
	add("ovpn tls-auth", true, with(with(ovpn, "tls-auth", m.StaticKey), "key-direction", "1"))
	add("ovpn tls-crypt", true, with(ovpn, "tls-crypt", m.StaticKey))
	add("ovpn tls-crypt-v2", true, with(ovpn, "tls-crypt-v2", m.TLSCryptV2))
	add("ovpn tls-crypt malformed", false, with(ovpn, "tls-crypt", "-----BEGIN OpenVPN Static key V1-----\nabcd\n-----END OpenVPN Static key V1-----"))
	add("ovpn tls-crypt-v2 malformed", false, with(ovpn, "tls-crypt-v2", m.StaticKey))
	add("ovpn two control keys", false, with(with(ovpn, "tls-auth", m.StaticKey), "tls-crypt", m.StaticKey))
	add("ovpn cert without key", false, with(ovpn, "cert", m.Cert))
	add("ovpn client cert", true, with(with(ovpn, "cert", m.Cert), "key", m.Key))
	add("ovpn key of another cert", false, with(with(ovpn, "cert", m.Cert), "key", m.StrangerKey))
	add("ovpn CA truncated", false, with(ovpn, "ca", m.CA[:len(m.CA)/2]))
	add("ovpn leaf certificate as CA", false, with(ovpn, "ca", m.Cert))
	add("ovpn without credentials", false, with(ovpn, "username", nil))
	add("ovpn CA is a key", false, with(ovpn, "ca", m.Key))
	add("ovpn encrypted key", false, with(with(ovpn, "cert", m.Cert), "key", strings.Replace(m.Key, "PRIVATE KEY", "ENCRYPTED PRIVATE KEY", 2)))
	add("ovpn tls-crypt-v2 bad length", false, with(ovpn, "tls-crypt-v2", wrongWKcLength(t, m.TLSCryptV2)))
	add("ovpn no CA", false, with(ovpn, "ca", "not pem"))
	add("ovpn fake CA body", false, with(ovpn, "ca", "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"))
	add("ovpn bad cipher", false, with(ovpn, "cipher", "BF-CBC"))

	socks := auditBase("socks5")
	add("socks5", true, socks)
	add("socks5 front", true, with(socks, "dialer-proxy", "Front"))
	http := auditBase("http")
	add("http", true, http)
	add("https", true, with(http, "tls", true))
	add("http embedded https front", true, with(http, catalog.FrontProxyKey, catalog.Config{"type": "http", "server": "front.invalid", "port": int64(8443), "tls": true}))
	add("socks front with tls", false, with(http, catalog.FrontProxyKey, catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080), "tls": true}))
	add("both front forms", false, with(with(http, "dialer-proxy", "Front"), catalog.FrontProxyKey, catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080)}))

	vless := auditBase("vless")
	vless["uuid"] = auditUUID
	add("vless+port hopping", false, with(vless, "ports", "20000-30000"))
	add("vless bad uuid", false, with(vless, "uuid", "not-a-uuid"))
	add("bad port", false, with(vless, "port", int64(70000)))
	add("bad pin", false, with(with(vless, "tls", true), "fingerprint", "abc"))
	add("pinned tls", true, with(with(with(vless, "tls", true), "fingerprint", auditPin), "skip-cert-verify", true))
	return out
}

func with(p catalog.Config, key string, value any) catalog.Config {
	out := maps.Clone(p)
	out[key] = value
	return out
}

// xrayStreams and xraySecurities are what Xray v26 accepts in the
// outbounds MimoX writes.
var (
	xrayProtocols  = []string{"vless", "vmess", "trojan", "shadowsocks", "hysteria", "wireguard"}
	xrayStreams    = []string{"tcp", "ws", "httpupgrade", "grpc", "xhttp", "hysteria"}
	xraySecurities = []string{"none", "tls", "reality"}
)

// checkXrayOutbound asserts an outbound uses only fields Xray reads.
func checkXrayOutbound(t *testing.T, label string, o catalog.Config) {
	t.Helper()
	for key := range o {
		if key != "protocol" && key != "settings" && key != "streamSettings" {
			t.Errorf("%s: Xray outbound has unsupported field %q", label, key)
		}
	}
	if !slices.Contains(xrayProtocols, textValue(o["protocol"])) {
		t.Errorf("%s: unsupported Xray protocol %v", label, o["protocol"])
	}
	stream := mapValue(o["streamSettings"])
	if stream == nil {
		return
	}
	if !slices.Contains(xrayStreams, textValue(stream["network"])) {
		t.Errorf("%s: unsupported Xray network %v", label, stream["network"])
	}
	security := textValue(stream["security"])
	if !slices.Contains(xraySecurities, security) {
		t.Errorf("%s: unsupported Xray security %v", label, security)
	}
	if security == "reality" && (textValue(mapValue(stream["realitySettings"])["publicKey"]) == "" ||
		!slices.Contains([]string{"tcp", "grpc", "xhttp"}, textValue(stream["network"]))) {
		t.Errorf("%s: invalid REALITY outbound %v", label, stream)
	}
	if tls := mapValue(stream["tlsSettings"]); tls["allowInsecure"] != nil {
		t.Errorf("%s: Xray removed allowInsecure", label)
	}
	quic := mapValue(mapValue(stream["finalmask"])["quicParams"])
	for _, key := range []string{"brutalUp", "brutalDown"} {
		if raw := quic[key]; raw != nil {
			if bps, ok := hysteriaBytesPerSecond(raw); !ok || bps > 0 && bps < xrayMinBrutal {
				t.Errorf("%s: %s %v is under Xray's floor", label, key, raw)
			}
		}
	}
	if settings := mapValue(o["settings"]); textValue(o["protocol"]) == "wireguard" && settings["noKernelTun"] != true {
		t.Errorf("%s: WireGuard outbound must run without a kernel TUN", label)
	}
}

// entryCheck is what POST /v1/library/node runs before storing a node.
func entryCheck(spec catalog.Config) error {
	if err := catalog.CheckNodeSpec(spec); err != nil {
		return err
	}
	xray, _ := XrayFor(spec)
	_, _, err := ResyncNode(NodeEdit{MihomoSpec: spec, StoredXray: xray, Engine: "auto"})
	return err
}

func TestComboAudit(t *testing.T) {
	cases := append(carrierCases(), otherCases(t)...)
	if len(cases) < 1500 {
		t.Fatalf("the audit enumerates only %d combinations", len(cases))
	}
	var legal, xrayRuns int
	for _, c := range cases {
		err := entryCheck(c.spec)
		if (err == nil) != c.legal {
			t.Errorf("%s: entry check %v, want legal=%v", c.label, err, c.legal)
			continue
		}
		if !c.legal {
			continue
		}
		legal++
		xray, reason := XrayFor(c.spec)
		mihomo := mihomoBlocker(c.spec, xray) == ""
		if !mihomo && xray == nil {
			t.Errorf("%s: legal, but no engine runs it (%s)", c.label, reason)
		}
		front := c.spec["dialer-proxy"] != nil || c.spec[catalog.FrontProxyKey] != nil
		if front && xray != nil {
			t.Errorf("%s: a front proxy must run on mihomo, not Xray", c.label)
		}
		if xray == nil && reason == "" {
			t.Errorf("%s: Xray refused without a reason", c.label)
		}
		if xray != nil {
			xrayRuns++
			checkXrayOutbound(t, c.label, xray)
		}
		// The stored-node path agrees with the converter.
		node := catalog.Node{ID: 1, Engine: "xray", MihomoSpec: c.spec, XrayOutbound: xray}
		if got, issue := DecideEngine(node); (got == nil) != (xray == nil) || xray == nil && issue == nil {
			t.Errorf("%s: DecideEngine on xray disagrees: %v %+v", c.label, got != nil, issue)
		}
	}
	if legal == 0 || xrayRuns == 0 {
		t.Fatalf("audit is vacuous: %d legal, %d on Xray", legal, xrayRuns)
	}
}

func TestFrontProxyNeverRunsOnXray(t *testing.T) {
	spec := auditBase("vless")
	spec["uuid"], spec["tls"], spec["servername"] = auditUUID, true, "edge.invalid"
	xray, _ := XrayFor(spec)
	if xray == nil {
		t.Fatal("plain VLESS+TLS should run on Xray")
	}
	node := catalog.Node{ID: 7, Engine: "xray", MihomoSpec: spec, XrayOutbound: xray,
		UserPatch: catalog.Config{catalog.FrontProxyKey: catalog.Config{"type": "http", "server": "front.invalid", "port": int64(3128)}}}
	got, issue := DecideEngine(node)
	if got != nil || issue == nil || issue.Code != "engine_unsupported" || issue.Field == nil || *issue.Field != catalog.FrontProxyKey {
		t.Fatalf("a front proxy must be refused on Xray: %v %+v", got, issue)
	}
	if !strings.Contains(issue.Explain("Edge"), catalog.FrontProxyKey) {
		t.Fatalf("the refusal must name the front proxy: %s", issue.Explain("Edge"))
	}
	node.Engine = "auto"
	if got, issue := DecideEngine(node); got != nil || issue != nil {
		t.Fatalf("auto must run a front-proxied node on mihomo: %v %+v", got, issue)
	}
	if usable := UsableEngines(node); !slices.Equal(usable, []string{"mihomo"}) {
		t.Fatalf("usable engines with a front proxy: %v", usable)
	}
}

func TestUsableEnginesLeavesOutMihomoForXHTTPVMess(t *testing.T) {
	spec := auditBase("vmess")
	spec["uuid"], spec["cipher"], spec["network"] = auditUUID, "auto", "xhttp"
	xray, reason := XrayFor(spec)
	node := catalog.Node{ID: 1, Engine: "auto", MihomoSpec: spec, XrayOutbound: xray}
	if usable := UsableEngines(node); !slices.Equal(usable, []string{"xray"}) {
		t.Fatalf("usable engines of VMess over XHTTP: %v (%s)", usable, reason)
	}
}

// A Clash subscription brings nodes without an Xray outbound; they run on
// Xray like the same node from a share link.
func TestClashNodeRunsOnXray(t *testing.T) {
	spec := auditBase("vless")
	spec["uuid"], spec["tls"], spec["servername"] = auditUUID, true, "edge.invalid"
	node := catalog.Node{ID: 1, Engine: "auto", MihomoSpec: spec}
	if usable := UsableEngines(node); !slices.Equal(usable, []string{"mihomo", "xray"}) {
		t.Fatalf("usable engines: %v", usable)
	}
	if got, issue := DecideEngine(node); got != nil || issue != nil {
		t.Fatalf("auto must stay on mihomo: %v %+v", got, issue)
	}
	stored, engine, err := ResyncNode(NodeEdit{MihomoSpec: spec, Engine: "xray", EngineSet: true})
	if err != nil || engine != "xray" || stored != nil {
		t.Fatalf("choosing Xray: %v %q %v", stored, engine, err)
	}
	node.Engine = "xray"
	if got, issue := DecideEngine(node); got["protocol"] != "vless" || issue != nil {
		t.Fatalf("on Xray: %v %+v", got, issue)
	}
	spec["skip-cert-verify"] = true
	if _, _, err := ResyncNode(NodeEdit{MihomoSpec: spec, Engine: "xray", EngineSet: true}); err == nil || !strings.Contains(err.Error(), "skip-cert-verify") {
		t.Fatalf("the refusal must say why: %v", err)
	}
	if _, issue := DecideEngine(node); issue == nil || issue.Field == nil || !strings.Contains(*issue.Field, "skip-cert-verify") {
		t.Fatalf("a node locked to Xray that Xray cannot run: %+v", issue)
	}
}

// wrongWKcLength re-encodes a tls-crypt-v2 client key with a WKc length
// trailer that does not match.
func wrongWKcLength(t *testing.T, key string) string {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		t.Fatal("fixture tls-crypt-v2 key is not PEM")
	}
	block.Bytes[len(block.Bytes)-1]++
	return string(pem.EncodeToMemory(block))
}
