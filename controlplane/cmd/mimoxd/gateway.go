package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/adapter/capture"
	"github.com/seweratian/mimox/controlplane/adapter/openwrt"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

const gatewayMode = "openwrt-gateway"

// gatewayFlags carry the structured router takeover intent. Each value is
// parsed and validated; none is passed on as text.
type gatewayFlags struct {
	lan, exclude, management                              string
	bypassClients, bypassMAC, onlyMAC, onlyTCP, bypassTCP string
	routerSelf, ipv4, ipv6                                bool
	interfaces, processes, pins, matchers                 string
	native, flow, tun, tproxyTCP                          bool
	onlyUDP, bypassUDP                                    string
	tproxyPort, mtu                                       int
	stack                                                 string
	redirectPort, dnsPort                                 int
	mark                                                  uint
	// remotePort is the remote control listener's port, kept direct like
	// the other management ports so a takeover never cuts the router off
	// from its remote clients; 0 when remote control is off.
	remotePort int
	// helper is the mimox-gateway socket; empty runs nft in this process.
	helper string
}

var advancedGatewayFlags func(*flag.FlagSet, *gatewayFlags)

func addGatewayFlags(flags *flag.FlagSet) *gatewayFlags {
	g := &gatewayFlags{}
	if advancedGatewayFlags != nil {
		advancedGatewayFlags(flags, g)
	}
	flags.StringVar(&g.lan, "gateway-lan", "", "comma-separated LAN source CIDRs to redirect")
	flags.StringVar(&g.exclude, "gateway-exclude", "", "comma-separated destination CIDRs that bypass the proxy")
	flags.StringVar(&g.management, "gateway-management-ports", "", "extra router management ports kept direct (22, 80 and 443 always are)")
	flags.BoolVar(&g.routerSelf, "gateway-router-self", false, "also redirect TCP the router itself originates")
	flags.BoolVar(&g.ipv4, "gateway-ipv4", true, "take over IPv4")
	flags.BoolVar(&g.ipv6, "gateway-ipv6", false, "take over IPv6")
	flags.IntVar(&g.redirectPort, "gateway-redirect-port", 7892, "engine TCP redirect inbound")
	flags.IntVar(&g.dnsPort, "gateway-dns-port", 0, "engine DNS inbound; 0 leaves LAN DNS alone")
	flags.UintVar(&g.mark, "gateway-mark", 0x162, "routing mark on the engine's own traffic (used with --gateway-router-self)")
	flags.StringVar(&g.helper, "gateway-helper", "", "mimox-gateway Unix socket; nft then runs in that root helper, not in mimoxd")
	return g
}

func (g *gatewayFlags) spec() (openwrt.GatewaySpec, error) {
	onlyUDP, err := ports(g.onlyUDP)
	if err != nil {
		return openwrt.GatewaySpec{}, err
	}
	bypassUDP, err := ports(g.bypassUDP)
	if err != nil {
		return openwrt.GatewaySpec{}, err
	}
	only, err := ports(g.onlyTCP)
	if err != nil {
		return openwrt.GatewaySpec{}, fmt.Errorf("only TCP: %w", err)
	}
	bypass, err := ports(g.bypassTCP)
	if err != nil {
		return openwrt.GatewaySpec{}, fmt.Errorf("bypass TCP: %w", err)
	}
	management, err := ports(g.management)
	if err != nil {
		return openwrt.GatewaySpec{}, err
	}
	if g.remotePort != 0 {
		management = append(management, g.remotePort)
	}
	if g.mark > 1<<31-1 {
		return openwrt.GatewaySpec{}, errors.New("gateway mark is too large")
	}
	return openwrt.GatewaySpec{
		RouterSelf: g.routerSelf, LanSubnets: list(g.lan), ExcludeSubnets: list(g.exclude),
		BypassClients: list(g.bypassClients), BypassMAC: list(g.bypassMAC), OnlyMAC: list(g.onlyMAC),
		DomainPins: list(g.pins), DomainRules: list(g.matchers), Native: g.native, Interfaces: list(g.interfaces), Processes: list(g.processes), Flow: g.flow, Tun: g.tun, TProxyPort: g.tproxyPort, TProxyTCP: g.tproxyTCP, OnlyUDP: onlyUDP, BypassUDP: bypassUDP, OnlyTCP: only, BypassTCP: bypass,
		ManagementPorts: management, IPv4: g.ipv4, IPv6: g.ipv6,
		DNSRedirect: g.dnsPort != 0, DNSPort: g.dnsPort, RedirectPort: g.redirectPort, RoutingMark: uint32(g.mark),
	}.Normalize()
}

func list(text string) []string {
	var out []string
	for _, item := range strings.Split(text, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func ports(text string) ([]int, error) {
	var out []int
	for _, item := range list(text) {
		port, err := strconv.Atoi(item)
		if err != nil {
			return nil, fmt.Errorf("port %q is not a number", item)
		}
		out = append(out, port)
	}
	return out, nil
}

// newCapture builds the capture adapter for mode. Gateway mode also answers
// the inbounds the engine opens, with the same ports and mark.
func newCapture(mode, dir string, flags *flag.FlagSet, g *gatewayFlags) (session.CaptureAdapter, *shared.Gateway, error) {
	if mode != gatewayMode {
		var stray []string
		flags.Visit(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, "gateway-") {
				stray = append(stray, "--"+f.Name)
			}
		})
		if len(stray) != 0 {
			return nil, nil, fmt.Errorf("%s need --capture-mode=%s", strings.Join(stray, ", "), gatewayMode)
		}
	}
	switch mode {
	case "auto":
		adapter, err := capture.New(dir)
		return adapter, nil, err
	case "none":
		adapter, err := capture.Unavailable(dir, "")
		return adapter, nil, err
	case gatewayMode:
		spec, err := g.spec()
		if err != nil {
			return nil, nil, fmt.Errorf("gateway: %w", err)
		}
		inbounds := engineGateway(spec)
		inbounds.MTU, inbounds.Stack = g.mtu, g.stack
		if spec.Tun {
			if err := inbounds.Validate(); err != nil {
				return nil, nil, err
			}
		}
		if g.helper != "" {
			adapter, err := openwrt.NewHelperClient(g.helper, spec)
			if err == nil && !spec.RouterSelf && (spec.Tun || spec.TProxyPort != 0) {
				inbounds.EngineSockets = adapter.EngineSockets
				if spec.Flow {
					inbounds.FlowUpdate = adapter.FlowUpdate
				}
			}
			return adapter, &inbounds, err
		}
		adapter, err := openwrt.New(dir, spec, openwrt.ExecRunner{})
		return adapter, &inbounds, err
	}
	return nil, nil, fmt.Errorf("unknown capture mode %q (auto, none or %s)", mode, gatewayMode)
}

// engineGateway is the engine side of spec. The mark only exempts the
// engine's own sockets from the router-self (output) chain, so a LAN-only
// gateway sets none and its engines need no CAP_NET_ADMIN.
func engineGateway(spec openwrt.GatewaySpec) shared.Gateway {
	g := shared.Gateway{RedirPort: spec.RedirectPort, DNSPort: spec.DNSPort, TProxyPort: spec.TProxyPort, Tun: spec.Tun, IPv6: spec.IPv6}
	if spec.RouterSelf {
		g.RoutingMark = spec.RoutingMark
	}
	return g
}
