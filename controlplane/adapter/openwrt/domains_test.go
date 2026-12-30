package openwrt

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/netip"
	"testing"
)

func TestDNSFilterScope(t *testing.T) {
	s := GatewaySpec{Flow: true, IPv4: true, IPv6: true, DomainPins: []string{"edge.lab.test=198.51.100.2", "other.lab.test=198.51.100.2", "ads.lab.test=198.51.100.3", "lab.test=2001:db8::5", "notlab.test=198.51.100.5", "another.example=198.51.100.7"}, DomainRules: []string{"!keyword:ads", "suffix:lab.test", "exact:another.example"}}
	if err := validateDomains(s); err != nil {
		t.Fatal(err)
	}
	got := resolvePins(t.Context(), s, func(context.Context, string, netip.Addr) int64 { return 10 })
	if got != [128]int64{3: 10, 5: 10} {
		t.Fatal(got)
	}
	for _, bad := range []string{"a.test=127.0.0.1", "a.test=198.18.0.1", "a.test=::1", "127.0.0.1=1.1.1.1", "a.test=10.1.2.3", "a.test=fe80::1%lan", "a.test=1.1.1.1;"} {
		s.DomainPins = []string{bad}
		if validateDomains(s) == nil {
			t.Fatal(bad)
		}
	}
}

func TestPinRequiresExactAnswer(t *testing.T) {
	for _, addr := range []string{"198.51.100.3", "2001:db8::3"} {
		ip := netip.MustParseAddr(addr)
		q := pinQuestion("edge.lab.test", ip)
		data := append([]byte{}, q...)
		data[2] = 129
		data[7] = 1
		data = append(data, 192, 12)
		data = append(data, q[len(q)-4:]...)
		data = append(data, 0, 0, 0, 36, 0, byte(len(ip.AsSlice())))
		data = append(data, ip.AsSlice()...)
		if pinTTL(data, q, ip) != 36 {
			t.Fatal(addr)
		}
		for i := range data {
			if pinTTL(data[:i], q, ip) != 0 {
				t.Fatal("truncated", i)
			}
		}
		for _, i := range []int{0, 7, 12, len(data) - 1} {
			data[i]++
			if pinTTL(data, q, ip) != 0 {
				t.Fatal("ambiguous", i)
			}
			data[i]--
		}
		binary.BigEndian.PutUint32(data[len(q)+6:], 0)
		if pinTTL(data, q, ip) != 0 {
			t.Fatal("zero TTL")
		}
	}
}

func TestWildcardAliasAndAddressSet(t *testing.T) {
	ip := netip.MustParseAddr("198.51.100.3")
	spec := GatewaySpec{Flow: true, IPv4: true, DomainPins: []string{"a.lab.test=198.51.100.3", "lab.test=198.51.100.4", "deny.lab.test=198.51.100.5"}, DomainRules: []string{"wildcard:*.lab.test", "!keyword:deny"}}
	if validateDomains(spec) != nil || permittedPins(spec) != [128]bool{true} {
		t.Fatal("wildcard or exclusions")
	}
	q := pinQuestion("a.lab.test", ip)
	data := append([]byte{}, q...)
	data[2] = 129
	data[7] = 3
	alias := len(data) + 12
	data = append(data, 192, 12, 0, 5, 0, 1, 0, 0, 0, 17, 0, 7, 4, 'e', 'd', 'g', 'e', 192, 14)
	for _, n := range []byte{4, 3} {
		data = append(data, 192, byte(alias), 0, 1, 0, 1, 0, 0, 0, 35, 0, 4, 198, 51, 100, n)
	}
	if pinTTL(data, q, ip) != 17 || pinTTL(data, q, ip, "!exact:edge.lab.test") != 0 || pinTTL(data, q, netip.MustParseAddr("198.51.100.6")) != 0 {
		t.Fatal("alias scope or TTL")
	}
	for n := range data {
		if pinTTL(data[:n], q, ip) != 0 {
			t.Fatal(n)
		}
	}
	back := append([]byte{}, data[:len(q)]...)
	for _, n := range []byte{4, 3} {
		back = append(back, 4, 'e', 'd', 'g', 'e', 192, 14, 0, 1, 0, 1, 0, 0, 0, 35, 0, 4, 198, 51, 100, n)
	}
	back = append(back, data[len(q):alias+7]...)
	if pinTTL(back, q, ip) != 17 || pinTTL(back, q, ip, "!glob:e?g*.lab.test") != 0 {
		t.Fatal("unordered response")
	}
	back[len(q)+1] = 'x'
	if pinTTL(back, q, ip) != 0 {
		t.Fatal("multiple owners")
	}
	spec.DomainRules = []string{"glob:*.la?.test", "!glob:d*y.lab.test"}
	if validateDomains(spec) != nil || permittedPins(spec) != [128]bool{true} || matchesDomain("a.b.lab.test", spec.DomainRules[0]) {
		t.Fatal("label scope")
	}
	data[alias+6] = byte(alias)
	if pinTTL(data, q, ip) != 0 {
		t.Fatal("compression loop")
	}
}

func TestRecursiveLabelScope(t *testing.T) {
	for host, want := range map[string]bool{"edge-12.lab.test": true, "edge-xy.a.b.lab.test": true, "edge-xy.lab.test.evil": false, "edge-x.lab.test": false, "a.edge-xy.lab.test": false} {
		if matchesDomain(host, "tree:edge-??.**.lab.test") != want {
			t.Fatal(host)
		}
	}
	spec := GatewaySpec{Flow: true, IPv4: true, DomainPins: []string{"a.b.lab.test=198.51.100.3", "deny.a.lab.test=198.51.100.4"}, DomainRules: []string{"tree:**.lab.test", "!tree:deny.**.lab.test"}}
	if validateDomains(spec) != nil || permittedPins(spec) != [128]bool{true} {
		t.Fatal("recursive exclusion")
	}
	if matchesDomain("a.b.lab.test", "glob:**.lab.test") {
		t.Fatal("legacy glob expanded")
	}
}

func TestExtendedPins(t *testing.T) {
	s := GatewaySpec{Flow: true, IPv4: true, DomainRules: []string{"tree:**.lab.test", "!exact:h0.lab.test"}}
	for i := 0; i < 128; i++ {
		s.DomainPins = append(s.DomainPins, fmt.Sprintf("h%d.lab.test=198.51.100.%d", i, i+1))
	}
	if validateDomains(s) != nil || s.protocol() != 7 {
		t.Fatal("expanded scope")
	}
	a := permittedPins(s)
	if a[0] || !a[32] || !a[127] {
		t.Fatal("pin index alias")
	}
	s.DomainPins = append(s.DomainPins, s.DomainPins[0])
	if validateDomains(s) == nil {
		t.Fatal("overflow")
	}
}
