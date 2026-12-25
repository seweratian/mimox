package policy

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// rebuildOutbound converts an edited native spec to the Xray outbound that runs
// the same node, nil when Xray has none. It takes only decoded configuration
// objects.
func rebuildOutbound(p catalog.Config) catalog.Config {
	switch p["type"] {
	case "wireguard":
		return wireguardOutbound(p)
	case "hysteria2":
		return hysteriaOutbound(p)
	case "vless", "vmess", "trojan", "ss":
	default:
		return nil
	}
	proto := textValue(p["type"])
	server := textValue(p["server"])
	portText := textValue(p["port"])
	if proto == "vmess" {
		server = strings.TrimSpace(server)
	} else if strings.ContainsAny(server, "/?#@") || strings.HasPrefix(server, "[") && !strings.HasSuffix(server, "]") {
		return nil
	}
	port, err := parseInt(portText)
	if err != nil || port <= 0 || port > 65535 || server == "" {
		return nil
	}

	common := []string{"name", "type", "server", "port", "udp"}
	if xhttp := mapValue(p["xhttp-opts"]); !onlyFields(xhttp, []string{"path", "host", "mode"}) {
		return nil
	}
	if proto == "ss" {
		cipher, password := textValue(p["cipher"]), textValue(p["password"])
		if p["plugin"] != nil || cipher == "" || !onlyFields(p, append(common, "cipher", "password", "udp-over-tcp", "plugin", "plugin-opts")) {
			return nil
		}
		// The SS link decoder splits the user info at its first colon.
		if method, tail, ok := strings.Cut(cipher, ":"); ok {
			if method == "" {
				return nil
			}
			cipher, password = method, tail+":"+password
		}
		s := catalog.Config{"address": unbracket(server), "port": port, "method": cipher, "password": password}
		return catalog.Config{"protocol": "shadowsocks", "settings": catalog.Config{"servers": []any{s}}}
	}

	fields := append(common, "tls", "client-fingerprint", "alpn", "skip-cert-verify", "ech-opts", "fingerprint", "network")
	network := textValue(p["network"])
	transport := catalog.Config{"network": "tcp"}
	trim := func(s string) string {
		if proto == "vmess" {
			return strings.TrimSpace(s)
		}
		return s
	}
	value := func(v any) string { return trim(textValue(v)) }
	switch network {
	case "ws":
		fields = append(fields, "ws-opts")
		ws := mapValue(p["ws-opts"])
		kind := "ws"
		if ws["v2ray-http-upgrade"] == true {
			kind = "httpupgrade"
		}
		settings := catalog.Config{"path": nonempty(value(ws["path"]), "/")}
		headers := catalog.Config{}
		for name, v := range mapValue(ws["headers"]) {
			if !strings.EqualFold(name, "Host") {
				headers[name] = textValue(v)
			} else if host := value(v); host != "" {
				settings["host"] = host
			}
		}
		if len(headers) > 0 {
			settings["headers"] = headers
		}
		transport["network"], transport[kind+"Settings"] = kind, settings
	case "grpc":
		fields = append(fields, "grpc-opts")
		transport["network"] = "grpc"
		transport["grpcSettings"] = catalog.Config{"serviceName": value(mapValue(p["grpc-opts"])["grpc-service-name"])}
	case "h2":
		return nil
	case "http":
		fields = append(fields, "http-opts")
		h := mapValue(p["http-opts"])
		header := catalog.Config{"path": csv(joinOrText(h["path"]), []any{"/"})}
		headers := catalog.Config{}
		for name, v := range mapValue(h["headers"]) {
			if !strings.EqualFold(name, "Host") {
				headers[name] = v
			} else if raw := trim(joinOrText(v)); raw != "" {
				headers["Host"] = csv(raw, nil)
			}
		}
		if len(headers) > 0 {
			header["headers"] = headers
		}
		if method := value(h["method"]); method != "" && proto != "vmess" {
			header["method"] = method
		}
		transport["tcpSettings"] = catalog.Config{"header": catalog.Config{"type": "http", "request": header}}
	case "xhttp":
		fields = append(fields, "xhttp-opts")
		x := mapValue(p["xhttp-opts"])
		settings := catalog.Config{"path": nonempty(value(x["path"]), "/"), "mode": nonempty(value(x["mode"]), "auto")}
		if host := value(x["host"]); host != "" {
			settings["host"] = host
		}
		transport["network"], transport["xhttpSettings"] = "xhttp", settings
	}

	sniKey := "servername"
	if proto == "trojan" {
		sniKey = "sni"
	}
	fields = append(fields, sniKey)
	if proto != "vmess" {
		fields = append(fields, "reality-opts")
	}
	security := "none"
	if p["tls"] == true || proto == "trojan" {
		security = "tls"
	}
	sni := value(p[sniKey])
	if reality := mapValue(p["reality-opts"]); reality != nil && proto != "vmess" {
		security = "reality"
		pk := value(reality["public-key"])
		if pk == "" {
			return nil
		}
		settings := catalog.Config{"publicKey": pk, "fingerprint": nonempty(value(p["client-fingerprint"]), "chrome")}
		if sid := value(reality["short-id"]); sid != "" {
			settings["shortId"] = sid
		}
		if sni != "" {
			settings["serverName"] = sni
		}
		transport["realitySettings"] = settings
	} else if security == "tls" {
		pin := value(p["fingerprint"])
		if p["skip-cert-verify"] == true && pin == "" {
			return nil
		}
		settings := catalog.Config{}
		if proto == "trojan" {
			sni = nonempty(sni, unbracket(server))
		}
		if sni != "" {
			settings["serverName"] = sni
		}
		if fp := value(p["client-fingerprint"]); fp != "" {
			settings["fingerprint"] = fp
		}
		if alpn := csv(trim(joinOrText(p["alpn"])), nil); len(alpn) > 0 {
			settings["alpn"] = alpn
		}
		if pin != "" {
			settings["pinnedPeerCertSha256"] = cleanPin(pin)
		}
		if ech := echConfig(p["ech-opts"], sni); ech != "" {
			settings["echConfigList"] = ech
		}
		transport["tlsSettings"] = settings
	}
	transport["security"] = security

	address := server
	if proto != "vmess" {
		address = unbracket(server)
	}
	if address == "" {
		return nil
	}
	peer := catalog.Config{"address": address, "port": port}
	var settings catalog.Config
	switch proto {
	case "vless":
		fields = append(fields, "uuid", "flow", "encryption", "packet-addr", "xudp")
		id, _, _ := strings.Cut(value(p["uuid"]), ":")
		if id == "" {
			return nil
		}
		u := catalog.Config{"id": id, "encryption": nonempty(value(p["encryption"]), "none")}
		if f := value(p["flow"]); f != "" {
			u["flow"] = f
		}
		peer["users"] = []any{u}
		settings = catalog.Config{"vnext": []any{peer}}
	case "vmess":
		fields = append(fields, "uuid", "alterId", "cipher")
		if id := value(p["uuid"]); id != "" {
			peer["users"] = []any{catalog.Config{"id": id, "security": nonempty(value(p["cipher"]), "auto")}}
		} else {
			return nil
		}
		settings = catalog.Config{"vnext": []any{peer}}
	case "trojan":
		fields = append(fields, "password")
		if password := value(p["password"]); password != "" {
			peer["password"] = password
		} else {
			return nil
		}
		settings = catalog.Config{"servers": []any{peer}}
	}
	if !onlyFields(p, fields) {
		return nil
	}
	return catalog.Config{"protocol": proto, "settings": settings, "streamSettings": transport}
}

func onlyFields(p catalog.Config, allowed []string) bool {
	for key := range p {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func nonempty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func unbracket(s string) string {
	if i := strings.IndexByte(s, ']'); strings.HasPrefix(s, "[") && i >= 0 {
		return s[1:i]
	}
	return s
}

func csv(s string, fallback []any) []any {
	var out []any
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

func joinOrText(value any) string {
	if list := listValue(value); list != nil {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			if item == nil {
				parts = append(parts, "null")
			} else {
				parts = append(parts, textValue(item))
			}
		}
		return strings.Join(parts, ",")
	}
	return textValue(value)
}

func cleanPin(v string) string { return strings.ToLower(strings.ReplaceAll(v, ":", "")) }

func parseInt(value string) (int64, error) {
	value = strings.TrimSpace(value)
	unsigned := strings.TrimLeft(value, "+-")
	if strings.HasPrefix(unsigned, "0x") || strings.HasPrefix(unsigned, "0X") {
		return strconv.ParseInt(value, 0, 64)
	}
	return strconv.ParseInt(value, 10, 64)
}

var hostname = regexp.MustCompile("^[a-zA-Z0-9.-]+$")

func echConfig(opts any, sni string) string {
	ech := mapValue(opts)
	if ech["enable"] != true {
		return ""
	}
	s := nonempty(strings.TrimSpace(textValue(ech["config"])), nonempty(strings.TrimSpace(textValue(ech["query-server-name"])), "1"))
	lower := strings.ToLower(s)
	const doh = "+https://223.5.5.5/dns-query"
	switch lower {
	case "0", "false":
		return ""
	case "1", "true":
		if host := strings.TrimSpace(sni); host != "" {
			return host + doh
		}
		return ""
	}
	for _, marker := range []string{"+https://", "+http://", "+tcp://", "+udp://"} {
		if strings.Contains(lower, marker) {
			return s
		}
	}
	if strings.Contains(s, "-----BEGIN") {
		var b strings.Builder
		for line := range strings.SplitSeq(strings.ReplaceAll(s, "\r", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "-----") {
				b.WriteString(line)
			}
		}
		return b.String()
	}
	if strings.Contains(s, ".") && hostname.MatchString(s) {
		return s + doh
	}
	return s
}

func wireguardOutbound(p catalog.Config) catalog.Config {
	known := []string{"name", "type", "server", "port", "udp", "private-key", "public-key", "pre-shared-key", "ip", "ipv6", "allowed-ips", "reserved", "mtu", "persistent-keepalive", "ip-version"}
	if !onlyFields(p, known) {
		return nil
	}
	server := strings.TrimSpace(textValue(p["server"]))
	sk := strings.TrimSpace(textValue(p["private-key"]))
	pk := strings.TrimSpace(textValue(p["public-key"]))
	port, err := parseInt(textValue(p["port"]))
	if err != nil || server == "" || sk == "" || pk == "" {
		return nil
	}
	var addresses []any
	for _, f := range []struct{ key, bits string }{{"ip", "/32"}, {"ipv6", "/128"}} {
		if ip := strings.TrimSpace(textValue(p[f.key])); ip != "" {
			if !strings.Contains(ip, "/") {
				ip += f.bits
			}
			addresses = append(addresses, ip)
		}
	}
	if len(addresses) == 0 {
		return nil
	}
	allowed := []any{"0.0.0.0/0", "::/0"}
	if list := listValue(p["allowed-ips"]); list != nil {
		allowed = make([]any, 0, len(list))
		for _, v := range list {
			if v == nil {
				allowed = append(allowed, "null")
			} else {
				allowed = append(allowed, textValue(v))
			}
		}
	}
	if strings.Contains(server, ":") && !strings.HasPrefix(server, "[") {
		server = "[" + server + "]"
	}
	peer := catalog.Config{"publicKey": pk, "endpoint": server + ":" + strconv.FormatInt(port, 10), "allowedIPs": allowed}
	if psk := strings.TrimSpace(textValue(p["pre-shared-key"])); psk != "" {
		peer["preSharedKey"] = psk
	}
	if v := p["persistent-keepalive"]; v != nil {
		peer["keepAlive"] = v
	}
	settings := catalog.Config{"secretKey": sk, "address": addresses, "peers": []any{peer}, "noKernelTun": true}
	if v := p["mtu"]; v != nil {
		settings["mtu"] = v
	}
	if v := p["reserved"]; v != nil {
		if len(listValue(v)) != 3 {
			return nil
		}
		settings["reserved"] = v
	}
	switch p["ip-version"] {
	case nil:
	case "ipv4":
		settings["domainStrategy"] = "ForceIPv4"
	case "ipv6":
		settings["domainStrategy"] = "ForceIPv6"
	default:
		return nil
	}
	return catalog.Config{"protocol": "wireguard", "settings": settings}
}

var bandwidthPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([kmgt]?)(?:b|bps)?$`)

func hysteriaOutbound(p catalog.Config) catalog.Config {
	obfs := textValue(p["obfs"])
	if p["skip-cert-verify"] == true && p["fingerprint"] == nil || obfs != "" && (obfs != "salamander" || len(textValue(p["obfs-password"])) < 4) {
		return nil
	}

	quic := catalog.Config{}
	if v := p["ports"]; v != nil {
		hop := catalog.Config{"ports": textValue(v)}
		if interval := textValue(p["hop-interval"]); interval != "" {
			hop["interval"] = interval
		}
		quic["udpHop"] = hop
	}
	for _, pair := range []struct{ key, xray string }{{"up", "brutalUp"}, {"down", "brutalDown"}} {
		raw := strings.ToLower(strings.TrimSpace(textValue(p[pair.key])))
		if raw == "" {
			continue
		}
		match := bandwidthPattern.FindStringSubmatch(raw)
		if match == nil {
			return nil
		}
		unit := nonempty(match[2], "m")
		value, _ := strconv.ParseFloat(match[1], 64)
		bytes := math.Floor(value * math.Pow(1024, float64(strings.Index("kmgt", unit)+1)) / 8)
		if bytes > 0 && bytes < 65536 {
			return nil
		}
		quic[pair.xray] = match[1] + " " + unit + "bps"
	}
	alpn := []any{"h3"}
	if l := listValue(p["alpn"]); len(l) > 0 {
		alpn = make([]any, 0, len(l))
		for _, v := range l {
			if v == nil {
				alpn = append(alpn, "null")
			} else {
				alpn = append(alpn, textValue(v))
			}
		}
	}
	sni := p["sni"]
	if textValue(sni) == "" {
		sni = p["server"]
	}
	tls := catalog.Config{"serverName": sni, "alpn": alpn}
	if pin := textValue(p["fingerprint"]); pin != "" {
		tls["pinnedPeerCertSha256"] = cleanPin(pin)
	}
	echSNI := p["sni"]
	if echSNI == nil {
		echSNI = p["server"]
	}
	if ech := echConfig(p["ech-opts"], textValue(echSNI)); ech != "" {
		tls["echConfigList"] = ech
	}
	password := p["password"]
	if password == nil {
		password = ""
	}
	stream := catalog.Config{"network": "hysteria", "security": "tls", "tlsSettings": tls, "hysteriaSettings": catalog.Config{"version": 2, "auth": password}}
	if obfs != "" || len(quic) > 0 {
		mask := catalog.Config{}
		if obfs != "" {
			mask["udp"] = []any{catalog.Config{"type": "salamander", "settings": catalog.Config{"password": p["obfs-password"]}}}
		}
		if len(quic) > 0 {
			mask["quicParams"] = quic
		}
		stream["finalmask"] = mask
	}
	return catalog.Config{
		"protocol":       "hysteria",
		"settings":       catalog.Config{"version": 2, "address": p["server"], "port": p["port"]},
		"streamSettings": stream,
	}
}
