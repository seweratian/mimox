package compiler

import (
	"regexp"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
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
