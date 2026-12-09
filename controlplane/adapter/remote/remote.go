// Package remote holds what the optional remote control listener needs and
// the local listener must never touch: the listen address policy, the
// self-signed certificate clients pin, the role tokens and a bound on failed
// logins. Standard library only.
package remote

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
)

// Role is what a remote token may do: each role can do everything the roles
// below it can.
type Role string

const (
	Readonly Role = "readonly"
	Operator Role = "operator"
	Admin    Role = "admin"
)

func (r Role) rank() int {
	switch r {
	case Readonly:
		return 1
	case Operator:
		return 2
	case Admin:
		return 3
	}
	return 0
}

// Valid reports whether r is one of the three roles.
func (r Role) Valid() bool { return r.rank() != 0 }

// Allows reports whether r covers required.
func (r Role) Allows(required Role) bool {
	return r.Valid() && required.Valid() && r.rank() >= required.rank()
}

// Status is what the local API reports about remote control.
type Status struct {
	Enabled    bool   `json:"enabled"`
	Listen     string `json:"listen"`
	CertSHA256 string `json:"certSha256"`
	TokenCount int    `json:"tokenCount"`
	// Name is the router's host name, offered to clients as the device name.
	Name string `json:"name"`
}

var privateRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// CheckListen parses a literal ip:port for the remote listener. Unless
// allowPublic is set, only private LAN, loopback, link-local and ULA
// addresses are accepted: never a wildcard or a public address, which would
// expose the router's control on its WAN side.
func CheckListen(address string, allowPublic bool) (netip.AddrPort, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("remote listen %q must be ip:port", address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return netip.AddrPort{}, fmt.Errorf("remote listen host %q must be a literal IP address", host)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("remote listen port %q is not valid", portText)
	}
	ip = ip.Unmap()
	if !allowPublic {
		if ip.IsUnspecified() {
			return netip.AddrPort{}, errors.New("remote listen on a wildcard address needs --remote-allow-public; bind the router's LAN address instead")
		}
		private := false
		for _, prefix := range privateRanges {
			private = private || prefix.Contains(ip)
		}
		if !private {
			return netip.AddrPort{}, fmt.Errorf("remote listen address %s is not a private LAN address; pass --remote-allow-public to allow it", ip)
		}
	}
	return netip.AddrPortFrom(ip, uint16(port)), nil
}
