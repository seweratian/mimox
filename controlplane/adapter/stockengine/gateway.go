package stockengine

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// Gateway adds the inbound a router gateway redirects to. The same values
// configure the firewall adapter, so both sides agree without a handshake.
type Gateway struct {
	// RedirPort receives TCP redirected by the firewall (all addresses).
	RedirPort int
	// DNSPort, when set, serves the profile's DNS on all addresses.
	DNSPort int
	// RoutingMark tags mihomo's and Xray's own outbound sockets so the
	// firewall can exempt them and never loop the proxy back into itself.
	// Only a takeover of the router's own traffic needs it, and setting it
	// needs CAP_NET_ADMIN; 0 sets no mark, so a LAN-only gateway engine runs
	// without privileges.
	RoutingMark uint32
}

func (g Gateway) validate() error {
	if runtime.GOOS != "linux" {
		return errors.New("the router gateway inbound is only supported on Linux")
	}
	if g.RedirPort < 1 || g.RedirPort > 65535 || g.DNSPort < 0 || g.DNSPort > 65535 || g.DNSPort == g.RedirPort {
		return errors.New("gateway ports must be distinct and within 1-65535")
	}
	if g.RoutingMark > 1<<31-1 {
		return errors.New("gateway routing mark must be within 0-2147483647")
	}
	return nil
}

// EnableGateway makes every later deployment open the gateway inbound. Call
// it once, before the coordinator uses the adapter.
func (a *Adapter) EnableGateway(g Gateway) error {
	if err := g.validate(); err != nil {
		return err
	}
	a.gateway = &g
	return nil
}

// renderGateway adds the gateway inbound after the loopback-only cleanup.
// It is the only path that opens a non-loopback listener.
func renderGateway(config catalog.Config, g *Gateway) error {
	if g == nil {
		return nil
	}
	config["listeners"] = []any{catalog.Config{
		"name": "mimox-gateway", "type": "redir", "port": g.RedirPort, "listen": "0.0.0.0",
	}}
	// The gateway owns the mark: a profile's own would need privileges too.
	delete(config, "routing-mark")
	if g.RoutingMark != 0 {
		config["routing-mark"] = int(g.RoutingMark)
	}
	if g.DNSPort == 0 {
		return nil
	}
	dns, _ := config["dns"].(catalog.Config)
	if dns == nil || !hasEntries(dns["nameserver"]) {
		return errors.New("gateway DNS redirect requires the profile to define dns.nameserver")
	}
	dns["enable"] = true
	dns["listen"] = fmt.Sprintf("0.0.0.0:%d", g.DNSPort)
	return nil
}

func hasEntries(value any) bool {
	list, ok := value.([]any)
	return ok && len(list) != 0
}

// markXrayOutbounds gives the Xray side process's own sockets the same mark,
// so redirecting router traffic cannot loop through Xray back into mihomo.
func markXrayOutbounds(plugin any, g *Gateway) error {
	if g == nil || g.RoutingMark == 0 {
		return nil
	}
	cfg, ok := plugin.(catalog.Config)
	if !ok {
		return errors.New("Xray configuration is not an object")
	}
	outbounds, _ := cfg["outbounds"].([]any)
	for _, item := range outbounds {
		outbound, ok := item.(catalog.Config)
		if !ok {
			return errors.New("Xray outbound is not an object")
		}
		stream, _ := outbound["streamSettings"].(catalog.Config)
		if stream == nil {
			stream = catalog.Config{}
			outbound["streamSettings"] = stream
		}
		sockopt, _ := stream["sockopt"].(catalog.Config)
		if sockopt == nil {
			sockopt = catalog.Config{}
			stream["sockopt"] = sockopt
		}
		sockopt["mark"] = int(g.RoutingMark)
	}
	return nil
}
