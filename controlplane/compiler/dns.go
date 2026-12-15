package compiler

import (
	"net"
	"regexp"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

func defaultSniffer() catalog.Config {
	return catalog.Config{
		"enable": true, "parse-pure-ip": true, "override-destination": true,
		"sniff": catalog.Config{
			"HTTP": catalog.Config{"ports": []any{80, "8080-8880"}, "override-destination": true},
			"TLS":  catalog.Config{"ports": []any{443, 8443}, "override-destination": true},
		},
		"skip-domain": []any{"Mijia Cloud", "+.push.apple.com"},
	}
}

func defaultDNS(ipv6 bool) catalog.Config {
	return catalog.Config{
		"enable": true, "ipv6": ipv6, "enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/16",
		"fake-ip-filter-mode": "rule", "respect-rules": true,
		"fake-ip-filter": []any{
			"DOMAIN-SUFFIX,google.cn,fake-ip", "DOMAIN-SUFFIX,g.cn,fake-ip", "DOMAIN-SUFFIX,googleapis.cn,fake-ip",
			"DOMAIN-SUFFIX,xn--ngstr-lra8j.com,fake-ip", "GEOSITE,google,fake-ip", "GEOSITE,private,real-ip",
			"GEOSITE,cn,real-ip", "DOMAIN-SUFFIX,lan,real-ip", "DOMAIN-SUFFIX,local,real-ip",
			"DOMAIN-SUFFIX,localdomain,real-ip", "DOMAIN-SUFFIX,msftconnecttest.com,real-ip",
			"DOMAIN-SUFFIX,msftncsi.com,real-ip", "DOMAIN-WILDCARD,time.*.com,real-ip",
			"DOMAIN-WILDCARD,ntp.*.com,real-ip", "DOMAIN-SUFFIX,pool.ntp.org,real-ip",
			"DOMAIN-WILDCARD,*.stun.*.*,real-ip", "DOMAIN-WILDCARD,*.stun.*.*.*,real-ip",
			"DOMAIN,localhost.ptlogin2.qq.com,real-ip", "MATCH,fake-ip",
		},
		"default-nameserver":      []any{"223.5.5.5", "119.29.29.29", "system"},
		"proxy-server-nameserver": []any{"system"},
		"direct-nameserver":       []any{"https://223.5.5.5/dns-query", "https://doh.pub/dns-query"},
		"nameserver":              []any{"https://223.5.5.5/dns-query", "https://doh.pub/dns-query"},
		"fallback":                []any{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"},
		"fallback-filter": catalog.Config{
			"geoip": true, "geoip-code": "CN", "ipcidr": []any{"240.0.0.0/4", "0.0.0.0/32", "203.208.32.0/19"},
			"domain": []any{"+.google.com", "+.google.cn", "+.g.cn", "+.googleapis.com", "+.googleapis.cn", "+.xn--ngstr-lra8j.com", "+.gvt1.com"},
		},
	}
}

var domainChars = regexp.MustCompile(`^[a-z0-9.-]+$`)
var dottedIP = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){3}$`)

func proxyHosts(p catalog.Config) []string {
	hosts := []string{}
	add := func(raw any) {
		s, ok := raw.(string)
		if !ok {
			return
		}
		h := strings.ToLower(strings.TrimSpace(s))
		if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			h = h[1 : len(h)-1]
		}
		h = strings.TrimSuffix(h, ".")
		if !strings.Contains(h, ".") || net.ParseIP(h) != nil || !domainChars.MatchString(h) {
			return
		}
		// Dart's IPv4 parser accepts leading zeroes, unlike net.ParseIP.
		if dottedIP.MatchString(h) {
			if mtu(strings.Split(h, ".")[0]) <= 255 && mtu(strings.Split(h, ".")[1]) <= 255 &&
				mtu(strings.Split(h, ".")[2]) <= 255 && mtu(strings.Split(h, ".")[3]) <= 255 {
				return
			}
		}
		for _, suffix := range []string{".local", ".lan", ".localdomain", ".home.arpa"} {
			if strings.HasSuffix(h, suffix) {
				return
			}
		}
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	add(p["server"])
	for _, peer := range listOf(p["peers"]) {
		add(asMap(peer)["server"])
	}
	return hosts
}

func uriComponent(s string) string {
	var out strings.Builder
	const digits = "0123456789ABCDEF"
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.!~*'()", rune(c)) {
			out.WriteByte(c)
		} else {
			out.WriteByte('%')
			out.WriteByte(digits[c>>4])
			out.WriteByte(digits[c&15])
		}
	}
	return out.String()
}

func injectChainedDNS(config catalog.Config, proxies, groups []any) {
	dns := asMap(config["dns"])
	if dns == nil || dns["enable"] == false {
		return
	}
	targets := map[string]bool{}
	for _, list := range [][]any{proxies, groups} {
		for _, raw := range list {
			if name, ok := asMap(raw)["name"].(string); ok && name != "" {
				targets[name] = true
			}
		}
	}
	direct := map[string]bool{}
	for _, raw := range proxies {
		p := asMap(raw)
		d, _ := p["dialer-proxy"].(string)
		d = strings.TrimSpace(d)
		if d == "" || d == "DIRECT" || !targets[d] {
			for _, h := range proxyHosts(p) {
				direct[h] = true
			}
		}
	}
	chained := map[string][]string{}
	for _, raw := range proxies {
		p := asMap(raw)
		d, _ := p["dialer-proxy"].(string)
		d = strings.TrimSpace(d)
		if d == "" || policy.Builtin(d) || !targets[d] || d == p["name"] || strings.ContainsAny(d, "&=\r\n") {
			continue
		}
		for _, h := range proxyHosts(p) {
			if !direct[h] && !slices.Contains(chained[h], d) {
				chained[h] = append(chained[h], d)
			}
		}
	}
	if len(chained) == 0 {
		return
	}
	policyMap := copyMap(asMap(dns["proxy-server-nameserver-policy"]))
	existing := map[string]bool{}
	for key := range policyMap {
		existing[strings.ToLower(strings.TrimSpace(key))] = true
	}
	added := false
	for h, dialers := range chained {
		if existing[h] {
			continue
		}
		servers := []any{}
		for _, d := range dialers[:min(len(dialers), 3)] {
			servers = append(servers, "https://1.1.1.1/dns-query#"+uriComponent(d))
		}
		servers = append(servers, "https://8.8.8.8/dns-query#"+uriComponent(dialers[0]))
		policyMap[h] = servers
		added = true
	}
	if !added {
		return
	}
	dns = copyMap(dns)
	if len(listOf(dns["proxy-server-nameserver"])) == 0 {
		dns["proxy-server-nameserver"] = []any{"system"}
	}
	dns["proxy-server-nameserver-policy"] = policyMap
	config["dns"] = dns
}

var publicPlainUDPDNS = map[string]string{
	"1.1.1.1": "https://1.1.1.1/dns-query",
	"1.0.0.1": "https://1.0.0.1/dns-query",
	"8.8.8.8": "https://8.8.8.8/dns-query",
	"8.8.4.4": "https://8.8.4.4/dns-query",
	"9.9.9.9": "https://9.9.9.9/dns-query",
}

func appendDoHForPlainUDP(servers []any) ([]any, bool) {
	if len(servers) == 0 {
		return servers, false
	}
	var additions []any
	for _, raw := range servers {
		s, ok := raw.(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(s)
		lower := strings.ToLower(trimmed)
		// Already has a TCP/DoH/DoT/DoQ resolver: leave the list untouched.
		if strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "tls://") ||
			strings.HasPrefix(lower, "tcp://") ||
			strings.HasPrefix(lower, "quic://") ||
			strings.HasPrefix(lower, "h3://") {
			return servers, false
		}
		if strings.Contains(trimmed, "#") {
			continue
		}
		host := strings.TrimPrefix(lower, "udp://")
		host = strings.TrimSuffix(host, ":53")
		if doh, ok := publicPlainUDPDNS[host]; ok && !slices.Contains(additions, any(doh)) {
			additions = append(additions, doh)
		}
	}
	if len(additions) == 0 {
		return servers, false
	}
	out := make([]any, 0, len(servers)+len(additions))
	out = append(out, servers...)
	out = append(out, additions...)
	return out, true
}

// hardenRespectRulesDNS protects subscriptions whose `dns:` sets
// `respect-rules: true` and uses only plain UDP:53 public resolvers (1.1.1.1 /
// 8.8.8.8) in `fallback` or `nameserver-policy`. Many relay/SS2022 nodes drop
// raw UDP:53 while TCP:443 works; racing the matching IP-DoH endpoint prevents
// total `dns resolve failed: couldn't find ip` failures without removing the
// subscription's original resolvers.
func hardenRespectRulesDNS(config catalog.Config) {
	dns := asMap(config["dns"])
	if dns == nil || dns["enable"] == false || dns["respect-rules"] != true {
		return
	}
	changed := false
	nextDNS := copyMap(dns)

	if fb := listOf(dns["fallback"]); len(fb) > 0 {
		if updated, ok := appendDoHForPlainUDP(fb); ok {
			nextDNS["fallback"] = updated
			changed = true
		}
	}

	if np := asMap(dns["nameserver-policy"]); len(np) > 0 {
		nextPolicy := copyMap(np)
		policyChanged := false
		for k, v := range np {
			switch typed := v.(type) {
			case string:
				if updated, ok := appendDoHForPlainUDP([]any{typed}); ok {
					nextPolicy[k] = updated
					policyChanged = true
				}
			case []any:
				if updated, ok := appendDoHForPlainUDP(typed); ok {
					nextPolicy[k] = updated
					policyChanged = true
				}
			}
		}
		if policyChanged {
			nextDNS["nameserver-policy"] = nextPolicy
			changed = true
		}
	}

	if changed {
		config["dns"] = nextDNS
	}
}
