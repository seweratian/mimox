package catalog

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var xrayNodeProtocols = []string{"vless", "vmess", "trojan", "shadowsocks", "socks", "http", "wireguard", "hysteria"}

// parseXrayConfig keeps each proxy outbound of a full Xray config as the
// node's Xray outbound, and adds a mihomo spec only where converting it
// back with toXray gives the same outbound, so mihomo never runs a lossy
// copy. freedom, blackhole, dns and loopback outbounds are skipped; an
// outbound chained through another (proxySettings, sockopt.dialerProxy)
// becomes a warning.
func parseXrayConfig(items []any, toXray XrayConverter) ([]SubscriptionNode, []string) {
	var nodes []SubscriptionNode
	var warnings []string
	taken := map[string]bool{}
	for i, raw := range items {
		o, ok := raw.(Config)
		if !ok {
			continue
		}
		proto := configString(o, "protocol")
		if !slices.Contains(xrayNodeProtocols, proto) {
			continue
		}
		label := fmt.Sprintf("outbound %d (%s)", i+1, proto)
		stream, _ := o["streamSettings"].(Config)
		sockopt, _ := stream["sockopt"].(Config)
		if o["proxySettings"] != nil || sockopt["dialerProxy"] != nil {
			warnings = append(warnings, label+": chained through another outbound; not imported")
			continue
		}
		outbound := maps.Clone(o)
		delete(outbound, "tag")
		delete(outbound, "sendThrough")
		delete(outbound, "mux")
		name := strings.TrimSpace(configString(o, "tag"))
		summary := XraySummary(outbound, "")
		if name == "" {
			name = fmt.Sprintf("%s %v:%v", proto, summary["server"], summary["port"])
		}
		if summary["server"] == nil || summary["port"] == nil {
			warnings = append(warnings, label+": missing server or port")
			continue
		}
		name = uniqueName(taken, name)
		spec, err := mihomoFromXray(outbound, toXray)
		if err != nil {
			warnings = append(warnings, label+": "+err.Error())
			continue
		}
		if spec == nil {
			nodes = append(nodes, xrayOnlySubscriptionNode(outbound, name))
			continue
		}
		spec["name"] = name
		nodes = append(nodes, nativeSubscriptionNode(spec, outbound))
	}
	return nodes, warnings
}

// mihomoFromXray converts an outbound to a mihomo spec, or returns nil
// when mihomo would not run exactly the same node. An error means the
// outbound itself is malformed.
func mihomoFromXray(o Config, toXray XrayConverter) (Config, error) {
	settings, _ := o["settings"].(Config)
	if settings == nil {
		return nil, errors.New("missing settings")
	}
	proto := configString(o, "protocol")
	if proto == "socks" || proto == "http" {
		return plainProxyFromXray(proto, settings, o["streamSettings"] != nil), nil
	}
	if toXray == nil {
		return nil, nil
	}
	spec := xrayToNative(proto, settings, o)
	if spec == nil {
		return nil, nil
	}
	back := toXray(spec)
	if back == nil {
		return nil, nil
	}
	if settings, ok := back["settings"].(Config); ok {
		// MimoX sets this for its own runs; it is not part of the node.
		delete(settings, "noKernelTun")
	}
	want, errWant := CanonicalJSON(o)
	got, errGot := CanonicalJSON(back)
	if errWant != nil || errGot != nil || want != got {
		return nil, nil
	}
	return spec, nil
}

func plainProxyFromXray(proto string, settings Config, hasStream bool) Config {
	server := firstIdentityMap(settings["servers"])
	if server == nil || hasStream || len(settings) != 1 {
		return nil
	}
	users, _ := server["users"].([]any)
	if len(users) > 1 {
		return nil
	}
	spec := Config{"type": "socks5", "server": server["address"], "port": server["port"]}
	if proto == "http" {
		spec["type"] = "http"
	} else {
		spec["udp"] = true
	}
	if user := firstIdentityMap(users); user != nil {
		copyNonempty(spec, "username", configString(user, "user"))
		copyNonempty(spec, "password", configString(user, "pass"))
	}
	return spec
}

// xrayToNative is the inverse of policy's Xray rebuild for the fields
// both engines share; the caller verifies the round trip.
func xrayToNative(proto string, settings, o Config) Config {
	stream, _ := o["streamSettings"].(Config)
	switch proto {
	case "wireguard":
		return wireGuardFromXray(settings)
	case "hysteria":
		return hysteriaFromXray(settings, stream)
	case "shadowsocks":
		s := firstIdentityMap(settings["servers"])
		if s == nil || stream != nil {
			return nil
		}
		return Config{"type": "ss", "server": s["address"], "port": s["port"], "cipher": s["method"], "password": s["password"]}
	}
	var peer, user Config
	spec := Config{"type": proto}
	switch proto {
	case "vless", "vmess":
		peer = firstIdentityMap(settings["vnext"])
		user = firstIdentityMap(peer["users"])
		if user == nil {
			return nil
		}
		spec["uuid"] = user["id"]
		if proto == "vless" {
			copyNonempty(spec, "flow", configString(user, "flow"))
			if enc := configString(user, "encryption"); enc != "" && enc != "none" {
				spec["encryption"] = enc
			}
		} else {
			spec["alterId"] = int64(0)
			copyNonempty(spec, "cipher", configString(user, "security"))
		}
	case "trojan":
		peer = firstIdentityMap(settings["servers"])
		spec["password"] = peer["password"]
	}
	if peer == nil {
		return nil
	}
	spec["server"], spec["port"] = peer["address"], peer["port"]
	if !nativeStream(proto, stream, spec) {
		return nil
	}
	return spec
}

func nativeStream(proto string, stream, spec Config) bool {
	network := fallbackString(configString(stream, "network"), "tcp")
	sub := func(key string) Config { m, _ := stream[key].(Config); return m }
	switch network {
	case "tcp", "raw":
		header, _ := sub("tcpSettings")["header"].(Config)
		if configString(header, "type") == "http" {
			request, _ := header["request"].(Config)
			opts := Config{}
			if paths, ok := request["path"].([]any); ok {
				opts["path"] = paths
			}
			copyNonempty(opts, "method", configString(request, "method"))
			if headers, ok := request["headers"].(Config); ok && len(headers) != 0 {
				opts["headers"] = maps.Clone(headers)
			}
			spec["network"], spec["http-opts"] = "http", opts
		}
	case "ws", "httpupgrade":
		data := sub(network + "Settings")
		opts := Config{"path": data["path"]}
		headers, _ := data["headers"].(Config)
		headers = maps.Clone(headers)
		if host := configString(data, "host"); host != "" {
			if headers == nil {
				headers = Config{}
			}
			headers["Host"] = host
		}
		if len(headers) != 0 {
			opts["headers"] = headers
		}
		if network == "httpupgrade" {
			opts["v2ray-http-upgrade"] = true
		}
		spec["network"], spec["ws-opts"] = "ws", opts
	case "grpc":
		spec["network"], spec["grpc-opts"] = "grpc", Config{"grpc-service-name": sub("grpcSettings")["serviceName"]}
	case "xhttp":
		data := sub("xhttpSettings")
		opts := Config{"path": data["path"], "mode": data["mode"]}
		copyNonempty(opts, "host", configString(data, "host"))
		spec["network"], spec["xhttp-opts"] = "xhttp", opts
	default:
		return false
	}
	sniKey := "servername"
	if proto == "trojan" {
		sniKey = "sni"
	}
	switch configString(stream, "security") {
	case "", "none":
	case "tls":
		t := sub("tlsSettings")
		if proto != "trojan" {
			spec["tls"] = true
		}
		copyNonempty(spec, sniKey, configString(t, "serverName"))
		copyNonempty(spec, "client-fingerprint", configString(t, "fingerprint"))
		copyNonempty(spec, "fingerprint", configString(t, "pinnedPeerCertSha256"))
		if alpn, ok := t["alpn"].([]any); ok {
			spec["alpn"] = alpn
		}
		if ech := configString(t, "echConfigList"); ech != "" {
			spec["ech-opts"] = Config{"enable": true, "config": ech}
		}
	case "reality":
		r := sub("realitySettings")
		opts := Config{"public-key": r["publicKey"]}
		copyNonempty(opts, "short-id", configString(r, "shortId"))
		copyNonempty(spec, sniKey, configString(r, "serverName"))
		copyNonempty(spec, "client-fingerprint", configString(r, "fingerprint"))
		spec["reality-opts"] = opts
	default:
		return false
	}
	return true
}

func wireGuardFromXray(settings Config) Config {
	peers, _ := settings["peers"].([]any)
	peer := firstIdentityMap(peers)
	if len(peers) != 1 || peer == nil {
		return nil
	}
	host, port := splitEndpoint(configString(peer, "endpoint"))
	if host == "" || port == nil {
		return nil
	}
	spec := Config{"type": "wireguard", "server": host, "port": *port, "udp": true,
		"private-key": settings["secretKey"], "public-key": peer["publicKey"], "allowed-ips": peer["allowedIPs"]}
	copyNonempty(spec, "pre-shared-key", configString(peer, "preSharedKey"))
	if v := peer["keepAlive"]; v != nil {
		spec["persistent-keepalive"] = v
	}
	addresses, _ := settings["address"].([]any)
	for _, raw := range addresses {
		s, _ := raw.(string)
		prefix, ok := strings.CutSuffix(s, "/32")
		key := "ip"
		if !ok {
			if prefix, ok = strings.CutSuffix(s, "/128"); !ok {
				return nil
			}
			key = "ipv6"
		}
		if spec[key] != nil {
			return nil
		}
		spec[key] = prefix
	}
	for _, key := range []string{"mtu", "reserved"} {
		if v := settings[key]; v != nil {
			spec[key] = v
		}
	}
	switch settings["domainStrategy"] {
	case nil:
	case "ForceIPv4":
		spec["ip-version"] = "ipv4"
	case "ForceIPv6":
		spec["ip-version"] = "ipv6"
	default:
		return nil
	}
	return spec
}

func hysteriaFromXray(settings, stream Config) Config {
	hy, _ := stream["hysteriaSettings"].(Config)
	tls, _ := stream["tlsSettings"].(Config)
	spec := Config{"type": "hysteria2", "server": settings["address"], "port": settings["port"], "password": hy["auth"]}
	copyNonempty(spec, "sni", configString(tls, "serverName"))
	copyNonempty(spec, "fingerprint", configString(tls, "pinnedPeerCertSha256"))
	if alpn, ok := tls["alpn"].([]any); ok && !(len(alpn) == 1 && alpn[0] == "h3") {
		spec["alpn"] = alpn
	}
	if ech := configString(tls, "echConfigList"); ech != "" {
		spec["ech-opts"] = Config{"enable": true, "config": ech}
	}
	mask, _ := stream["finalmask"].(Config)
	if udp, _ := mask["udp"].([]any); len(udp) == 1 {
		salamander, _ := udp[0].(Config)
		password, _ := salamander["settings"].(Config)
		spec["obfs"], spec["obfs-password"] = "salamander", password["password"]
	}
	quic, _ := mask["quicParams"].(Config)
	if hop, ok := quic["udpHop"].(Config); ok {
		spec["ports"] = hop["ports"]
		copyNonempty(spec, "hop-interval", configString(hop, "interval"))
	}
	for _, f := range [][2]string{{"brutalUp", "up"}, {"brutalDown", "down"}} {
		copyNonempty(spec, f[1], configString(quic, f[0]))
	}
	return spec
}
