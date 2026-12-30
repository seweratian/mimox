package openwrt

import (
	"strings"
	"testing"
)

func TestClientFilterBoundaries(t *testing.T) {
	base := testSpec()
	spec := base
	spec.BypassClients = []string{"192.168.1.50/32", "fd00:1::30/128"}
	spec.BypassMAC = []string{"02-00-00-00-00-0A", "02:00:00:00:00:0a"}
	spec.OnlyMAC = []string{"02:00:00:00:00:0b"}
	spec.OnlyTCP = []int{443, 80, 443}
	spec.BypassTCP = []int{22}
	s, err := spec.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	rules := render(s)
	last := -1
	for _, expr := range []string{"ip saddr 192.168.1.50/32 return", "ip6 saddr fd00:1::30/128 return", "ether saddr { 02:00:00:00:00:0a } return", "ether saddr != { 02:00:00:00:00:0b } return", "dport 53 redirect", "tcp dport { 22 } return", "tcp dport != { 80, 443 } return", "redirect to :7892", "chain output"} {
		at := strings.Index(rules, expr)
		if at <= last {
			t.Fatalf("missing or misplaced %q: %s", expr, rules)
		}
		last = at
	}
	if strings.Contains(rules[last:], "ether saddr") || strings.Contains(rules[last:], "tcp dport !=") {
		t.Fatal("forwarded filters in output")
	}
	if s.digest() == base.digest() {
		t.Fatal("unchanged digest")
	}
	for _, invalid := range []func(*GatewaySpec){
		func(s *GatewaySpec) { s.BypassTCP = []int{65536} },
		func(s *GatewaySpec) { s.OnlyTCP = []int{-1} },
		func(s *GatewaySpec) { s.OnlyMAC = []string{"ff:ff:ff:ff:ff:ff"} },
		func(s *GatewaySpec) { s.BypassMAC = []string{"invalid"} },
		func(s *GatewaySpec) { s.BypassClients = []string{"not a subnet"} },
	} {
		bad := base
		invalid(&bad)
		if _, err := bad.Normalize(); err == nil {
			t.Fatal("accepted invalid filter")
		}
	}
}
