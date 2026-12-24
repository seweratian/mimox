package policy

import (
	"maps"
	"net/netip"
	"regexp"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// MimoX stores an Xray outbound as links and shared configs give it: the
// server inside vnext or servers, the names of the day it was written. Node
// identity, backups and CheckXrayOutbound all read that form, so it stays as
// it is. XrayEngineForm and xrayRefusal are the two places that know how the
// pinned Xray (controlplane/upstream-manifest.json) differs from it.

// XrayEngineForm writes a stored outbound the way the pinned Xray reads it.
func XrayEngineForm(stored catalog.Config) catalog.Config {
	out := maps.Clone(stored)
	settings := own(out, "settings")
	for _, key := range []string{"vnext", "servers"} {
		if server := firstMap(settings[key]); server != nil {
			delete(settings, key)
			maps.Copy(settings, server)
			if user := firstMap(server["users"]); user != nil {
				delete(settings, "users")
				maps.Copy(settings, user)
			}
		}
	}
	if out["protocol"] == "wireguard" {
		strategy := wireguardStrategy(settings)
		delete(settings, "domainStrategy")
		// Names are looked up on this device, not by a public server at the
		// far end of the tunnel, which a tunnel into a LAN cannot reach.
		out["targetStrategy"] = strategy
		own(own(out, "streamSettings"), "sockopt")["domainStrategy"] = strategy
	}
	if out["streamSettings"] != nil {
		streamEngineForm(own(out, "streamSettings"))
	}
	return out
}

// wireguardStrategy is the outbound's own domainStrategy, or the address
// families its interface has.
func wireguardStrategy(settings catalog.Config) any {
	if strategy := settings["domainStrategy"]; strategy != nil {
		return strategy
	}
	var v4, v6 bool
	for _, address := range listValue(settings["address"]) {
		if strings.Contains(textValue(address), ":") {
			v6 = true
		} else {
			v4 = true
		}
	}
	switch {
	case !v6:
		return "ForceIPv4"
	case !v4:
		return "ForceIPv6"
	}
	return "ForceIP"
}

// streamEngineForm rewrites stream, which the caller owns.
func streamEngineForm(stream catalog.Config) {
	if quic := mapValue(mapValue(stream["finalmask"])["quicParams"]); quic["udpHop"] != nil {
		mask := own(stream, "finalmask")
		hop := mapValue(own(mask, "quicParams")["udpHop"])
		delete(mapValue(mask["quicParams"]), "udpHop")
		settings := catalog.Config{"mode": "intervalLocal,intervalRemote", "remotePorts": hop["ports"]}
		if hop["interval"] != nil {
			settings["interval"] = hop["interval"]
		}
		// The mask that dials comes first.
		mask["udp"] = append([]any{catalog.Config{"type": "udphop", "settings": settings}}, listValue(mask["udp"])...)
	}
	if stream["xhttpSettings"] != nil {
		xhttp := own(stream, "xhttpSettings")
		xhttpEngineForm(xhttp)
		if xhttp["extra"] != nil {
			xhttpEngineForm(own(xhttp, "extra"))
		}
	}
}

func xhttpEngineForm(xhttp catalog.Config) {
	for before, now := range map[string]string{"sessionPlacement": "sessionIDPlacement", "sessionKey": "sessionIDKey"} {
		if value, ok := xhttp[before]; ok {
			delete(xhttp, before)
			if xhttp[now] == nil {
				xhttp[now] = value
			}
		}
	}
	if xhttp["downloadSettings"] != nil {
		streamEngineForm(own(xhttp, "downloadSettings"))
	}
}

// own replaces the object parent holds at key with a copy to write to.
func own(parent catalog.Config, key string) catalog.Config {
	child := catalog.Config{}
	maps.Copy(child, mapValue(parent[key]))
	parent[key] = child
	return child
}

func firstMap(v any) catalog.Config {
	if list := listValue(v); len(list) > 0 {
		return mapValue(list[0])
	}
	return nil
}

// xrayRefusal says why the pinned Xray would not start with a stored
// outbound, "" when it would. One it refuses would stop every other node's
// Xray too.
func xrayRefusal(stored catalog.Config) string {
	settings := mapValue(XrayEngineForm(stored)["settings"])
	switch stored["protocol"] {
	case "shadowsocks":
		if method := strings.ToLower(textValue(settings["method"])); method == "none" || method == "plain" {
			return "Xray 已不支持不加密的 Shadowsocks"
		}
	case "vless", "trojan":
		security := nonempty(textValue(mapValue(stored["streamSettings"])["security"]), "none")
		encryption := nonempty(textValue(settings["encryption"]), "none")
		if security == "none" && encryption == "none" && !privateServer(textValue(settings["address"])) {
			return "Xray 不再连接公网上没有加密的 VLESS 和 Trojan 服务器"
		}
	}
	return ""
}

// privateNames are the names Xray counts as private: these domains and
// names without a dot.
var privateNames = regexp.MustCompile(`^([a-z]([a-z0-9-]{0,61}[a-z0-9])?|(.*\.)?(lan|localdomain|example|invalid|localhost|test|local|home\.arpa|internal))$`)

func privateServer(host string) bool {
	if ip, err := netip.ParseAddr(unbracket(host)); err == nil {
		ip = ip.Unmap()
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
	}
	return privateNames.MatchString(strings.TrimSuffix(strings.ToLower(host), "."))
}
