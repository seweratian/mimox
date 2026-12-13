package stockengine

import (
	"errors"
	"net/netip"
	"os"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func ownsTCP(p *os.Process, ports []int) error { return ownsAddress(p, loopback, ports) }

func proxyPorts(d session.Deployment) []int {
	ports := []int{d.MixedPort}
	if d.HTTPPort != 0 {
		ports = append(ports, d.HTTPPort)
	}
	if d.SocksPort != 0 {
		ports = append(ports, d.SocksPort)
	}
	return ports
}

// Keep local system proxy traffic on loopback. LAN clients use separate
// authenticated TCP listeners on one private interface, never wildcard UDP.
func installInbounds(cfg catalog.Config, in session.Inbounds, mixed int) error {
	if in.HTTP != 0 {
		cfg["port"] = in.HTTP
	}
	if in.SOCKS != 0 {
		cfg["socks-port"] = in.SOCKS
	}
	if in.Address == "" && in.User == "" && in.Password == "" {
		return nil
	}
	addr, err := netip.ParseAddr(in.Address)
	if err != nil || !addr.Is4() || !addr.IsPrivate() || in.User == "" || in.Password == "" {
		return errors.New("invalid LAN listener settings")
	}
	listeners, _ := cfg["listeners"].([]any)
	for _, entry := range []struct {
		kind string
		port int
	}{{"mixed", mixed}, {"http", in.HTTP}, {"socks", in.SOCKS}} {
		if entry.port == 0 {
			continue
		}
		listeners = append(listeners, catalog.Config{"name": "mimox-lan-" + entry.kind, "type": entry.kind, "port": entry.port, "listen": in.Address, "udp": false,
			"users": []any{catalog.Config{"username": in.User, "password": in.Password}}})
	}
	cfg["listeners"] = listeners
	return nil
}
