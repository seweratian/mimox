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
			if integer(strings.Split(h, ".")[0]) <= 255 && integer(strings.Split(h, ".")[1]) <= 255 &&
				integer(strings.Split(h, ".")[2]) <= 255 && integer(strings.Split(h, ".")[3]) <= 255 {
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

// classifyDNSPolicy performs intentionally limited matching against existing
// proxy-server-nameserver-policy keys (exact domain and simple +. / *. / .
// suffixes). It never attempts to parse Mihomo geosite, rule-set, regexp, or
// arbitrary wildcards: when any opaque key exists and coverage cannot be
// confirmed, it returns those opaque keys so the caller preserves the existing
// DNS policy and warns instead of overwriting or shadowing it.
func classifyDNSPolicy(policyMap catalog.Config, host string) (covered bool, opaqueKeys []string) {
	seenOpaque := map[string]bool{}
	for rawKey := range policyMap {
		for _, part := range strings.Split(rawKey, ",") {
			pat := strings.ToLower(strings.TrimSpace(part))
			if pat == "" {
				continue
			}
			// Opaque Mihomo matcher (geosite:, rule-set:, regexp:, etc.)
			if strings.Contains(pat, ":") {
				if !seenOpaque[pat] {
					seenOpaque[pat] = true
					opaqueKeys = append(opaqueKeys, pat)
				}
				continue
			}
			switch {
			case pat == host:
				return true, nil
			case strings.HasPrefix(pat, "+.") && !strings.ContainsAny(pat[2:], "*?+"):
				suffix := pat[2:]
				if host == suffix || strings.HasSuffix(host, "."+suffix) {
					return true, nil
				}
			case strings.HasPrefix(pat, "*.") && !strings.ContainsAny(pat[2:], "*?+"):
				suffix := pat[1:] // ".example.com"
				if strings.HasSuffix(host, suffix) && !strings.Contains(host[:len(host)-len(suffix)], ".") {
					return true, nil
				}
			case strings.HasPrefix(pat, ".") && !strings.ContainsAny(pat[1:], "*?+"):
				if strings.HasSuffix(host, pat) {
					return true, nil
				}
			case strings.ContainsAny(pat, "*?+"):
				if !seenOpaque[pat] {
					seenOpaque[pat] = true
					opaqueKeys = append(opaqueKeys, pat)
				}
			}
		}
	}
	sort.Strings(opaqueKeys)
	return false, opaqueKeys
}

// injectChainedDNS runs once against the final post-override configuration
// (g.config) and adds proxy-server-nameserver-policy bootstrap entries ONLY for
// user-chained nodes (embedded x-front-proxy, UserPatch["dialer-proxy"], or
// user-created own nodes with dialer-proxy). Airport-native dialer-proxy nodes
// are never scanned or mutated. User explicit DNS overrides take highest
// priority and are never mutated; opaque policy keys or missing
// proxy-server-nameserver preserve the original dns section and emit an
// explicit ChainedDNSConflict warning.
func (g *generation) injectChainedDNS(dnsOverridden bool) {
	if len(g.userChained) == 0 {
		return
	}
	dns := asMap(g.config["dns"])
	if dns == nil || dns["enable"] == false {
		return
	}
	proxies := listOf(g.config["proxies"])
	groups := listOf(g.config["proxy-groups"])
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
		if !g.userChained[name] {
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
	var opaqueHosts []string
	var opaqueKeys []string
	for h := range chained {
		covered, opaque := classifyDNSPolicy(policyMap, h)
		if covered {
			continue
		}
		if len(opaque) > 0 {
			opaqueHosts = append(opaqueHosts, h)
			for _, k := range opaque {
				if !slices.Contains(opaqueKeys, k) {
					opaqueKeys = append(opaqueKeys, k)
				}
			}
			continue
		}
		hosts = append(hosts, h)
	}
	sort.Strings(opaqueHosts)
	sort.Strings(opaqueKeys)
	sort.Strings(hosts)

	if len(opaqueHosts) > 0 {
		affectedNodes := collectNodeNames(opaqueHosts, chainedNodes)
		g.warn(
			managedLayerName,
			"ChainedDNSConflict: 现有 proxy-server-nameserver-policy 包含无法静态判定覆盖范围的规则（%s），为避免覆盖原有策略，已跳过为链式节点（%s）的域名（%s）自动注入引导解析",
			strings.Join(opaqueKeys, "、"),
			strings.Join(affectedNodes, "、"),
			strings.Join(opaqueHosts, "、"),
		)
	}
	if len(hosts) == 0 {
		return
	}
	if dnsOverridden {
		affectedNodes := collectNodeNames(hosts, chainedNodes)
		g.warn(
			managedLayerName,
			"ChainedDNSConflict: 用户覆写已显式修改 DNS 配置（优先保留用户覆写），未自动为链式节点（%s）的域名（%s）追加 proxy-server-nameserver-policy",
			strings.Join(affectedNodes, "、"),
			strings.Join(hosts, "、"),
		)
		return
	}
	if len(listOf(dns["proxy-server-nameserver"])) == 0 {
		affectedNodes := collectNodeNames(hosts, chainedNodes)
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

func collectNodeNames(hosts []string, chainedNodes map[string][]string) []string {
	out := []string{}
	for _, h := range hosts {
		for _, n := range chainedNodes[h] {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}
