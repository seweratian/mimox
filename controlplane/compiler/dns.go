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

// DNSPreset is a ready-made dns section.
type DNSPreset struct {
	ID     string         `json:"id"`
	Config catalog.Config `json:"config"`
}

// DNSPresets lists the ready-made dns sections; the first is the default,
// which runs when the user has set none.
func DNSPresets(ipv6 bool) []DNSPreset {
	china := []any{"https://223.5.5.5/dns-query", "https://doh.pub/dns-query"}
	overseas := []any{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"}

	// The system resolves the proxy servers, so a flipped router or a network
	// abroad never depends on mainland DoH; domestic names keep it, which
	// keeps their CDNs near.
	system := fakeIPDNS(ipv6)
	system["default-nameserver"] = []any{"223.5.5.5", "119.29.29.29", "system"}
	system["proxy-server-nameserver"] = []any{"system"}
	system["direct-nameserver"], system["nameserver"] = china, china
	system["fallback"], system["fallback-filter"] = overseas, fallbackFilter()

	// For providers that hijack plain DNS.
	cn := fakeIPDNS(ipv6)
	cn["default-nameserver"] = []any{"223.5.5.5", "119.29.29.29"}
	cn["proxy-server-nameserver"], cn["direct-nameserver"], cn["nameserver"] = china, china, china
	cn["fallback"], cn["fallback-filter"] = overseas, fallbackFilter()

	// For networks that reach these servers directly.
	abroad := fakeIPDNS(ipv6)
	abroad["default-nameserver"] = []any{"1.1.1.1", "8.8.8.8"}
	abroad["proxy-server-nameserver"], abroad["direct-nameserver"], abroad["nameserver"] = overseas, overseas, overseas

	return []DNSPreset{{"system", system}, {"cnDoh", cn}, {"overseasDoh", abroad}}
}

func defaultDNS(ipv6 bool) catalog.Config { return DNSPresets(ipv6)[0].Config }

// fakeIPDNS keeps Google and overseas names on fake IPs, clear of poisoned
// answers, and gives real IPs to LAN and mainland names, so domestic apps
// never cache a fake one.
func fakeIPDNS(ipv6 bool) catalog.Config {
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
	}
}

func fallbackFilter() catalog.Config {
	return catalog.Config{
		"geoip": true, "geoip-code": "CN", "ipcidr": []any{"240.0.0.0/4", "0.0.0.0/32", "203.208.32.0/19"},
		"domain": []any{"+.google.com", "+.google.cn", "+.g.cn", "+.googleapis.com", "+.googleapis.cn", "+.xn--ngstr-lra8j.com", "+.gvt1.com"},
	}
}

var domainChars = regexp.MustCompile(`^[a-z0-9.-]+$`)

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
