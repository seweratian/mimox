package policy

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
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

func TestCheckPatchFieldPolicy(t *testing.T) {
	valid := auditBase("trojan")
	valid["password"] = "synthetic"
	// An upstream node the matrix does not pass as it came.
	upstream := with(with(auditBase("vless"), "uuid", "upstream-id-not-a-uuid"), "x-upstream-extension", catalog.Config{"keep": true})
	front := catalog.Config{"type": "socks5", "server": "front.invalid", "port": int64(1080)}
	for _, c := range []struct {
		name  string
		base  catalog.Config
		patch catalog.Config
		own   bool
		ok    bool
	}{
		{"type change", valid, catalog.Config{"type": "vless"}, false, false},
		{"type removal", upstream, catalog.Config{"type": nil}, false, false},
		{"reserved field", valid, catalog.Config{"x-managed": true}, true, false},
		{"own front proxy", valid, catalog.Config{catalog.FrontProxyKey: front}, true, true},
		{"own bad front type", valid, catalog.Config{catalog.FrontProxyKey: with(front, "type", "ftp")}, true, false},
		{"valid upstream must stay valid", valid, catalog.Config{"port": int64(0)}, false, false},
		{"upstream keeps extensions", upstream, catalog.Config{"udp": false, "name": "Renamed"}, false, true},
		{"upstream front proxy", upstream, catalog.Config{catalog.FrontProxyKey: front}, false, true},
		{"upstream front removal", with(upstream, catalog.FrontProxyKey, front), catalog.Config{catalog.FrontProxyKey: nil}, false, true},
		{"upstream bad front", upstream, catalog.Config{catalog.FrontProxyKey: "socks5://front.invalid:1080"}, false, false},
		{"upstream front tls on socks", upstream, catalog.Config{catalog.FrontProxyKey: with(front, "tls", true)}, false, false},
		{"upstream front with dialer", with(upstream, "dialer-proxy", "Other"), catalog.Config{catalog.FrontProxyKey: front}, false, false},
		{"upstream port not a number", upstream, catalog.Config{"port": "https"}, false, false},
		{"upstream server removed", upstream, catalog.Config{"server": nil}, false, false},
		{"upstream tls as text", upstream, catalog.Config{"tls": "yes"}, false, false},
		{"upstream reality as list", upstream, catalog.Config{"reality-opts": []any{"x"}}, false, false},
		{"upstream alpn as number", upstream, catalog.Config{"alpn": int64(123)}, false, false},
		{"upstream alpn empty", upstream, catalog.Config{"alpn": []any{}}, false, false},
		{"upstream alpn list", upstream, catalog.Config{"alpn": []any{"h2"}}, false, true},
		{"upstream reality key as number", upstream, catalog.Config{"reality-opts": catalog.Config{"public-key": int64(123)}}, false, false},
		{"upstream reality short-id as list", upstream, catalog.Config{"reality-opts": catalog.Config{"short-id": []any{}}}, false, false},
		{"upstream ws headers as text", upstream, catalog.Config{"ws-opts": catalog.Config{"headers": "Host: x"}}, false, false},
		{"upstream uuid removed", upstream, catalog.Config{"uuid": nil}, false, false},
		{"upstream reserved field removed", with(upstream, "sni", "s.invalid"), catalog.Config{"sni": nil, "x-upstream-extension": nil}, false, false},
		{"upstream optional cleared", with(upstream, "sni", "s.invalid"), catalog.Config{"sni": nil, "client-fingerprint": nil}, false, true},
		{"upstream unknown extension edited", upstream, catalog.Config{"upstream-tuning": catalog.Config{"any": []any{int64(1)}}}, false, true},
	} {
		if err := CheckPatch(c.base, c.patch, c.own); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestCheckXrayOutboundKeepsIdentityAndSecurity(t *testing.T) {
	spec := auditBase("vless")
	spec["uuid"], spec["tls"], spec["servername"], spec["client-fingerprint"], spec["flow"] = auditUUID, true, "www.example.invalid", "chrome", "xtls-rprx-vision"
	spec["reality-opts"] = catalog.Config{"public-key": auditReality, "short-id": "0123abcd"}
	derived, _ := XrayFor(spec)
	if err := CheckXrayOutbound(spec, derived); err != nil {
		t.Fatalf("the derived outbound itself: %v", err)
	}
	tuned := maps.Clone(derived)
	stream := maps.Clone(mapValue(tuned["streamSettings"]))
	reality := maps.Clone(mapValue(stream["realitySettings"]))
	reality["spiderX"] = "/crawl"
	stream["realitySettings"], stream["sockopt"] = reality, catalog.Config{"tcpFastOpen": true}
	tuned["streamSettings"] = stream
	if err := CheckXrayOutbound(spec, tuned); err != nil {
		t.Fatalf("Xray-only tuning is allowed: %v", err)
	}
	changed := func(path string, value any) catalog.Config {
		var out catalog.Config
		raw, _ := catalog.CanonicalJSON(derived)
		_ = json.Unmarshal([]byte(raw), &out)
		_ = catalog.NormalizeNumbers(out)
		parts := strings.Split(path, ".")
		var cur any = out
		for _, p := range parts[:len(parts)-1] {
			if i, err := strconv.Atoi(p); err == nil {
				cur = cur.([]any)[i]
			} else {
				cur = cur.(catalog.Config)[p]
			}
		}
		if value == nil {
			delete(cur.(catalog.Config), parts[len(parts)-1])
		} else {
			cur.(catalog.Config)[parts[len(parts)-1]] = value
		}
		return out
	}
	for path, value := range map[string]any{
		"settings.vnext.0.users.0.id":                "99999999-2222-4333-8444-555555555555",
		"settings.vnext.0.address":                   "elsewhere.invalid",
		"settings.vnext.0.port":                      int64(8443),
		"settings.vnext.0.users.0.flow":              nil,
		"streamSettings.realitySettings.publicKey":   "AAAA",
		"streamSettings.realitySettings.fingerprint": nil,
		"streamSettings.network":                     "ws",
		"sendThrough":                                "0.0.0.0",
	} {
		err := CheckXrayOutbound(spec, changed(path, value))
		if err == nil || strings.Contains(err.Error(), auditUUID) || strings.Contains(err.Error(), auditReality) {
			t.Errorf("%s: want a refusal naming only the path, got %v", path, err)
		}
	}
	if err := CheckXrayOutbound(with(spec, "dialer-proxy", "Front"), derived); err == nil {
		t.Error("a node Xray cannot run takes no Xray outbound")
	}
}

func TestXrayOutboundSocketOptionsAreListedOneByOne(t *testing.T) {
	spec := auditBase("trojan")
	spec["password"], spec["sni"] = "synthetic", "edge.invalid"
	derived, _ := XrayFor(spec)
	withStream := func(key string, value any) catalog.Config {
		out := maps.Clone(derived)
		stream := maps.Clone(mapValue(out["streamSettings"]))
		if stream == nil {
			stream = catalog.Config{}
		}
		sockopt := maps.Clone(mapValue(stream["sockopt"]))
		if sockopt == nil {
			sockopt = catalog.Config{}
		}
		sockopt[key] = value
		stream["sockopt"] = sockopt
		out["streamSettings"] = stream
		return out
	}
	for key, value := range map[string]any{"tcpFastOpen": int64(256), "tcpNoDelay": true, "tcpKeepAliveIdle": int64(30), "tcpCongestion": "bbr", "domainStrategy": "UseIPv4",
		"tcpUserTimeout": int64(10000), "tcpMaxSeg": int64(1400), "tcpWindowClamp": int64(600), "tcpKeepAliveInterval": int64(-1)} {
		if err := CheckXrayOutbound(spec, withStream(key, value)); err != nil {
			t.Errorf("sockopt %s is tuning: %v", key, err)
		}
	}
	for key, value := range map[string]any{
		"dialerProxy": "other", "interface": "eth1", "tproxy": "redirect", "mark": int64(255), "customSockopt": []any{catalog.Config{"opt": "1"}},
		"tcpKeepAliveIdle": "30", "tcpNoDelay": int64(1),
	} {
		if err := CheckXrayOutbound(spec, withStream(key, value)); err == nil {
			t.Errorf("sockopt %s = %v must be refused", key, value)
		}
	}
	for _, key := range []string{"tcpUserTimeout", "tcpMaxSeg", "tcpWindowClamp"} {
		for _, value := range []any{"1400", true, int64(-1)} {
			if err := CheckXrayOutbound(spec, withStream(key, value)); err == nil {
				t.Errorf("sockopt %s = %v must be refused", key, value)
			}
		}
	}
	wg := auditBase("wireguard")
	wg["private-key"], wg["public-key"], wg["ip"], wg["allowed-ips"] = auditWGPrivate, auditWGPublic, "10.0.0.2", []any{"0.0.0.0/0"}
	wgOut, _ := XrayFor(wg)
	settings := maps.Clone(mapValue(wgOut["settings"]))
	settings["noKernelTun"] = "yes"
	bad := maps.Clone(wgOut)
	bad["settings"] = settings
	if err := CheckXrayOutbound(wg, bad); err == nil {
		t.Error("noKernelTun must be a boolean")
	}
}

// Upstream nodes the full matrix does not pass as they came still keep
// what they need to run through an edit.
func TestCheckPatchKeepsUpstreamNodesRunnable(t *testing.T) {
	wg := auditBase("wireguard")
	wg["private-key"], wg["public-key"], wg["ip"], wg["allowed-ips"] = auditWGPrivate, auditWGPublic, "10.0.0.2", []any{"0.0.0.0/0"}
	wg["peers"] = []any{catalog.Config{"server": "wg2.invalid", "port": int64(51820)}}
	dual := with(wg, "ipv6", "fd00::2")
	reality := with(with(auditBase("vless"), "uuid", "upstream-id-not-a-uuid"), "reality-opts", catalog.Config{"public-key": auditWGPublic, "short-id": "ab"})
	reality["x-upstream-extension"] = catalog.Config{"keep": true}
	m := NewOpenVPNMaterial(t)
	ovpn := catalog.Config{"type": "openvpn", "name": "V", "server": "vpn.invalid", "port": int64(1194), "ca": m.CA,
		"cert": m.Cert, "key": m.Key, "username": "u", "upstream-tuning": "x"}
	ovpn["ca"] = m.Cert // an upstream CA the matrix refuses
	certOnly := maps.Clone(ovpn)
	delete(certOnly, "username")
	userOnly := maps.Clone(ovpn)
	delete(userOnly, "cert")
	delete(userOnly, "key")
	other := NewOpenVPNMaterial(t)
	noReality := maps.Clone(reality)
	delete(noReality, "reality-opts")
	for _, base := range []catalog.Config{wg, dual, reality, noReality, ovpn, certOnly, userOnly} {
		if catalog.CheckNodeSpec(base) == nil {
			t.Fatalf("the base must fail the full matrix: %v", base["type"])
		}
	}
	type c struct {
		name  string
		base  catalog.Config
		patch catalog.Config
		ok    bool
	}
	cases := []c{
		{"awg valid", wg, catalog.Config{"amnezia-wg-option": catalog.Config{"jc": int64(4), "jmin": int64(40), "jmax": int64(70)}}, true},
		{"awg jmin over jmax", wg, catalog.Config{"amnezia-wg-option": catalog.Config{"jmin": int64(80), "jmax": int64(70)}}, false},
		{"awg unknown field", wg, catalog.Config{"amnezia-wg-option": catalog.Config{"jx": int64(1)}}, false},
		{"allowed-ips removed", wg, catalog.Config{"allowed-ips": nil}, false},
		{"allowed-ips empty", wg, catalog.Config{"allowed-ips": []any{}}, false},
		{"allowed-ips not CIDR", wg, catalog.Config{"allowed-ips": []any{"not-a-cidr"}}, false},
		{"allowed-ips not a list", wg, catalog.Config{"allowed-ips": "0.0.0.0/0"}, false},
		{"allowed-ips edited", wg, catalog.Config{"allowed-ips": []any{"10.0.0.0/8", "::/0"}}, true},
		{"last interface address removed", wg, catalog.Config{"ip": nil}, false},
		{"one of two addresses removed", dual, catalog.Config{"ip": nil}, true},
		{"both addresses removed", dual, catalog.Config{"ip": nil, "ipv6": nil}, false},
		{"reality public key removed", reality, catalog.Config{"reality-opts": catalog.Config{"public-key": nil}}, false},
		{"reality public key emptied", reality, catalog.Config{"reality-opts": catalog.Config{"public-key": ""}}, false},
		{"reality removed whole", reality, catalog.Config{"reality-opts": nil}, true},
		{"reality short-id removed", reality, catalog.Config{"reality-opts": catalog.Config{"short-id": nil}}, true},
		{"reserved x- field removed", reality, catalog.Config{"x-upstream-extension": nil}, false},
		{"upstream unknown field edited", reality, catalog.Config{"upstream-tuning": catalog.Config{"any": true}}, true},
		{"openvpn cert alone removed", ovpn, catalog.Config{"cert": nil}, false},
		{"openvpn pair removed, username kept", ovpn, catalog.Config{"cert": nil, "key": nil}, true},
		{"openvpn username removed, pair kept", ovpn, catalog.Config{"username": nil}, true},
		{"openvpn last auth removed", certOnly, catalog.Config{"cert": nil, "key": nil}, false},
		{"openvpn unknown field edited", ovpn, catalog.Config{"upstream-tuning": "y"}, true},

		{"ipv4 changed", wg, catalog.Config{"ip": "10.0.0.3"}, true},
		{"ipv6 added", wg, catalog.Config{"ipv6": "fd00::3"}, true},
		{"ipv6 removed, ipv4 kept", dual, catalog.Config{"ipv6": nil}, true},
		{"ip emptied", wg, catalog.Config{"ip": ""}, false},
		{"ipv6 emptied", dual, catalog.Config{"ipv6": ""}, false},
		{"ip holds IPv6", wg, catalog.Config{"ip": "fd00::5"}, false},
		{"ipv6 holds IPv4", dual, catalog.Config{"ipv6": "10.0.0.9"}, false},
		{"ip not an address", wg, catalog.Config{"ip": "999.1.1.1"}, false},

		{"openvpn last username emptied", userOnly, catalog.Config{"username": ""}, false},
		{"openvpn last pair emptied", certOnly, catalog.Config{"cert": "", "key": ""}, false},
		{"openvpn cert alone emptied", ovpn, catalog.Config{"cert": ""}, false},
		{"openvpn username emptied, pair kept", ovpn, catalog.Config{"username": ""}, true},
		{"openvpn pair emptied, username kept", ovpn, catalog.Config{"cert": "", "key": ""}, true},
		{"openvpn pair replaced", ovpn, catalog.Config{"cert": other.Cert, "key": other.Key}, true},
		{"openvpn pair mismatched", ovpn, catalog.Config{"cert": other.Cert}, false},

		{"reality added empty", noReality, catalog.Config{"reality-opts": catalog.Config{}}, false},
		{"reality added without key", noReality, catalog.Config{"reality-opts": catalog.Config{"short-id": "ab"}}, false},
		{"reality added with key", noReality, catalog.Config{"reality-opts": catalog.Config{"public-key": auditWGPublic}}, true},
		{"reality public key blank", reality, catalog.Config{"reality-opts": catalog.Config{"public-key": " "}}, false},
		{"reality public key malformed", reality, catalog.Config{"reality-opts": catalog.Config{"public-key": "short"}}, false},
	}
	for _, key := range []string{"jc", "jmin", "jmax", "s1", "s2", "s3", "s4", "h1", "h2", "h3", "h4", "itime"} {
		for label, v := range map[string]any{"text": "1", "bool": true, "negative": int64(-1), "too large": int64(1 << 40)} {
			cases = append(cases, c{"awg " + key + " " + label, wg, catalog.Config{"amnezia-wg-option": catalog.Config{key: v}}, false})
		}
	}
	for _, tc := range cases {
		err := CheckPatch(tc.base, tc.patch, false)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestXrayOutboundSocketOptionBounds(t *testing.T) {
	spec := auditBase("trojan")
	spec["password"], spec["sni"] = "synthetic", "edge.invalid"
	derived, _ := XrayFor(spec)
	withSockopt := func(sockopt catalog.Config) catalog.Config {
		out := maps.Clone(derived)
		stream := maps.Clone(mapValue(out["streamSettings"]))
		if stream == nil {
			stream = catalog.Config{}
		}
		stream["sockopt"] = sockopt
		out["streamSettings"] = stream
		return out
	}
	for _, c := range []struct {
		idle, interval int64
		ok             bool
	}{
		{-1, -1, true}, {-1, 0, true}, {0, -1, true}, {-1, 30, false}, {30, -1, false}, {30, 30, true},
		// Xray multiplies the two as int32: 46340² still fits, 46341²
		// wraps negative, and MinInt32 × -1 wraps to MinInt32.
		{-46340, -46340, true}, {-46341, -46341, false}, {math.MinInt32, -1, false},
		{math.MinInt32, 0, true}, {0, math.MinInt32, true},
	} {
		err := CheckXrayOutbound(spec, withSockopt(catalog.Config{"tcpKeepAliveIdle": c.idle, "tcpKeepAliveInterval": c.interval}))
		if (err == nil) != c.ok {
			t.Errorf("keepalive idle %d interval %d: err=%v, want ok=%v", c.idle, c.interval, err, c.ok)
		}
	}
	if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{"tcpKeepAliveInterval": int64(-1)})); err != nil {
		t.Errorf("a negative interval alone turns keepalive off: %v", err)
	}
	for _, key := range []string{"tcpUserTimeout", "tcpMaxSeg", "tcpWindowClamp", "tcpKeepAliveInterval", "tcpKeepAliveIdle", "tcpFastOpen"} {
		if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{key: int64(math.MaxInt32)})); err != nil {
			t.Errorf("%s at MaxInt32: %v", key, err)
		}
		if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{key: int64(math.MaxInt32) + 1})); err == nil {
			t.Errorf("%s above MaxInt32 must be refused", key)
		}
	}
	for key, value := range map[string]any{"tcpKeepAliveIdle": int64(math.MinInt32) - 1, "tcpFastOpen": int64(math.MinInt32) - 1} {
		if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{key: value})); err == nil {
			t.Errorf("%s below MinInt32 must be refused", key)
		}
	}
	for key, value := range map[string]any{"tcpFastOpen": int64(-1), "tcpKeepAliveIdle": int64(-1)} {
		if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{key: value})); err != nil {
			t.Errorf("%s = -1 turns it off: %v", key, err)
		}
	}
	if err := CheckXrayOutbound(spec, withSockopt(catalog.Config{"tcpFastOpen": true})); err != nil {
		t.Errorf("tcpFastOpen as a boolean: %v", err)
	}
}

func TestXrayForKeepsTheTransportHeaders(t *testing.T) {
	spec := with(auditBase("vless"), "uuid", "11111111-2222-4333-8444-555555555555")
	spec["tls"], spec["network"] = true, "ws"
	for _, upgrade := range []bool{false, true} {
		spec["ws-opts"] = catalog.Config{"path": "/p", "v2ray-http-upgrade": upgrade, "headers": catalog.Config{"host": "h.invalid", "X-Token": "synthetic"}}
		out, reason := XrayFor(spec)
		stream := mapValue(out["streamSettings"])
		settings := mapValue(stream[textValue(stream["network"])+"Settings"])
		if settings["host"] != "h.invalid" || !sameJSONValue(settings["headers"], catalog.Config{"X-Token": "synthetic"}) {
			t.Errorf("upgrade %v: %v %s", upgrade, out, reason)
		}
	}
}

// Links of a Trojan without TLS were once stored with a mihomo spec, which
// dials TLS.
func TestAStoredTrojanWithoutTLSRunsOnXray(t *testing.T) {
	node := func(server, security, engine string) catalog.Node {
		return catalog.Node{ID: 1, Engine: engine,
			MihomoSpec: catalog.Config{"type": "trojan", "server": server, "port": 443, "password": "p"},
			XrayOutbound: catalog.Config{"protocol": "trojan", "streamSettings": catalog.Config{"network": "tcp", "security": security},
				"settings": catalog.Config{"servers": []any{catalog.Config{"address": server, "port": 443, "password": "p"}}}}}
	}
	for _, c := range []struct {
		server, security, engine string
		onXray                   bool
		usable                   []string
	}{
		{"192.168.1.2", "none", "auto", true, []string{"xray"}},
		{"192.168.1.2", "none", "mihomo", false, []string{"xray"}}, // the user's choice stays
		{"192.168.1.2", "tls", "auto", false, []string{"mihomo", "xray"}},
		{"8.8.8.8", "none", "auto", false, []string{"mihomo"}}, // Xray refuses it: TLS is worth a try
	} {
		n := node(c.server, c.security, c.engine)
		xray, issue := DecideEngine(n)
		if issue != nil || (xray != nil) != c.onXray || !slices.Equal(UsableEngines(n), c.usable) {
			t.Errorf("%+v: on Xray %v, issue %+v, usable %v", c, xray != nil, issue, UsableEngines(n))
		}
	}
	stored := node("192.168.1.2", "none", "auto")
	edit := NodeEdit{MihomoSpec: stored.MihomoSpec, StoredXray: stored.XrayOutbound, Engine: "mihomo", EngineSet: true}
	if _, _, err := ResyncNode(edit); !errors.Is(err, ErrNoEngine) {
		t.Errorf("mihomo was accepted: %v", err)
	}
}
