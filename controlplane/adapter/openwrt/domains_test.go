package openwrt

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestDNSFilterScope(t *testing.T) {
	s := GatewaySpec{Flow: true, IPv4: true, IPv6: true, DomainPins: []string{"edge.lab.test=198.51.100.2", "other.lab.test=198.51.100.2", "ads.lab.test=198.51.100.3", "lab.test=2001:db8::5", "notlab.test=198.51.100.5", "another.example=198.51.100.7"}, DomainRules: []string{"!keyword:ads", "suffix:lab.test", "exact:another.example"}}
	if err := validateDomains(s); err != nil {
		t.Fatal(err)
	}
	got := resolvePins(t.Context(), s, func(context.Context, string, netip.Addr) int64 { return 10 })
	if got != [32]int64{3: 10, 5: 10} {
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
