package catalog

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// NodeExport is a node written out for sharing. Link is empty when the
// protocol has no share-link form; LostFields are the spec's fields the
// link cannot carry, so the user is warned before sharing it.
type NodeExport struct {
	Link       string
	LostFields []string
}

var linkCommon = []string{"name", "type", "server", "port", "udp"}

// ExportShareLink writes a native spec as a v2rayN-compatible share link
// (vless, vmess, trojan, ss, hysteria2, tuic, anytls, wireguard, socks5,
// http/https).
func ExportShareLink(p Config) NodeExport {
	e := linkExport{p: p, used: map[string]bool{}}
	for _, k := range linkCommon {
		e.used[k] = true
	}
	var link string
	switch configString(p, "type") {
	case "vless":
		link = e.vless()
	case "vmess":
		link = e.vmess()
	case "trojan":
		link = e.trojan()
	case "ss":
		link = e.shadowsocks()
	case "hysteria2":
		link = e.hysteria2()
	case "tuic":
		link = e.tuic()
	case "wireguard":
		link = e.wireguard()
	case "anytls":
		link = e.anytls()
	case "socks5", "http":
		link = e.socksHTTP()
	default:
		e.used = map[string]bool{}
		for _, k := range linkCommon {
			e.used[k] = true
		}
	}
	lost := []string{}
	e.lost("", p, &lost)
	if link != "" && p["udp"] == false && p["type"] != "http" {
		lost = append(lost, "udp") // read back from a link it is always on
	}
	slices.Sort(lost)
	return NodeExport{Link: link, LostFields: lost}
}

// lost lists every non-empty field under prefix the link did not write,
// by dotted path. A mapping the link wrote part of is listed field by
// field; one it wrote nothing of is listed as a whole.
func (e *linkExport) lost(prefix string, m Config, out *[]string) {
	for k, v := range m {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if e.used[path] || emptyValue(v) {
			continue
		}
		if sub, ok := v.(Config); ok && e.usedUnder(path) {
			e.lost(path, sub, out)
			continue
		}
		*out = append(*out, path)
	}
}

func (e *linkExport) usedUnder(path string) bool {
	for k, used := range e.used {
		if used && strings.HasPrefix(k, path+".") {
			return true
		}
	}
	return false
}

func emptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case Config:
		return len(v) == 0
	}
	return false
}

type linkExport struct {
	p    Config
	used map[string]bool
}

type queryPair struct{ key, value string }

// use marks fields the link writes; nested fields go by dotted path.
func (e *linkExport) use(keys ...string) {
	for _, k := range keys {
		e.used[k] = true
	}
}

// sub returns the mapping at key and marks the listed fields of it as
// written.
func (e *linkExport) sub(key string, fields ...string) Config {
	for _, f := range fields {
		e.used[key+"."+f] = true
	}
	m, _ := e.p[key].(Config)
	return m
}

func (e *linkExport) text(key string) string {
	switch v := e.p[key].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func component(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

func joinList(v any) string {
	list, _ := v.([]any)
	parts := make([]string, 0, len(list))
	for _, item := range list {
		parts = append(parts, fmt.Sprint(item))
	}
	return strings.Join(parts, ",")
}

func buildQuery(pairs []queryPair) string {
	var parts []string
	for _, p := range pairs {
		if p.value != "" {
			parts = append(parts, p.key+"="+component(p.value))
		}
	}
	return strings.Join(parts, "&")
}

func (e *linkExport) hostPort() string {
	host := e.text("server")
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return host + ":" + e.text("port")
}

func (e *linkExport) fragment() string { return "#" + component(e.text("name")) }

// ech writes ech-opts as the link's one ech parameter: the config, else
// the query server name, else "1".
func (e *linkExport) ech() string {
	opts := e.sub("ech-opts", "enable")
	if opts["enable"] != true {
		return ""
	}
	for _, k := range []string{"config", "query-server-name"} {
		if s := strings.TrimSpace(configString(opts, k)); s != "" {
			e.use("ech-opts." + k)
			return s
		}
	}
	return "1"
}

func flag(on bool) string {
	if on {
		return "1"
	}
	return ""
}

func (e *linkExport) tls(sniKey string, reality bool) []queryPair {
	e.use("tls", "client-fingerprint", "alpn", sniKey, "skip-cert-verify", "fingerprint")
	security := ""
	opts, _ := e.p["reality-opts"].(Config)
	switch {
	case reality && opts != nil:
		e.sub("reality-opts", "public-key", "short-id")
		security = "reality"
	case e.p["tls"] == true:
		security = "tls"
	}
	pairs := []queryPair{{"security", security}, {"sni", e.text(sniKey)}, {"fp", e.text("client-fingerprint")},
		{"alpn", joinList(e.p["alpn"])}, {"pcs", e.text("fingerprint")}}
	if security == "reality" {
		pairs = append(pairs, queryPair{"pbk", configString(opts, "public-key")}, queryPair{"sid", configString(opts, "short-id")})
	} else {
		pairs = append(pairs, queryPair{"ech", e.ech()})
	}
	return append(pairs, queryPair{"allowInsecure", flag(e.p["skip-cert-verify"] == true)})
}

func (e *linkExport) transport() []queryPair {
	e.use("network")
	switch e.text("network") {
	case "ws":
		ws := e.sub("ws-opts", "path", "headers.Host", "v2ray-http-upgrade", "max-early-data")
		headers, _ := ws["headers"].(Config)
		kind := "ws"
		if ws["v2ray-http-upgrade"] == true {
			kind = "httpupgrade"
		}
		ed := ""
		if ws["max-early-data"] != nil {
			ed = fmt.Sprint(ws["max-early-data"])
		}
		return []queryPair{{"type", kind}, {"path", configString(ws, "path")}, {"host", configString(headers, "Host")}, {"ed", ed}}
	case "grpc":
		return []queryPair{{"type", "grpc"}, {"serviceName", configString(e.sub("grpc-opts", "grpc-service-name"), "grpc-service-name")}}
	case "h2":
		h2 := e.sub("h2-opts", "path", "host")
		return []queryPair{{"type", "http"}, {"path", configString(h2, "path")}, {"host", joinList(h2["host"])}}
	case "http":
		h := e.sub("http-opts", "path", "method", "headers.Host")
		headers, _ := h["headers"].(Config)
		host, path := joinList(headers["Host"]), joinList(h["path"])
		if host == "" {
			host = configString(headers, "Host")
		}
		if path == "" {
			path = configString(h, "path")
		}
		return []queryPair{{"type", "tcp"}, {"headerType", "http"}, {"path", path}, {"host", host}, {"method", configString(h, "method")}}
	case "xhttp":
		x := e.sub("xhttp-opts", "path", "host", "mode")
		return []queryPair{{"type", "xhttp"}, {"path", configString(x, "path")}, {"host", configString(x, "host")}, {"mode", configString(x, "mode")}}
	}
	return []queryPair{{"type", "tcp"}}
}

func (e *linkExport) vless() string {
	e.use("uuid", "flow", "encryption", "packet-addr", "xudp")
	q := []queryPair{{"encryption", fallbackString(e.text("encryption"), "none")}, {"flow", e.text("flow")}}
	q = append(q, e.tls("servername", true)...)
	q = append(q, e.transport()...)
	encoding := ""
	if e.p["packet-addr"] == true {
		encoding = "packet"
	} else if e.p["xudp"] == true {
		encoding = "xudp"
	}
	q = append(q, queryPair{"packetEncoding", encoding})
	return "vless://" + component(e.text("uuid")) + "@" + e.hostPort() + "?" + buildQuery(q) + e.fragment()
}

func (e *linkExport) vmess() string {
	e.use("uuid", "alterId", "cipher")
	tls := map[string]string{}
	for _, p := range e.tls("servername", false) {
		tls[p.key] = p.value
	}
	t := map[string]string{}
	for _, p := range e.transport() {
		t[p.key] = p.value
	}
	network := t["type"]
	if network == "http" {
		network = "h2"
	}
	// The "type" of a VMess link is the header of TCP and the mode of XHTTP.
	kind := fallbackString(t["headerType"], t["mode"])
	path := t["path"]
	if network == "grpc" {
		path = t["serviceName"]
	}
	tlsMode := ""
	if e.p["tls"] == true {
		tlsMode = "tls"
	}
	j := map[string]any{"v": "2", "ps": e.text("name"), "add": e.text("server"), "port": e.text("port"), "id": e.text("uuid"),
		"aid": fallbackString(e.text("alterId"), "0"), "scy": fallbackString(e.text("cipher"), "auto"), "net": network,
		"type": fallbackString(kind, "none"), "host": t["host"], "path": path, "tls": tlsMode,
		"sni": tls["sni"], "alpn": tls["alpn"], "fp": tls["fp"]}
	for _, k := range []string{"pcs", "ech", "allowInsecure"} {
		if tls[k] != "" {
			j[k] = tls[k]
		}
	}
	raw, _ := json.Marshal(j)
	return "vmess://" + base64.StdEncoding.EncodeToString(raw)
}

func (e *linkExport) trojan() string {
	e.use("password")
	always := linkExport{p: maps.Clone(e.p), used: e.used}
	always.p["tls"] = true // Trojan is always TLS
	q := always.tls("sni", true)
	if network := e.text("network"); network != "" && network != "tcp" {
		q = append(q, e.transport()...)
	}
	e.use("network")
	return "trojan://" + component(e.text("password")) + "@" + e.hostPort() + "?" + buildQuery(q) + e.fragment()
}

func (e *linkExport) shadowsocks() string {
	e.use("cipher", "password", "udp-over-tcp", "plugin")
	cipher, password := e.text("cipher"), e.text("password")
	userInfo := base64.RawURLEncoding.EncodeToString([]byte(cipher + ":" + password))
	if strings.HasPrefix(cipher, "2022-") {
		// SIP002: SS2022 keys are base64 already and go percent-encoded.
		userInfo = component(cipher) + ":" + component(password)
	}
	opts, _ := e.p["plugin-opts"].(Config)
	var plugin []string
	switch e.p["plugin"] {
	case nil:
	case "obfs":
		e.sub("plugin-opts", "mode", "host")
		plugin = []string{"obfs-local", "obfs=" + fallbackString(configString(opts, "mode"), "http")}
		if host := configString(opts, "host"); host != "" {
			plugin = append(plugin, "obfs-host="+host)
		}
	case "v2ray-plugin":
		e.sub("plugin-opts", "mode", "host", "path", "tls", "mux")
		plugin = []string{"v2ray-plugin", "mode=" + fallbackString(configString(opts, "mode"), "websocket")}
		for _, k := range []string{"host", "path"} {
			if v := configString(opts, k); v != "" {
				plugin = append(plugin, k+"="+v)
			}
		}
		for _, k := range []string{"tls", "mux"} {
			if opts[k] == true {
				plugin = append(plugin, k)
			}
		}
	case "shadow-tls":
		e.sub("plugin-opts", "host", "password", "version")
		plugin = []string{"shadow-tls"}
		for _, k := range []string{"host", "password"} {
			if v := configString(opts, k); v != "" {
				plugin = append(plugin, k+"="+v)
			}
		}
		version := "2"
		if opts["version"] != nil {
			version = fmt.Sprint(opts["version"])
		}
		plugin = append(plugin, "version="+version)
	default:
		e.used["plugin"] = false
	}
	q := buildQuery([]queryPair{{"plugin", strings.Join(plugin, ";")}, {"uot", flag(e.p["udp-over-tcp"] == true)}})
	if q != "" {
		q = "/?" + q
	}
	return "ss://" + userInfo + "@" + e.hostPort() + q + e.fragment()
}

func (e *linkExport) hysteria2() string {
	e.use("password", "ports", "obfs", "obfs-password", "sni", "skip-cert-verify", "alpn", "fingerprint", "up", "down")
	q := buildQuery([]queryPair{{"obfs", e.text("obfs")}, {"obfs-password", e.text("obfs-password")}, {"sni", e.text("sni")},
		{"insecure", flag(e.p["skip-cert-verify"] == true)}, {"alpn", joinList(e.p["alpn"])}, {"pinSHA256", e.text("fingerprint")},
		{"ech", e.ech()}, {"mport", e.text("ports")},
		{"up", e.text("up")}, {"down", e.text("down")}})
	auth := ""
	if e.p["password"] != nil {
		auth = component(e.text("password")) + "@"
	}
	if q != "" {
		q = "?" + q
	}
	return "hysteria2://" + auth + e.hostPort() + "/" + q + e.fragment()
}

func (e *linkExport) tuic() string {
	e.use("uuid", "password", "token", "congestion-controller", "alpn", "sni", "disable-sni", "udp-relay-mode", "skip-cert-verify")
	userInfo := component(e.text("uuid")) + ":" + component(e.text("password"))
	if e.p["token"] != nil {
		userInfo = component(e.text("token"))
	}
	q := buildQuery([]queryPair{{"congestion_control", e.text("congestion-controller")}, {"udp_relay_mode", e.text("udp-relay-mode")},
		{"alpn", joinList(e.p["alpn"])}, {"sni", e.text("sni")}, {"disable_sni", flag(e.p["disable-sni"] == true)},
		{"allow_insecure", flag(e.p["skip-cert-verify"] == true)}, {"ech", e.ech()}})
	if q != "" {
		q = "?" + q
	}
	return "tuic://" + userInfo + "@" + e.hostPort() + q + e.fragment()
}

func (e *linkExport) wireguard() string {
	e.use("private-key", "public-key", "pre-shared-key", "ip", "ipv6", "mtu", "reserved", "allowed-ips")
	var addresses []string
	for _, f := range [][2]string{{"ip", "/32"}, {"ipv6", "/128"}} {
		if ip := e.text(f[0]); ip != "" {
			if !strings.Contains(ip, "/") {
				ip += f[1]
			}
			addresses = append(addresses, ip)
		}
	}
	q := buildQuery([]queryPair{{"publickey", e.text("public-key")}, {"presharedkey", e.text("pre-shared-key")},
		{"address", strings.Join(addresses, ",")}, {"allowedips", joinList(e.p["allowed-ips"])}, {"mtu", e.text("mtu")}, {"reserved", joinList(e.p["reserved"])}})
	return "wireguard://" + component(e.text("private-key")) + "@" + e.hostPort() + "?" + q + e.fragment()
}

func (e *linkExport) anytls() string {
	e.use("password", "sni", "skip-cert-verify", "alpn", "client-fingerprint")
	q := buildQuery([]queryPair{{"sni", e.text("sni")}, {"insecure", flag(e.p["skip-cert-verify"] == true)},
		{"alpn", joinList(e.p["alpn"])}, {"fp", e.text("client-fingerprint")}})
	if q != "" {
		q = "?" + q
	}
	return "anytls://" + component(e.text("password")) + "@" + e.hostPort() + q + e.fragment()
}

func (e *linkExport) socksHTTP() string {
	e.use("username", "password", "tls")
	scheme := "socks5"
	if e.text("type") == "http" {
		scheme = "http"
		if e.p["tls"] == true {
			scheme = "https"
		}
	}
	userInfo := ""
	if user := e.text("username"); user != "" {
		userInfo = component(user)
		if e.p["password"] != nil {
			userInfo += ":" + component(e.text("password"))
		}
		userInfo += "@"
	}
	return scheme + "://" + userInfo + e.hostPort() + e.fragment()
}
