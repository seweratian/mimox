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
	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/session"
)

const gatewayMode = "openwrt-gateway"

// gatewayFlags carry the structured router takeover intent. Each value is
// parsed and validated; none is passed on as text.
type gatewayFlags struct {
	lan, exclude, management string
	routerSelf, ipv4, ipv6   bool
	redirectPort, dnsPort    int
	mark                     uint
	// remotePort is the remote control listener's port, kept direct like
	// the other management ports so a takeover never cuts the router off
	// from its remote clients; 0 when remote control is off.
	remotePort int
	// helper is the mimox-gateway socket; empty runs nft in this process.
	helper string
}

func addGatewayFlags(flags *flag.FlagSet) *gatewayFlags {
	g := &gatewayFlags{}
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
			return nil, fmt.Errorf("management port %q is not a number", item)
		}
		out = append(out, port)
	}
	return out, nil
}

// newCapture builds the capture adapter for mode. Gateway mode also opens the
// engine's gateway inbound with the same ports and mark.
func newCapture(mode, dir string, flags *flag.FlagSet, g *gatewayFlags, engine *stockengine.Adapter) (session.CaptureAdapter, error) {
	if mode != gatewayMode {
		var stray []string
		flags.Visit(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, "gateway-") {
				stray = append(stray, "--"+f.Name)
			}
		})
		if len(stray) != 0 {
			return nil, fmt.Errorf("%s need --capture-mode=%s", strings.Join(stray, ", "), gatewayMode)
		}
	}
	switch mode {
	case "auto":
		return capture.New(dir)
	case "none":
		return capture.NewWithStore(dir, nil, false)
	case gatewayMode:
		spec, err := g.spec()
		if err != nil {
			return nil, fmt.Errorf("gateway: %w", err)
		}
		if err := engine.EnableGateway(engineGateway(spec)); err != nil {
			return nil, err
		}
		if g.helper != "" {
			return openwrt.NewHelperClient(g.helper, spec)
		}
		return openwrt.New(dir, spec, openwrt.ExecRunner{})
	}
	return nil, fmt.Errorf("unknown capture mode %q (auto, none or %s)", mode, gatewayMode)
}

// engineGateway is the engine side of spec. The mark only exempts the
// engine's own sockets from the router-self (output) chain, so a LAN-only
// gateway sets none and its engines need no CAP_NET_ADMIN.
func engineGateway(spec openwrt.GatewaySpec) shared.Gateway {
	g := shared.Gateway{RedirPort: spec.RedirectPort, DNSPort: spec.DNSPort}
	if spec.RouterSelf {
		g.RoutingMark = spec.RoutingMark
	}
	return g
}
