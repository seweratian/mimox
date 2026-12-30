//go:build mimox_openwrt

package main

import "flag"

func init() {
	advancedGatewayFlags = func(flags *flag.FlagSet, g *gatewayFlags) {
		flags.StringVar(&g.bypassClients, "gateway-bypass-clients", "", "comma-separated source CIDRs bypassing TCP and DNS capture")
		flags.StringVar(&g.bypassMAC, "gateway-bypass-mac", "", "comma-separated client MAC addresses to bypass")
		flags.StringVar(&g.onlyMAC, "gateway-only-mac", "", "limit capture to these client MAC addresses")
		flags.StringVar(&g.onlyTCP, "gateway-only-tcp", "", "limit forwarded TCP capture to these destination ports")
		flags.StringVar(&g.bypassTCP, "gateway-bypass-tcp", "", "exclude these forwarded destination TCP ports")
		flags.StringVar(&g.pins, "gateway-pins", "", "approved DNS host and dedicated address pairs")
		flags.StringVar(&g.matchers, "gateway-matchers", "", "domain pin filters")
		flags.StringVar(&g.interfaces, "gateway-interfaces", "", "netifd logical interface names")
		flags.StringVar(&g.processes, "gateway-processes", "", "router socket creator names")
		flags.BoolVar(&g.native, "gateway-native", false, "enable TCX socket delivery")
		flags.BoolVar(&g.flow, "gateway-flow", false, "enable profile opt-in netifd TCX flow scheduling")
		flags.BoolVar(&g.tun, "gateway-tun", false, "capture LAN TCP and UDP with mihomo TUN")
		flags.IntVar(&g.mtu, "gateway-mtu", 1500, "TUN MTU")
		flags.StringVar(&g.stack, "gateway-stack", "system", "TUN stack")
		flags.IntVar(&g.tproxyPort, "gateway-tproxy-port", 0, "UDP transparent listener")
		flags.BoolVar(&g.tproxyTCP, "gateway-tproxy-tcp", false, "also use TPROXY for forwarded TCP")
		flags.StringVar(&g.onlyUDP, "gateway-only-udp", "", "limit captured UDP ports")
		flags.StringVar(&g.bypassUDP, "gateway-bypass-udp", "", "exclude UDP ports")
	}
}
