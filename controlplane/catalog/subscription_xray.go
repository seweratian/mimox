package catalog

import (
	"regexp"
	"strconv"
	"strings"
)

func subscriptionXrayURL(proto string, u subscriptionURL) Config {
	peer := Config{"address": u.host, "port": u.port}
	q := u.query
	switch proto {
	case "vless":
		user, _, _ := strings.Cut(u.userInfo, ":")
		if user == "" {
			return nil
		}
		stream := subscriptionXrayStream(q, "none", "")
		if stream == nil {
			return nil
		}
		account := Config{"id": user, "encryption": fallbackString(q["encryption"], "none")}
		copyNonempty(account, "flow", q["flow"])
		peer["users"] = []any{account}
		return Config{"protocol": proto, "streamSettings": stream, "settings": Config{"vnext": []any{peer}}}
	case "trojan":
		if u.userInfo == "" {
			return nil
		}
		stream := subscriptionXrayStream(q, "tls", u.host)
		if stream == nil {
			return nil
		}
		peer["password"] = u.userInfo
		return Config{"protocol": proto, "streamSettings": stream, "settings": Config{"servers": []any{peer}}}
	default:
		return nil
	}
}

func subscriptionXrayStream(q map[string]string, defaultSecurity, defaultSNI string) Config {
	network := strings.ToLower(fallbackString(q["type"], "tcp"))
	if network == "raw" {
		network = "tcp"
	}
	security := strings.ToLower(fallbackString(q["security"], defaultSecurity))
	out := Config{"network": network, "security": security}
	switch network {
	case "tcp":
		if strings.EqualFold(q["headerType"], "http") {
			paths := subscriptionCSV(q["path"])
			if paths == nil {
				paths = []any{"/"}
			}
			request := Config{"path": paths}
			copyNonempty(request, "method", q["method"])
			if q["host"] != "" {
				request["headers"] = Config{"Host": subscriptionCSV(q["host"])}
			}
			out["tcpSettings"] = Config{"header": Config{"type": "http", "request": request}}
		}
	case "ws", "httpupgrade":
		data := Config{"path": fallbackString(q["path"], "/")}
		copyNonempty(data, "host", q["host"])
		out[network+"Settings"] = data
	case "grpc":
		data := Config{"serviceName": q["serviceName"]}
		if strings.EqualFold(q["mode"], "multi") {
			data["multiMode"] = true
		}
		copyNonempty(data, "authority", q["authority"])
		out["grpcSettings"] = data
	case "xhttp", "splithttp":
		data := Config{"path": fallbackString(q["path"], "/"), "mode": fallbackString(q["mode"], "auto")}
		copyNonempty(data, "host", q["host"])
		if q["extra"] != "" {
			extra, err := linkExtra(q["extra"])
			if err != nil {
				return nil
			}
			if extra != nil {
				data["extra"] = extra
			}
		}
		out["network"], out["xhttpSettings"] = "xhttp", data
	case "kcp", "mkcp":
		if q["seed"] != "" || (q["headerType"] != "" && q["headerType"] != "none") {
			return nil
		}
		out["network"], out["kcpSettings"] = "kcp", Config{}
	default:
		return nil
	}
	switch security {
	case "none":
	case "tls":
		if (subscriptionTruthy(q["allowInsecure"]) || subscriptionTruthy(q["insecure"])) && q["pcs"] == "" {
			return nil
		}
		sni := fallbackString(q["sni"], defaultSNI)
		data := Config{}
		copyNonempty(data, "serverName", sni)
		copyNonempty(data, "fingerprint", q["fp"])
		copyNonempty(data, "pinnedPeerCertSha256", strings.ToLower(strings.ReplaceAll(q["pcs"], ":", "")))
		copyNonempty(data, "echConfigList", xrayECH(q["ech"], sni))
		copyNonempty(data, "echForceQuery", q["echForceQuery"])
		if alpn := subscriptionCSV(q["alpn"]); alpn != nil {
			data["alpn"] = alpn
		}
		out["tlsSettings"] = data
	case "reality":
		if q["pbk"] == "" {
			return nil
		}
		data := Config{"fingerprint": fallbackString(q["fp"], "chrome"), "publicKey": q["pbk"]}
		for _, pair := range [][2]string{{"serverName", "sni"}, {"shortId", "sid"}, {"spiderX", "spx"}, {"mldsa65Verify", "pqv"}} {
			copyNonempty(data, pair[0], q[pair[1]])
		}
		out["realitySettings"] = data
	default:
		return nil
	}
	return out
}

var bandwidthSyntax = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)(?:b|bps)?$`)

func subscriptionHy2Outbound(p Config) Config {
	pin, obfs := configString(p, "fingerprint"), configString(p, "obfs")
	password := configString(p, "obfs-password")
	if p["skip-cert-verify"] == true && pin == "" || obfs != "" && (obfs != "salamander" || len(password) < 4) {
		return nil
	}

	quic := Config{}
	if p["ports"] != nil {
		quic["udpHop"] = Config{"ports": p["ports"]}
	}
	for src, dst := range map[string]string{"up": "brutalUp", "down": "brutalDown"} {
		raw := strings.ToLower(strings.TrimSpace(configString(p, src)))
		if raw == "" {
			continue
		}
		m := bandwidthSyntax.FindStringSubmatch(raw)
		if m == nil {
			return nil
		}
		unit := fallbackString(m[2], "m")
		v, err := strconv.ParseFloat(m[1], 64)
		shift := 10 * (1 + strings.Index("kmgt", unit))
		if err != nil || v > 0 && v*float64(int64(1)<<shift)/8 < 65536 {
			return nil
		}
		quic[dst] = m[1] + " " + unit + "bps"
	}
	sni := fallbackString(configString(p, "sni"), configString(p, "server"))
	alpn, _ := p["alpn"].([]any)
	if len(alpn) == 0 {
		alpn = []any{"h3"}
	}
	tls := Config{"serverName": sni, "alpn": alpn}
	copyNonempty(tls, "pinnedPeerCertSha256", pin)
	if m, ok := p["ech-opts"].(Config); ok && m["enable"] == true {
		raw := fallbackString(configString(m, "config"), fallbackString(configString(m, "query-server-name"), "true"))
		copyNonempty(tls, "echConfigList", xrayECH(raw, sni))
	}
	stream := Config{"network": "hysteria", "security": "tls", "tlsSettings": tls, "hysteriaSettings": Config{"version": 2, "auth": configString(p, "password")}}
	if obfs != "" || len(quic) > 0 {
		finalmask := Config{}
		if obfs != "" {
			finalmask["udp"] = []any{Config{"type": "salamander", "settings": Config{"password": password}}}
		}
		if len(quic) > 0 {
			finalmask["quicParams"] = quic
		}
		stream["finalmask"] = finalmask
	}
	return Config{"protocol": "hysteria", "settings": Config{"version": 2, "address": p["server"], "port": p["port"]}, "streamSettings": stream}
}
