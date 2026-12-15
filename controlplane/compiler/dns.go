package compiler

import (
	"net"
	"regexp"
	"slices"
	"sort"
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

func dnsPolicyMatchesHost(policyMap catalog.Config, host string) bool {
	for rawKey := range policyMap {
		for _, part := range strings.Split(rawKey, ",") {
			pat := strings.ToLower(strings.TrimSpace(part))
			if pat == "" {
				continue
			}
			switch {
			case pat == host:
				return true
			case strings.HasPrefix(pat, "+."):
				suffix := pat[2:]
				if host == suffix || strings.HasSuffix(host, "."+suffix) {
					return true
				}
			case strings.HasPrefix(pat, "*."):
				suffix := pat[1:] // ".example.com"
				if strings.HasSuffix(host, suffix) && !strings.Contains(host[:len(host)-len(suffix)], ".") {
					return true
				}
			case strings.HasPrefix(pat, "."):
				if strings.HasSuffix(host, pat) {
					return true
				}
			}
		}
	}
	return false
}

// injectChainedDNS adds proxy-server-nameserver-policy bootstrap entries ONLY
// for nodes explicitly chained by the user (embedded x-front-proxy or
// UserPatch["dialer-proxy"]). Airport-native dialer-proxy nodes are never
// scanned or mutated. If the active dns section lacks proxy-server-nameserver,
// the original dns section is preserved untouched and a ChainedDNSConflict
// warning is emitted instead of silently writing "system".
func (g *generation) injectChainedDNS(proxies, groups []any, userChained map[string]bool) {
	if len(userChained) == 0 {
		return
	}
	dns := asMap(g.config["dns"])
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
	chainedNodes := map[string][]string{}
	for _, raw := range proxies {
		p := asMap(raw)
		name, _ := p["name"].(string)
		if !userChained[name] {
			continue
		}
		d, _ := p["dialer-proxy"].(string)
		d = strings.TrimSpace(d)
		if d == "" || policy.Builtin(d) || !targets[d] || d == name || strings.ContainsAny(d, "&=\r\n") {
			continue
		}
		for _, h := range proxyHosts(p) {
			if direct[h] {
				continue
			}
			if !slices.Contains(chained[h], d) {
				chained[h] = append(chained[h], d)
			}
			if !slices.Contains(chainedNodes[h], name) {
				chainedNodes[h] = append(chainedNodes[h], name)
			}
		}
	}
	if len(chained) == 0 {
		return
	}
	policyMap := copyMap(asMap(dns["proxy-server-nameserver-policy"]))
	hosts := make([]string, 0, len(chained))
	for h := range chained {
		if !dnsPolicyMatchesHost(policyMap, h) {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return
	}
	sort.Strings(hosts)

	if len(listOf(dns["proxy-server-nameserver"])) == 0 {
		affectedNodes := []string{}
		for _, h := range hosts {
			for _, n := range chainedNodes[h] {
				if !slices.Contains(affectedNodes, n) {
					affectedNodes = append(affectedNodes, n)
				}
			}
		}
		g.warn(
			managedLayerName,
			"ChainedDNSConflict: 订阅自带 DNS 未配置 proxy-server-nameserver，无法安全为链式前置代理节点（%s）的域名（%s）注入 proxy-server-nameserver-policy；已保留原 DNS 配置，请在 DNS 设置中开启覆写或补充 proxy-server-nameserver",
			strings.Join(affectedNodes, "、"),
			strings.Join(hosts, "、"),
		)
		return
	}

	for _, h := range hosts {
		dialers := chained[h]
		servers := []any{}
		for _, d := range dialers[:min(len(dialers), 3)] {
			servers = append(servers, "https://1.1.1.1/dns-query#"+uriComponent(d))
		}
		servers = append(servers, "https://8.8.8.8/dns-query#"+uriComponent(dialers[0]))
		policyMap[h] = servers
	}
	dns = copyMap(dns)
	dns["proxy-server-nameserver-policy"] = policyMap
	g.config["dns"] = dns
}
