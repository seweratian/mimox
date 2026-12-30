// Package openwrt takes over router gateway traffic with one MimoX-owned
// nftables table that coexists with firewall4. It accepts only a structured
// GatewaySpec; callers can never supply shell, paths or nft rule text.
package openwrt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// RequiredManagementPorts stay reachable on the router itself: SSH and LuCI.
var RequiredManagementPorts = []int{22, 80, 443}

const maxSubnets = 64

var selectorName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$`)

// GatewaySpec is the whole takeover intent. The same RedirectPort, DNSPort
// and RoutingMark configure the engine's gateway inbound.
type GatewaySpec struct {
	// RouterSelf also redirects TCP the router itself originates.
	RouterSelf bool `json:"routerSelf"`
	// LanSubnets are the client sources whose forwarded TCP is redirected.
	LanSubnets []string `json:"lanSubnets"`
	// ExcludeSubnets are destinations that always bypass the proxy, on top
	// of loopback, private, link-local and multicast ranges.
	ExcludeSubnets []string `json:"excludeSubnets"`
	// Client exclusions apply before DNS capture. Destination TCP port
	// filters apply only to forwarded proxy traffic, after DNS handling.
	BypassClients []string `json:"bypassClients,omitempty"`
	BypassMAC     []string `json:"bypassMAC,omitempty"`
	OnlyMAC       []string `json:"onlyMAC,omitempty"`
	BypassTCP     []int    `json:"bypassTCP,omitempty"`
	OnlyTCP       []int    `json:"onlyTCP,omitempty"`
	// ManagementPorts on the router are never redirected; 22, 80 and 443
	// are always included.
	ManagementPorts []int `json:"managementPorts"`
	IPv4            bool  `json:"ipv4"`
	IPv6            bool  `json:"ipv6"`
	// DNSRedirect sends LAN DNS (port 53) to DNSPort.
	DNSRedirect  bool `json:"dnsRedirect"`
	RedirectPort int  `json:"redirectPort"`
	DNSPort      int  `json:"dnsPort"`
	// Optional LAN capture. TUN and transparent sockets are exclusive.
	Tun         bool     `json:"tun,omitempty"`
	DomainPins  []string `json:"domainPins,omitempty"`
	DomainRules []string `json:"domainRules,omitempty"`
	Native      bool     `json:"native,omitempty"`
	Interfaces  []string `json:"interfaces,omitempty"`
	Processes   []string `json:"processes,omitempty"`
	Flow        bool     `json:"flow,omitempty"`
	TProxyTCP   bool     `json:"tproxyTCP,omitempty"`
	OnlyUDP     []int    `json:"onlyUDP,omitempty"`
	BypassUDP   []int    `json:"bypassUDP,omitempty"`
	TProxyPort  int      `json:"tproxyPort"`
	// RoutingMark is set on the engine's own sockets; marked traffic is
	// never redirected, so the proxy cannot capture itself.
	RoutingMark uint32 `json:"routingMark"`
}

// Normalize validates the spec and returns its canonical form: masked,
// sorted, de-duplicated subnets and management ports including the required
// ones.
func (s GatewaySpec) Normalize() (GatewaySpec, error) {
	if !s.IPv4 && !s.IPv6 {
		return s, errors.New("enable at least one of IPv4 and IPv6")
	}
	if !s.RouterSelf && len(s.LanSubnets) == 0 {
		return s, errors.New("choose the router itself or at least one LAN subnet")
	}
	if s.TProxyPort != 0 && (!validPort(s.TProxyPort) || s.TProxyPort == s.RedirectPort || s.TProxyPort == s.DNSPort || s.Tun) {
		return s, errors.New("TPROXY needs a distinct port and cannot be combined with TUN")
	}
	if err := validateDomains(s); err != nil {
		return s, err
	}
	if s.Native && !s.Flow {
		return s, errors.New("native steering requires TCX")
	}
	if len(s.Interfaces) > 8 || len(s.Processes) > 16 || (!s.Flow && len(s.Interfaces)+len(s.Processes) > 0) {
		return s, errors.New("invalid TCX scope")
	}
	for g, group := range [][]string{s.Interfaces, s.Processes} {
		seen := map[string]bool{}
		for _, item := range group {
			name := item
			if g == 0 {
				name = strings.TrimPrefix(name, "@")
			} else {
				var slot string
				var fixed bool
				name, slot, fixed = strings.Cut(item, "=")
				if fixed {
					if len(slot) == 0 || len(slot) > 8 {
						return s, errors.New("invalid preferred slots")
					}
					for j, ch := range slot {
						if ch < '1' || ch > '8' || strings.ContainsRune(slot[:j], ch) {
							return s, errors.New("invalid preferred slot")
						}
					}
				}
			}
			if !selectorName.MatchString(name) || seen[name] || slices.Contains([]string{"lo", "loopback", "mihomo", "xray", "mimoxd", "mimox-gateway", "mx-tun"}, name) {
				return s, errors.New("invalid or reserved TCX selector")
			}
			seen[name] = true
		}
	}
	if s.Flow && (!s.TProxyTCP || s.RouterSelf || s.Tun || len(s.LanSubnets) == 0) {
		return s, errors.New("TCX requires LAN-only TCP+UDP TPROXY")
	}
	if s.Flow {
		for _, p := range []int{s.RedirectPort, s.TProxyPort, s.DNSPort} {
			if p >= 19880 && p <= 19887 {
				return s, errors.New("ports 19880-19887 reserved for TCX")
			}
		}
	}
	if s.TProxyTCP && s.TProxyPort == 0 {
		return s, errors.New("TCP TPROXY needs a TPROXY port")
	}
	if (s.Tun || s.TProxyPort != 0) && (len(s.LanSubnets) == 0 || s.RoutingMark == 0x4d5801) {
		return s, errors.New("advanced capture needs LAN subnets and a non-reserved routing mark")
	}
	if !validPort(s.RedirectPort) {
		return s, errors.New("redirect port must be within 1-65535")
	}
	if s.DNSRedirect {
		if !validPort(s.DNSPort) || s.DNSPort == s.RedirectPort {
			return s, errors.New("DNS redirect needs its own port within 1-65535")
		}
	} else if s.DNSPort != 0 {
		return s, errors.New("DNS port is set but DNS redirect is off")
	}
	if s.RoutingMark == 0 || s.RoutingMark > 1<<31-1 {
		return s, errors.New("routing mark must be within 1-2147483647")
	}
	var err error
	if s.LanSubnets, err = normalizeSubnets(s.LanSubnets, s.IPv4, s.IPv6, "LAN"); err != nil {
		return s, err
	}
	if s.ExcludeSubnets, err = normalizeSubnets(s.ExcludeSubnets, s.IPv4, s.IPv6, "excluded"); err != nil {
		return s, err
	}
	if s.BypassClients, err = normalizeSubnets(s.BypassClients, s.IPv4, s.IPv6, "bypass clients"); err != nil {
		return s, err
	}
	for _, group := range []*[]string{&s.BypassMAC, &s.OnlyMAC} {
		if len(*group) > maxSubnets {
			return s, errors.New("too many client MAC addresses")
		}
		values := slices.Clone(*group)
		for i, raw := range values {
			addr, err := net.ParseMAC(raw)
			if err != nil || len(addr) != 6 || addr[0]&1 != 0 || addr.String() == "00:00:00:00:00:00" {
				return s, errors.New("expected unicast Ethernet MAC address")
			}
			values[i] = addr.String()
		}
		slices.Sort(values)
		*group = slices.Compact(values)
	}
	for _, group := range []*[]int{&s.BypassTCP, &s.OnlyTCP, &s.BypassUDP, &s.OnlyUDP} {
		if len(*group) > 256 {
			return s, errors.New("too many filtered ports")
		}
		values := slices.Clone(*group)
		for _, port := range values {
			if !validPort(port) {
				return s, errors.New("invalid filtered port")
			}
		}
		slices.Sort(values)
		*group = slices.Compact(values)
	}
	ports := slices.Concat(RequiredManagementPorts, s.ManagementPorts)
	for _, port := range ports {
		if !validPort(port) {
			return s, fmt.Errorf("management port %d is outside 1-65535", port)
		}
	}
	slices.Sort(ports)
	s.ManagementPorts = slices.Compact(ports)
	for _, own := range []int{s.RedirectPort, s.DNSPort, s.TProxyPort} {
		if own != 0 && slices.Contains(s.ManagementPorts, own) {
			return s, fmt.Errorf("port %d is reserved for router management", own)
		}
	}
	if s.DNSRedirect && slices.Contains(s.ManagementPorts, 53) {
		return s, errors.New("DNS redirect conflicts with management port 53")
	}
	return s, nil
}

func (s GatewaySpec) target() string {
	if s.Tun {
		return "gateway:tun/mx-tun"
	}
	if s.TProxyTCP {
		return fmt.Sprintf("gateway:tproxy/%d", s.TProxyPort)
	}
	if s.TProxyPort != 0 {
		return fmt.Sprintf("gateway:tcp/%d+udp/%d", s.RedirectPort, s.TProxyPort)
	}
	return fmt.Sprintf("gateway:tcp/%d", s.RedirectPort)
}

func validPort(port int) bool { return port >= 1 && port <= 65535 }

func normalizeSubnets(raw []string, ipv4, ipv6 bool, label string) ([]string, error) {
	if len(raw) > maxSubnets {
		return nil, fmt.Errorf("at most %d %s subnets are allowed", maxSubnets, label)
	}
	prefixes := make([]netip.Prefix, 0, len(raw))
	for _, text := range raw {
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			return nil, fmt.Errorf("%s subnet %q is not a CIDR", label, text)
		}
		if prefix.Addr().Zone() != "" || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("%s subnet %q is not a plain IPv4 or IPv6 CIDR", label, text)
		}
		if prefix.Addr().Is4() && !ipv4 || prefix.Addr().Is6() && !ipv6 {
			return nil, fmt.Errorf("%s subnet %q belongs to a disabled address family", label, text)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	slices.SortFunc(prefixes, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	prefixes = slices.Compact(prefixes)
	out := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		out[i] = prefix.String()
	}
	return out, nil
}

// digest identifies a normalized spec; it is stored in the table comment.
func (s GatewaySpec) digest() string {
	data, _ := json.Marshal(s) // plain fields only; cannot fail
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
