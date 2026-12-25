package api

import (
	"net/netip"
	"slices"
	"testing"
)

func TestOrderLAN(t *testing.T) {
	at := func(name, addr string) LANInterface { return LANInterface{name, netip.MustParseAddr(addr)} }
	for _, tc := range []struct {
		name   string
		in     []LANInterface
		routed string
		all    []string
		auto   string
	}{
		{"the routed adapter comes before virtual and other ones", []LANInterface{
			at("vEthernet (WSL)", "172.20.0.1"), at("以太网", "192.168.9.2"), at("WLAN", "192.168.31.5"),
		}, "192.168.31.5", []string{"192.168.31.5", "192.168.9.2", "172.20.0.1"}, "192.168.31.5"},
		{"a TUN holds the default route", []LANInterface{
			at("VMware Network Adapter VMnet8", "192.168.1.1"), at("WLAN", "192.168.31.5"),
		}, "198.18.0.1", []string{"192.168.31.5", "192.168.1.1"}, "192.168.31.5"},
		{"a router shares its LAN, not its uplink", []LANInterface{
			at("eth1", "192.168.0.7"), at("br-lan", "192.168.1.1"), at("docker0", "172.17.0.1"),
		}, "192.168.0.7", []string{"192.168.1.1", "192.168.0.7", "172.17.0.1"}, "192.168.1.1"},
		{"virtual adapters are offered but never taken", []LANInterface{at("docker0", "172.17.0.1")}, "8.8.8.8", []string{"172.17.0.1"}, ""},
		{"a phone on mobile data shares its hotspot", []LANInterface{
			at("seth_lte0", "10.20.30.40"), at("wlan1", "192.168.43.1"),
		}, "10.20.30.40", []string{"192.168.43.1"}, "192.168.43.1"},
		{"mobile data and public addresses are not offered", []LANInterface{
			at("rmnet_data0", "10.20.30.40"), at("eth0", "203.0.113.5"), at("eth0", "fd00::1"),
		}, "10.20.30.40", []string{}, ""},
	} {
		all, auto := orderLAN(tc.in, netip.MustParseAddr(tc.routed))
		if !slices.Equal(all, tc.all) || auto != tc.auto {
			t.Errorf("%s: got %v, %q", tc.name, all, auto)
		}
	}
}
