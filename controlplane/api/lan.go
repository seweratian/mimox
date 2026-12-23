package api

import (
	"cmp"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// LANInterface is one address of an interface that is up and can broadcast.
// Wi-Fi, hotspots and Ethernet can; loopback, a TUN and the mobile-data
// interfaces of phone modems, whatever a vendor names them, cannot.
type LANInterface struct {
	Name string
	Addr netip.Addr
}

// HostInterfaces lists this machine's. The Android library replaces it
// before anything runs.
var HostInterfaces = func() []LANInterface {
	var out []LANInterface
	interfaces, _ := net.Interfaces()
	for _, i := range interfaces {
		if i.Flags&(net.FlagUp|net.FlagBroadcast|net.FlagPointToPoint) != net.FlagUp|net.FlagBroadcast {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if prefix, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, LANInterface{i.Name, prefix.Addr()})
			}
		}
	}
	return out
}

// lanAddresses lists the private IPv4 addresses LAN sharing may listen on,
// best first, and the one it takes by itself: empty when only a virtual
// adapter, or nothing, is left.
func lanAddresses() (all []string, auto string) {
	return orderLAN(HostInterfaces(), routedAddress())
}

// lanListenAddress is where sharing listens: the chosen address, else the
// automatic one. Empty, when this network has neither, connects without
// sharing instead of failing the whole connection.
func lanListenAddress(chosen string) string {
	all, auto := lanAddresses()
	if chosen == "" {
		return auto
	}
	// An unreadable list proves nothing about the chosen address.
	if len(all) == 0 || slices.Contains(all, chosen) {
		return chosen
	}
	return ""
}

// routedAddress is the local address the default route uses. Connecting a
// UDP socket sends nothing.
func routedAddress() netip.Addr {
	conn, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	local, _ := netip.ParseAddrPort(conn.LocalAddr().String())
	return local.Addr()
}

const (
	lanRouter = iota // a router's LAN bridge, whatever its uplink is
	lanRouted
	lanOther
	lanVirtual // other systems on this machine, not other devices
)

func orderLAN(interfaces []LANInterface, routed netip.Addr) (all []string, auto string) {
	rank := map[netip.Addr]int{}
	for _, i := range interfaces {
		if !i.Addr.Is4() || !i.Addr.IsPrivate() || cellular(i.Name) {
			continue
		}
		r := lanOther
		switch {
		case i.Name == "br-lan":
			r = lanRouter
		case virtualAdapter(i.Name):
			r = lanVirtual
		case i.Addr == routed:
			r = lanRouted
		}
		if old, ok := rank[i.Addr]; !ok || r < old {
			rank[i.Addr] = r
		}
	}
	addrs := make([]netip.Addr, 0, len(rank))
	for addr := range rank {
		addrs = append(addrs, addr)
	}
	slices.SortFunc(addrs, func(a, b netip.Addr) int {
		return cmp.Or(cmp.Compare(rank[a], rank[b]), a.Compare(b))
	})
	all = make([]string, len(addrs))
	for i, addr := range addrs {
		all[i] = addr.String()
	}
	if len(addrs) > 0 && rank[addrs[0]] != lanVirtual {
		auto = all[0]
	}
	return all, auto
}

// cellular names a mobile-data interface that broadcasts all the same, as a
// USB modem may: its private address belongs to the carrier's network, so it
// is never offered.
func cellular(name string) bool {
	return hasAnyPrefix(name, "rmnet", "ccmni", "seth", "pdp", "wwan", "v4-rmnet", "v4-ccmni")
}

func virtualAdapter(name string) bool {
	name = strings.ToLower(name)
	return hasAnyPrefix(name, "vethernet", "vmware", "virtualbox", "vmnet", "vboxnet", "virbr", "docker", "br-", "veth",
		"tailscale", "zerotier", "zt", "wg", "tun", "tap")
}

func hasAnyPrefix(name string, prefixes ...string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}
