package catalog

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

func subscriptionPin(raw string) (string, error) {
	value := strings.ToLower(strings.ReplaceAll(raw, ":", ""))
	if _, err := hex.DecodeString(value); len(value) != 64 || err != nil {
		return "", errors.New("invalid SHA-256 certificate pin")
	}
	return value, nil
}

var echHostname = regexp.MustCompile(`^[a-zA-Z0-9.-]+$`)

func echSplit(s string) int {
	for _, v := range []string{"+https://", "+http://", "+tcp://", "+udp://"} {
		if i := strings.Index(strings.ToLower(s), v); i >= 0 {
			return i
		}
	}
	return -1
}

func stripECH(s string) string {
	var out strings.Builder
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "-----") {
			out.WriteString(line)
		}
	}
	return out.String()
}

func subscriptionECH(raw string) Config {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" || strings.EqualFold(s, "false") {
		return nil
	}
	out := Config{"enable": true}
	switch {
	case subscriptionTruthy(s):
	case strings.Contains(s, "-----BEGIN"):
		copyNonempty(out, "config", stripECH(s))
	case echSplit(s) >= 0:
		copyNonempty(out, "query-server-name", strings.TrimSpace(s[:echSplit(s)]))
	case strings.Contains(s, ".") && echHostname.MatchString(s):
		out["query-server-name"] = s
	default:
		out["config"] = s
	}
	return out
}

func xrayECH(raw, sni string) string {
	s := strings.TrimSpace(raw)
	switch {
	case s == "" || s == "0" || strings.EqualFold(s, "false"):
		return ""
	case subscriptionTruthy(s):
		if sni == "" {
			return ""
		}
		return sni + "+https://223.5.5.5/dns-query"
	case echSplit(s) >= 0:
		return s
	case strings.Contains(s, "-----BEGIN"):
		return stripECH(s)
	case strings.Contains(s, ".") && echHostname.MatchString(s):
		return s + "+https://223.5.5.5/dns-query"
	default:
		return s
	}
}

func applySubscriptionTLS(p Config, q map[string]string, sniKey, security string) error {
	security = strings.ToLower(security)
	if strings.HasSuffix(security, "tls") || security == "reality" {
		p["tls"] = true
		p["client-fingerprint"] = fallbackString(q["fp"], "chrome")
		if v := subscriptionCSV(q["alpn"]); v != nil {
			p["alpn"] = v
		}
		if q["pcs"] != "" {
			pin, err := subscriptionPin(q["pcs"])
			if err != nil {
				return err
			}
			p["fingerprint"] = pin
		}
		if ech := subscriptionECH(q["ech"]); ech != nil && security != "reality" {
			p["ech-opts"] = ech
		}
	}
	copyNonempty(p, sniKey, q["sni"])
	if subscriptionTruthy(q["allowInsecure"]) || subscriptionTruthy(q["insecure"]) {
		p["skip-cert-verify"] = true
	}
	if q["pbk"] != "" {
		p["reality-opts"] = Config{"public-key": q["pbk"], "short-id": q["sid"]}
	}
	return nil
}

func applySubscriptionTransport(p Config, q map[string]string, allowHTTP bool) error {
	network := strings.ToLower(fallbackString(q["type"], "tcp"))
	switch {
	case allowHTTP && network == "tcp" && strings.EqualFold(q["headerType"], "http"):
		network = "http"
	case network == "http":
		network = "h2"
	}
	switch network {
	case "tcp":
		p["network"] = "tcp"
	case "http":
		p["network"] = "http"
		paths := subscriptionCSV(q["path"])
		if paths == nil {
			paths = []any{"/"}
		}
		opts := Config{"path": paths}
		copyNonempty(opts, "method", q["method"])
		if hosts := subscriptionCSV(q["host"]); hosts != nil {
			opts["headers"] = Config{"Host": hosts}
		}
		p["http-opts"] = opts
	case "h2":
		p["network"] = "h2"
		opts := Config{"path": fallbackString(q["path"], "/")}
		if hosts := subscriptionCSV(q["host"]); hosts != nil {
			opts["host"] = hosts
		}
		p["h2-opts"] = opts
	case "ws", "httpupgrade":
		p["network"] = "ws"
		opts := Config{"path": queryDefault(q, "path", "/")}
		if q["host"] != "" {
			opts["headers"] = Config{"Host": q["host"]}
		}
		if network == "httpupgrade" {
			opts["v2ray-http-upgrade"] = true
		}
		if q["ed"] != "" {
			early, err := parseSubscriptionInt(q["ed"])
			if err != nil {
				return errors.New("invalid early-data length")
			}
			if network == "ws" {
				opts["max-early-data"], opts["early-data-header-name"] = early, "Sec-WebSocket-Protocol"
			} else {
				opts["v2ray-http-upgrade-fast-open"] = true
			}
		}
		copyNonempty(opts, "early-data-header-name", q["eh"])
		p["ws-opts"] = opts
	case "grpc":
		p["network"] = "grpc"
		p["grpc-opts"] = Config{"grpc-service-name": q["serviceName"]}
	case "xhttp":
		opts := Config{}
		for _, key := range []string{"path", "host", "mode"} {
			copyNonempty(opts, key, q[key])
		}
		if raw := q["extra"]; raw != "" {
			extra, err := linkExtra(raw)
			if err != nil {
				return errors.New("invalid XHTTP extra JSON")
			}
			projectXHTTPExtra(opts, extra)
		}
		p["network"], p["xhttp-opts"] = "xhttp", opts
	default:
		return errors.New("unsupported native transport")
	}
	return nil
}

func projectXHTTPExtra(opts, extra Config) {
	for _, pair := range [][2]string{
		{"xPaddingBytes", "x-padding-bytes"}, {"xPaddingKey", "x-padding-key"}, {"xPaddingHeader", "x-padding-header"},
		{"xPaddingPlacement", "x-padding-placement"}, {"xPaddingMethod", "x-padding-method"}, {"uplinkHTTPMethod", "uplink-http-method"},
		{"sessionIDTable", "session-table"}, {"seqPlacement", "seq-placement"}, {"seqKey", "seq-key"},
		{"uplinkDataPlacement", "uplink-data-placement"}, {"uplinkDataKey", "uplink-data-key"},
	} {
		copyNonempty(opts, pair[1], configString(extra, pair[0]))
	}
	copyNonempty(opts, "session-placement", fallbackString(configString(extra, "sessionIDPlacement"), configString(extra, "sessionPlacement")))
	copyNonempty(opts, "session-key", fallbackString(configString(extra, "sessionIDKey"), configString(extra, "sessionKey")))
	if v := configString(extra, "sessionIDLength"); v != "" {
		opts["session-length"] = v
	} else if n, ok := importInt(extra["sessionIDLength"]); ok {
		opts["session-length"] = strconv.FormatInt(n, 10)
	}
	if h, ok := extra["headers"].(Config); ok && len(h) > 0 {
		opts["headers"] = h
	}
	if extra["noGRPCHeader"] == true {
		opts["no-grpc-header"] = true
	}
	if b, ok := extra["xPaddingObfsMode"].(bool); ok {
		opts["x-padding-obfs-mode"] = b
	}
	for _, pair := range [][2]string{{"uplinkChunkSize", "uplink-chunk-size"}, {"scMaxEachPostBytes", "sc-max-each-post-bytes"}, {"scMinPostsIntervalMs", "sc-min-posts-interval-ms"}} {
		if n, ok := importInt(extra[pair[0]]); ok {
			opts[pair[1]] = n
		}
	}
	if xmux, ok := extra["xmux"].(Config); ok {
		if reuse := projectXHTTPReuse(xmux); len(reuse) > 0 {
			opts["reuse-settings"] = reuse
		}
	}
	if ds, ok := extra["downloadSettings"].(Config); ok {
		if down := projectXHTTPDownload(ds); len(down) > 0 {
			opts["download-settings"] = down
		}
	}
}

func projectXHTTPReuse(m Config) Config {
	out := Config{}
	for _, pair := range [][2]string{{"maxConnections", "max-connections"}, {"maxConcurrency", "max-concurrency"},
		{"cMaxReuseTimes", "c-max-reuse-times"}, {"hMaxRequestTimes", "h-max-request-times"}, {"hMaxReusableSecs", "h-max-reusable-secs"}} {
		if n, ok := importInt(m[pair[0]]); ok {
			out[pair[1]] = strconv.FormatInt(n, 10)
		} else {
			copyNonempty(out, pair[1], configString(m, pair[0]))
		}
	}
	if n, ok := importInt(m["hKeepAlivePeriod"]); ok {
		out["h-keep-alive-period"] = n
	}
	return out
}

func projectXHTTPDownload(m Config) Config {
	out := Config{}
	copyNonempty(out, "server", configString(m, "address"))
	if n, ok := importInt(m["port"]); ok {
		out["port"] = n
	}
	security := strings.ToLower(configString(m, "security"))
	if security == "tls" || security == "reality" {
		out["tls"] = true
		tls, _ := m["tlsSettings"].(Config)
		copyNonempty(out, "servername", configString(tls, "serverName"))
		copyNonempty(out, "client-fingerprint", configString(tls, "fingerprint"))
		if alpn, ok := tls["alpn"].([]any); ok && len(alpn) > 0 {
			list := []any{}
			for _, a := range alpn {
				if _, ok := a.(string); ok {
					list = append(list, a)
				}
			}
			out["alpn"] = list
		}
		if tls["allowInsecure"] == true {
			out["skip-cert-verify"] = true
		}
		if security == "reality" {
			r, _ := m["realitySettings"].(Config)
			opts := Config{}
			copyNonempty(opts, "public-key", configString(r, "publicKey"))
			copyNonempty(opts, "short-id", configString(r, "shortId"))
			if len(opts) > 0 {
				out["reality-opts"] = opts
			}
		}
	}
	x, _ := m["xhttpSettings"].(Config)
	copyNonempty(out, "path", configString(x, "path"))
	copyNonempty(out, "host", configString(x, "host"))
	if headers, ok := x["headers"].(Config); ok && len(headers) > 0 {
		out["headers"] = headers
	}
	if e, ok := x["extra"].(Config); ok {
		if xmux, ok := e["xmux"].(Config); ok {
			if reuse := projectXHTTPReuse(xmux); len(reuse) > 0 {
				out["reuse-settings"] = reuse
			}
		}
	}
	return out
}

func configString(m Config, k string) string { s, _ := m[k].(string); return s }

func importInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

func linkExtra(raw string) (Config, error) {
	if !json.Valid([]byte(raw)) {
		return nil, errors.New("invalid link JSON")
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return nil, nil
	}
	return decodeConfig(raw)
}
