package catalog

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type subscriptionURL struct {
	userInfo, host, fragment string
	port                     int64
	query                    map[string]string
}

// Split authorities the same way as the legacy link decoder. In particular,
// '+' in credentials and query values is literal, and the final '@' owns
// the host boundary even when the user-info contains an unescaped '@'.
func parseSubscriptionURL(body string) (subscriptionURL, error) {
	authority, fragment, _ := strings.Cut(body, "#")
	authority, query, _ := strings.Cut(authority, "?")
	if start := max(0, strings.LastIndexByte(authority, '@')); start < len(authority) {
		if slash := strings.IndexByte(authority[start:], '/'); slash >= 0 {
			authority = authority[:start+slash]
		}
	}
	var out subscriptionURL
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		out.userInfo = subscriptionUnescape(authority[:at])
		authority = authority[at+1:]
	}
	var port string
	if strings.HasPrefix(authority, "[") {
		close := strings.IndexByte(authority, ']')
		if close < 0 {
			return out, errors.New("invalid IPv6 authority")
		}
		out.host = authority[1:close]
		if suffix := authority[close+1:]; strings.HasPrefix(suffix, ":") {
			port = suffix[1:]
		}
	} else if colon := strings.LastIndexByte(authority, ':'); colon >= 0 {
		out.host, port = authority[:colon], authority[colon+1:]
	} else {
		out.host = authority
	}
	if port != "" {
		n, err := parseSubscriptionInt(port)
		if err != nil || n < 1 || n > 65535 {
			return out, errors.New("invalid server port")
		}
		out.port = n
	}
	out.query = map[string]string{}
	for _, part := range strings.Split(query, "&") {
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, "=")
		key = subscriptionUnescape(key)
		if _, exists := out.query[key]; !exists {
			out.query[key] = subscriptionUnescape(value)
		}
	}
	out.fragment = subscriptionUnescape(fragment)
	return out, nil
}

func subscriptionUnescape(v string) string {
	if out, err := url.PathUnescape(v); err == nil && utf8.ValidString(out) {
		return out
	}
	return v
}

func parseSubscriptionInt(value string) (int64, error) {
	raw := strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(strings.TrimLeft(raw, "+-")), "0x") {
		return strconv.ParseInt(raw, 0, 64)
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseSubscriptionLink(line string) (SubscriptionNode, error) {
	rawScheme, body, ok := strings.Cut(line, "://")
	if !ok || rawScheme == "" {
		return SubscriptionNode{}, errors.New("unrecognized subscription line")
	}
	scheme := strings.ToLower(rawScheme)
	var native, xray Config
	var u subscriptionURL
	var err error
	switch scheme {
	case "ss":
		native, err = parseSubscriptionSS(body)
		if err == nil && native["plugin"] == nil {
			peer := Config{"address": native["server"], "port": native["port"], "method": native["cipher"], "password": native["password"]}
			xray = Config{"protocol": "shadowsocks", "settings": Config{"servers": []any{peer}}}
		}
	case "hysteria2", "hy2":
		native, err = parseSubscriptionHy2(body)
		if err == nil {
			xray = subscriptionHy2Outbound(native)
		}
	case "vless", "trojan", "tuic":
		u, err = parseSubscriptionURL(body)
		if err == nil {
			if u.host == "" || u.port == 0 {
				err = errors.New("missing server or port")
			} else {
				native, err = parseNativeURL(scheme, u)
				xray = subscriptionXrayURL(scheme, u)
			}
		}
	case "vmess":
		native, xray, err = parseSubscriptionVMess(body)
		// Xray-only fallback names come from the link fragment in Dart.
		u, _ = parseSubscriptionURL(body)
	default:
		return SubscriptionNode{}, errors.New("unsupported share link scheme")
	}
	if native != nil && err == nil {
		return nativeSubscriptionNode(native, xray), nil
	}
	if xray != nil {
		return xrayOnlySubscriptionNode(xray, u.fragment), nil
	}
	if err != nil {
		return SubscriptionNode{}, err
	}
	return SubscriptionNode{}, errors.New("no supported backend for share link")
}

func xrayOnlySubscriptionNode(xray Config, name string) SubscriptionNode {
	summary := XraySummary(xray, name)
	if name == "" {
		if tag, ok := xray["tag"].(string); ok && tag != "" {
			name = tag
		} else {
			name = fmt.Sprintf("%s %s:%s", summary["type"], subscriptionText(summary["server"]), subscriptionText(summary["port"]))
		}
		summary["name"] = name
	}
	return SubscriptionNode{Name: name, Type: configString(summary, "type"), Caps: capabilityImported | capabilityXray, XrayOutbound: xray, Summary: summary}
}

func fallbackString(s, defaultValue string) string {
	if s != "" {
		return s
	}
	return defaultValue
}

func queryDefault(q map[string]string, key, defaultValue string) string {
	if v, yes := q[key]; yes {
		return v
	}
	return defaultValue
}

func subscriptionTruthy(s string) bool { return s == "1" || strings.EqualFold(s, "true") }

func subscriptionCSV(s string) []any {
	if s == "" {
		return nil
	}
	out := []any{}
	for _, v := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func copyNonempty(out Config, key, value string) {
	if value != "" {
		out[key] = value
	}
}

func linkName(fragment, host string, port int64) string {
	return fallbackString(fragment, host+":"+strconv.FormatInt(port, 10))
}

func nativeLinkBase(proto string, u subscriptionURL) Config {
	return Config{"type": proto, "name": linkName(u.fragment, u.host, u.port), "server": u.host, "port": u.port}
}

func parseNativeURL(proto string, u subscriptionURL) (Config, error) {
	p := nativeLinkBase(proto, u)
	p["udp"] = true
	q := u.query
	user, password, hasPassword := strings.Cut(u.userInfo, ":")
	switch proto {
	case "vless":
		if user == "" {
			return nil, errors.New("missing UUID")
		}
		p["uuid"] = user
		copyNonempty(p, "flow", strings.ToLower(q["flow"]))
		if q["encryption"] != "none" {
			copyNonempty(p, "encryption", q["encryption"])
		}
		switch q["packetEncoding"] {
		case "", "none":
		case "packet":
			p["packet-addr"] = true
		default:
			p["xudp"] = true
		}
		if err := applySubscriptionTLS(p, q, "servername", q["security"]); err != nil {
			return nil, err
		}
		if err := applySubscriptionTransport(p, q, true); err != nil {
			return nil, err
		}
	case "trojan":
		if u.userInfo == "" {
			return nil, errors.New("missing password")
		}
		p["password"] = u.userInfo
		if err := applySubscriptionTLS(p, q, "sni", fallbackString(q["security"], "tls")); err != nil {
			return nil, err
		}
		if p["tls"] == nil { // mihomo's Trojan always uses TLS
			return nil, errors.New("unsupported native Trojan without TLS")
		}
		delete(p, "tls")
		switch strings.ToLower(q["type"]) {
		case "", "tcp":
		case "ws", "grpc", "httpupgrade":
			if err := applySubscriptionTransport(p, q, false); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("unsupported native Trojan transport")
		}
	case "tuic":
		if hasPassword {
			p["uuid"], p["password"] = user, password
		} else if user != "" {
			p["token"] = user
		} else {
			return nil, errors.New("missing TUIC authentication")
		}
		copyNonempty(p, "congestion-controller", q["congestion_control"])
		copyNonempty(p, "udp-relay-mode", q["udp_relay_mode"])
		copyNonempty(p, "sni", q["sni"])
		if q["disable_sni"] == "1" {
			p["disable-sni"] = true
		}
		if subscriptionTruthy(q["allow_insecure"]) || subscriptionTruthy(q["insecure"]) {
			p["skip-cert-verify"] = true
		}
		if alpn := subscriptionCSV(q["alpn"]); alpn != nil {
			p["alpn"] = alpn
		}
		if ech := subscriptionECH(q["ech"]); ech != nil {
			p["ech-opts"] = ech
		}
	}
	return p, nil
}

func parseSubscriptionVMess(body string) (native, xray Config, err error) {
	payload, _, _ := strings.Cut(body, "#")
	decoded, ok := subscriptionBase64(strings.TrimSpace(payload))
	if !ok {
		return nil, nil, errors.New("VMess link is not base64 JSON")
	}
	j, err := decodeConfig(decoded)
	if err != nil || j == nil {
		return nil, nil, errors.New("VMess link is not a JSON object")
	}
	str := func(k string) string {
		if v := j[k]; v != nil {
			return strings.TrimSpace(subscriptionText(v))
		}
		return ""
	}
	port, e := parseSubscriptionInt(str("port"))
	if e != nil || port < 1 || port > 65535 || str("add") == "" || str("id") == "" {
		return nil, nil, errors.New("missing VMess server, port or UUID")
	}
	cid := fallbackString(str("scy"), "auto")
	net := fallbackString(str("net"), "tcp")
	q := map[string]string{}
	for _, k := range []string{"sni", "alpn", "fp", "pcs", "ech", "host", "path", "allowInsecure"} {
		copyQ := str(k)
		if copyQ != "" {
			q[k] = copyQ
		}
	}
	q["type"], q["security"] = net, fallbackString(str("tls"), "none")
	if kind := str("type"); kind != "" {
		switch net {
		case "grpc", "xhttp":
			q["mode"] = kind
		case "tcp", "kcp":
			q["headerType"] = kind
		}
	}
	if net == "grpc" && str("path") != "" {
		q["serviceName"] = str("path")
	}
	peer := Config{"address": str("add"), "port": port, "users": []any{Config{"id": str("id"), "security": cid}}}
	if transport := subscriptionXrayStream(q, "none", ""); transport != nil {
		xray = Config{"protocol": "vmess", "settings": Config{"vnext": []any{peer}}, "streamSettings": transport}
	}
	aid, _ := parseSubscriptionInt(str("aid"))
	p := Config{
		"name": linkName(str("ps"), str("add"), port), "type": "vmess", "server": str("add"), "port": port,
		"uuid": str("id"), "alterId": aid, "cipher": cid, "udp": true,
	}
	tls := strings.ToLower(str("tls"))
	if tls == "tls" || tls == "reality" {
		p["tls"] = true
		p["client-fingerprint"] = fallbackString(str("fp"), "chrome")
		if alpn := subscriptionCSV(str("alpn")); alpn != nil {
			p["alpn"] = alpn
		}
		if raw := str("pcs"); raw != "" {
			pin, err := subscriptionPin(raw)
			if err != nil {
				return nil, xray, err
			}
			p["fingerprint"] = pin
		}
		if ech := subscriptionECH(str("ech")); ech != nil && tls != "reality" {
			p["ech-opts"] = ech
		}
	}
	copyNonempty(p, "servername", str("sni"))
	if subscriptionTruthy(str("allowInsecure")) || subscriptionTruthy(str("skip-cert-verify")) {
		p["skip-cert-verify"] = true
	}
	q = map[string]string{"type": net, "headerType": str("type"), "host": str("host"), "path": str("path"), "serviceName": str("path")}
	if err := applySubscriptionTransport(p, q, true); err != nil {
		return nil, xray, err
	}
	return p, xray, nil
}

func parseSubscriptionSS(body string) (Config, error) {
	raw, fragment, _ := strings.Cut(body, "#")
	if !strings.Contains(raw, "@") {
		encoded, query, hasQuery := strings.Cut(raw, "?")
		encoded, _, _ = strings.Cut(encoded, "/")
		decoded, ok := subscriptionBase64(encoded)
		if !ok {
			return nil, errors.New("invalid legacy Shadowsocks link")
		}
		raw = decoded
		if hasQuery {
			raw += "?" + query
		}
	}
	u, err := parseSubscriptionURL(raw)
	if err != nil {
		return nil, err
	}
	if u.host == "" || u.port == 0 {
		return nil, errors.New("missing Shadowsocks server or port")
	}
	auth := u.userInfo
	if !strings.Contains(auth, ":") {
		var ok bool
		auth, ok = subscriptionBase64(auth)
		if !ok {
			return nil, errors.New("invalid Shadowsocks user info")
		}
	}
	method, password, ok := strings.Cut(auth, ":")
	if !ok || method == "" {
		return nil, errors.New("missing Shadowsocks cipher")
	}
	u.fragment = subscriptionUnescape(fragment)
	p := nativeLinkBase("ss", u)
	p["cipher"], p["password"], p["udp"] = method, password, true
	if plugin := u.query["plugin"]; plugin != "" {
		if err := parseSubscriptionSSPlugin(p, plugin); err != nil {
			return nil, err
		}
	}
	if subscriptionTruthy(u.query["uot"]) {
		p["udp-over-tcp"] = true
	}
	return p, nil
}

func parseSubscriptionSSPlugin(p Config, raw string) error {
	parts := strings.Split(raw, ";")
	opts := map[string]string{}
	flags := map[string]bool{}
	for _, part := range parts[1:] {
		k, v, ok := strings.Cut(part, "=")
		if ok {
			opts[k] = v
		} else {
			flags[k] = true
		}
	}
	out := Config{}
	copyKey := func(source, target string) {
		if v, ok := opts[source]; ok {
			out[target] = v
		}
	}
	switch parts[0] {
	case "obfs-local", "simple-obfs", "obfs":
		p["plugin"] = "obfs"
		out["mode"] = queryDefault(opts, "obfs", "http")
		copyKey("obfs-host", "host")
		if subscriptionTruthy(opts["fast-open"]) || flags["fast-open"] {
			p["tfo"] = true
		}
	case "v2ray-plugin":
		p["plugin"] = "v2ray-plugin"
		out["mode"] = queryDefault(opts, "mode", "websocket")
		copyKey("host", "host")
		copyKey("path", "path")
		for _, flag := range []string{"tls", "mux"} {
			if flags[flag] {
				out[flag] = true
			}
		}
	case "shadow-tls":
		p["plugin"] = "shadow-tls"
		copyKey("host", "host")
		copyKey("password", "password")
		version, err := parseSubscriptionInt(opts["version"])
		if err != nil {
			version = 2
		}
		out["version"] = version
	default:
		return errors.New("unsupported Shadowsocks plugin")
	}
	p["plugin-opts"] = out
	return nil
}

var subscriptionHopping = regexp.MustCompile(`^((?:[^@/?#]*@)?(?:\[[^\]]+\]|[^:/?#]+)):([0-9,\-]+)([/?#].*)?$`)
var subscriptionDigits = regexp.MustCompile(`[0-9]+`)

func parseSubscriptionHy2(body string) (Config, error) {
	var ports string
	if m := subscriptionHopping.FindStringSubmatch(body); m != nil && strings.ContainsAny(m[2], ",-") {
		ports = m[2]
		first := subscriptionDigits.FindString(ports)
		if first == "" {
			return nil, errors.New("invalid Hysteria port range")
		}
		body = m[1] + ":" + first + m[3]
	}
	u, err := parseSubscriptionURL(body)
	if err != nil {
		return nil, err
	}
	if u.host == "" {
		return nil, errors.New("missing Hysteria server")
	}
	if u.port == 0 {
		u.port = 443
	}
	p := nativeLinkBase("hysteria2", u)
	q := u.query
	copyNonempty(p, "password", u.userInfo)
	copyNonempty(p, "ports", fallbackString(ports, q["mport"]))
	for _, k := range []string{"obfs", "obfs-password", "sni", "up", "down"} {
		copyNonempty(p, k, q[k])
	}
	if subscriptionTruthy(q["insecure"]) {
		p["skip-cert-verify"] = true
	}
	if alpn := subscriptionCSV(q["alpn"]); alpn != nil {
		p["alpn"] = alpn
	}
	if pin := q["pinSHA256"]; pin != "" {
		normalized, err := subscriptionPin(pin)
		if err != nil {
			return nil, err
		}
		p["fingerprint"] = normalized
	}
	if ech := subscriptionECH(q["ech"]); ech != nil {
		p["ech-opts"] = ech
	}
	return p, nil
}
