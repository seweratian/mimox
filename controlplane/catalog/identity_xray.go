package catalog

import "strings"

// XraySummary supplies fingerprint and display fields for an Xray-only node.
func XraySummary(outbound Config, name string) Config {
	protocol := identityText(outbound["protocol"])
	if outbound["protocol"] == nil {
		protocol = "?"
	}
	switch protocol {
	case "shadowsocks":
		protocol = "ss"
	case "socks":
		protocol = "socks5"
	case "hysteria":
		protocol = "hysteria2"
	}
	settings, _ := outbound["settings"].(Config)
	server := settings
	for _, key := range []string{"vnext", "servers", "peers"} {
		if item := firstIdentityMap(settings[key]); item != nil {
			server = item
			break
		}
	}
	user := firstIdentityMap(server["users"])
	if user == nil {
		user = server
	}
	host, port := server["address"], server["port"]
	if ep := identityText(server["endpoint"]); ep != "" {
		epHost, epPort := splitEndpoint(ep)
		if host == nil {
			host = epHost
		}
		if port == nil && epPort != nil {
			port = *epPort
		}
	}
	out := Config{"name": name, "type": protocol, "server": host, "port": port}
	for _, key := range []struct{ in, out string }{{"id", "uuid"}, {"password", "password"}, {"pass", "password"}, {"user", "username"}} {
		if value := user[key.in]; value != nil {
			out[key.out] = value
		}
	}
	return out
}

func splitEndpoint(s string) (string, *int64) {
	var host, port string
	if close := strings.IndexByte(s, ']'); strings.HasPrefix(s, "[") && close > 1 {
		host = s[1:close]
		port = strings.TrimPrefix(s[close+1:], ":")
		if !strings.HasPrefix(s[close+1:], ":") {
			port = ""
		}
	} else if colon := strings.IndexByte(s, ':'); colon > 0 && colon == strings.LastIndexByte(s, ':') {
		host, port = s[:colon], s[colon+1:]
	} else {
		host = s
	}
	if i, err := borrowID(port); err == nil {
		return host, &i
	}
	return host, nil
}

func firstIdentityMap(v any) Config {
	if l, ok := v.([]any); ok && len(l) > 0 {
		m, _ := l[0].(Config)
		return m
	}
	if l, ok := v.([]Config); ok && len(l) > 0 {
		return l[0]
	}
	return nil
}
