package shared

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

const Loopback = "127.0.0.1"

type Rendered struct {
	Mihomo, Xray []byte
	// MihomoCheck is Mihomo for its configuration check: without the saved
	// fake-ip table, which the running engine holds locked. The check would
	// wait a second for it.
	MihomoCheck []byte
	Mixed       int
	excluded    []int
	Controller  string
	Secret      string
	PrivPort    int
	PrivUser    string
	PrivPass    string
	GroupPorts  map[string]int // forced policy group -> its listener
	Probe       int            // ready probe listener, desktop and router only
	// ProviderCache is this deployment's provider cache generation,
	// relative to the engine home.
	ProviderCache string
	Bindings      catalog.Config
	Endpoints     []SOCKSEndpoint
	reservations  []io.Closer
}

func (r *Rendered) Close() error {
	var err error
	for _, reservation := range r.reservations {
		err = errors.Join(err, reservation.Close())
	}
	r.reservations = nil
	return err
}

// Render renders candidate for a desktop or router engine with its own
// loopback controller. The returned reservations hold every allocated port
// until Close.
func Render(ctx context.Context, candidate session.Candidate, gateway *Gateway, privilegedUpstream bool) (*Rendered, error) {
	return render(ctx, candidate, gateway, false, privilegedUpstream, nil)
}

// Hosted is a deployment rendered for a platform host that runs the stock
// engines in its own process, such as the Android VpnService.
type Hosted struct {
	Mihomo, Xray []byte
	MixedPort    int
	// Secret protects the controller the host opens on its private socket.
	Secret        string
	ProviderCache string
	Bindings      catalog.Config
}

// RenderHosted renders candidate without a controller listener: the host
// injects its private controller socket, the secret and its TUN descriptor
// at start, as the stock engine's managed options allow. The loopback ports
// are released on return, as Prepare releases them before Activate.
func RenderHosted(ctx context.Context, candidate session.Candidate) (Hosted, error) {
	r, err := render(ctx, candidate, nil, true, false, nil)
	if err != nil {
		return Hosted{}, err
	}
	if err := r.Close(); err != nil {
		return Hosted{}, err
	}
	return Hosted{Mihomo: r.Mihomo, Xray: r.Xray, MixedPort: r.Mixed, Secret: r.Secret, ProviderCache: r.ProviderCache, Bindings: r.Bindings}, nil
}

func render(ctx context.Context, candidate session.Candidate, gateway *Gateway, hosted, privilegedUpstream bool, decorate func(*Rendered, catalog.Config) error) (_ *Rendered, err error) {
	if candidate.PlanID == "" || len(candidate.Unbound) != 0 {
		return nil, errors.New("semantic plan has missing or conflicting runtime bindings")
	}
	r := &Rendered{Bindings: maps.Clone(candidate.Bindings)}
	defer func() {
		if err != nil {
			err = errors.Join(err, r.Close())
		}
	}()
	if _, ok := r.Bindings["managed.mixed-port"]; !ok {
		return nil, errors.New("semantic plan has no mixed-port slot")
	}
	in := candidate.Inbounds
	r.excluded = []int{in.Mixed, in.HTTP, in.SOCKS}
	if gateway != nil {
		for _, port := range r.excluded {
			if port != 0 && (port == gateway.RedirPort || port == gateway.DNSPort || port == gateway.TProxyPort) {
				return nil, errors.New("proxy port conflicts with gateway")
			}
		}
		r.excluded = append(r.excluded, gateway.RedirPort, gateway.DNSPort, gateway.TProxyPort)
	}
	r.Mixed = in.Mixed
	if r.Mixed == 0 {
		r.Mixed, err = r.reserve(ctx, true)
		if err != nil {
			return nil, err
		}
	}
	if !hosted {
		controller, err := r.reserve(ctx, false)
		if err != nil {
			return nil, err
		}
		r.Controller = Address(controller)
		if r.Probe, err = r.reserve(ctx, false); err != nil {
			return nil, err
		}
		if privilegedUpstream {
			port, err := r.reserve(ctx, true)
			if err != nil {
				return nil, err
			}
			user, err := RandomToken(12)
			if err != nil {
				return nil, err
			}
			pass, err := RandomToken(16)
			if err != nil {
				return nil, err
			}
			r.PrivPort, r.PrivUser, r.PrivPass = port, user, pass
			r.GroupPorts = map[string]int{}
			for _, group := range candidate.ForcedGroups {
				if r.GroupPorts[group], err = r.reserve(ctx, true); err != nil {
					return nil, err
				}
			}
		}
	}
	if r.Secret, err = RandomToken(32); err != nil {
		return nil, err
	}
	r.Bindings["managed.mixed-port"] = r.Mixed
	for slot, value := range (catalog.Config{"managed.port": in.HTTP, "managed.socks-port": in.SOCKS, "managed.authentication": nil}) {
		if _, exists := r.Bindings[slot]; exists {
			r.Bindings[slot] = value
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(candidate.Bindings)) {
		if !strings.HasPrefix(slot, "xray.") || !strings.HasSuffix(slot, ".port") {
			continue
		}
		stem := strings.TrimSuffix(slot, ".port")
		_, hasUser := r.Bindings[stem+".user"]
		_, hasPassword := r.Bindings[stem+".pass"]
		if !hasUser || !hasPassword {
			return nil, errors.New("Xray SOCKS account slots missing")
		}
		port, err := r.reserve(ctx, true)
		if err != nil {
			return nil, err
		}
		user, err := RandomToken(16)
		if err != nil {
			return nil, err
		}
		password, err := RandomToken(24)
		if err != nil {
			return nil, err
		}
		r.Bindings[slot], r.Bindings[stem+".user"], r.Bindings[stem+".pass"] = port, user, password
		r.Endpoints = append(r.Endpoints, SOCKSEndpoint{Port: port, User: user, Password: password})
	}
	plan := compiler.SemanticPlan{ID: candidate.PlanID, Body: candidate.Plan, Bindings: candidate.Bindings}
	config, err := plan.Materialize(r.Bindings)
	if err != nil {
		return nil, fmt.Errorf("materialize runtime configuration: %w", err)
	}
	if plugin, ok := config["x-mimox-xray"]; ok {
		if err := markXrayOutbounds(plugin, gateway); err != nil {
			return nil, err
		}
		r.Xray, err = json.MarshalIndent(plugin, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode Xray configuration: %w", err)
		}
		actual, err := ReadSOCKSEndpoints(r.Xray)
		if err != nil {
			return nil, err
		}
		if len(actual) != len(r.Endpoints) {
			return nil, errors.New("Xray inbounds do not match the bound SOCKS endpoints")
		}
		for _, endpoint := range actual {
			if !slices.Contains(r.Endpoints, endpoint) {
				return nil, errors.New("Xray inbound escaped its owned SOCKS binding")
			}
		}
	} else if len(r.Endpoints) != 0 {
		return nil, errors.New("semantic plan binds Xray but has no Xray configuration")
	}

	// Discard all imported listeners before installing app-owned inbounds.
	for key := range config {
		name := strings.ToLower(key)
		if strings.HasPrefix(name, "x-mimox-") || strings.HasPrefix(name, "external-controller") ||
			strings.HasPrefix(name, "external-ui") {
			delete(config, key)
		}
	}
	for _, key := range []string{"port", "socks-port", "redir-port", "tproxy-port", "listeners", "tunnels",
		"external-doh-server", "authentication", "skip-auth-prefixes", "lan-allowed-ips", "lan-disallowed-ips",
		"tuic-server", "ss-config", "vmess-config", "tcptun-config", "udptun-config", "iptables"} {
		delete(config, key)
	}
	config["allow-lan"] = false
	config["bind-address"] = Loopback
	if !hosted {
		config["external-controller"] = r.Controller
		config["secret"] = r.Secret
	}
	config["mixed-port"] = r.Mixed
	if dns, ok := config["dns"].(catalog.Config); ok {
		delete(dns, "listen")
	}
	if tun, ok := config["tun"].(catalog.Config); ok {
		tun["enable"] = false
	}
	if err := renderGateway(config, gateway); err != nil {
		return nil, err
	}
	if err := installInbounds(config, in, r.Mixed); err != nil {
		return nil, err
	}
	if r.PrivPort != 0 {
		// Dedicated authenticated loopback SOCKS5 listeners for the
		// privileged service (mimox-svc); the unauthenticated mixed-port stays
		// untouched for desktop system proxy users. The engine sends what
		// arrives at a group's listener through that group, past the rules
		// and the mode.
		listener := func(name string, port int) catalog.Config {
			return catalog.Config{"name": name, "type": "socks", "listen": Loopback, "port": port, "udp": true,
				"users": []any{catalog.Config{"username": r.PrivUser, "password": r.PrivPass}}}
		}
		listeners, _ := config["listeners"].([]any)
		listeners = append(listeners, listener("mimox-privileged-socks", r.PrivPort))
		for _, group := range candidate.ForcedGroups {
			port := r.GroupPorts[group]
			forced := listener("mimox-group-"+strconv.Itoa(port), port)
			forced["proxy"] = group
			listeners = append(listeners, forced)
		}
		config["listeners"] = listeners
	}
	if r.Probe != 0 {
		token, err := RandomToken(6)
		if err != nil {
			return nil, err
		}
		listeners, _ := config["listeners"].([]any)
		config["listeners"] = append(listeners, ReadyListener("mimox-probe-"+token, r.Probe))
	}
	if decorate != nil {
		if err := decorate(r, config); err != nil {
			return nil, err
		}
	}
	generation, err := RandomToken(8)
	if err != nil {
		return nil, err
	}
	r.ProviderCache = path.Join("providers", strconv.FormatInt(candidate.ProfileID, 10), generation)
	isolateProviderCache(config, r.ProviderCache)
	profile, ok := config["profile"].(catalog.Config)
	if !ok || profile == nil {
		profile = catalog.Config{}
	}
	// Catalog is the single source of truth for selection persistence across
	// restarts and profile switches. Force store-selected=false unconditionally
	// while keeping store-fake-ip=true unless explicitly disabled.
	profile["store-selected"] = false
	if _, hasFakeIP := profile["store-fake-ip"]; !hasFakeIP {
		profile["store-fake-ip"] = true
	}
	delete(config, "profile")
	body, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode mihomo configuration: %w", err)
	}
	if r.Mihomo, err = withProfile(body, profile); err != nil {
		return nil, err
	}
	profile["store-fake-ip"] = false
	r.MihomoCheck, err = withProfile(body, profile)
	return r, err
}

// withProfile is the encoded configuration body with its profile section.
func withProfile(body []byte, profile catalog.Config) ([]byte, error) {
	section, err := yaml.Marshal(catalog.Config{"profile": profile})
	if err != nil {
		return nil, fmt.Errorf("encode mihomo profile section: %w", err)
	}
	return slices.Concat(body, section), nil
}

func (r *Rendered) reserve(ctx context.Context, udp bool) (int, error) {
	// Fixed ports may still belong to the previous deployment. Skip them
	// during allocation and verify their availability only after it stops.
	for {
		port, held, err := ReservePort(ctx, &net.ListenConfig{}, udp)
		r.reservations = append(r.reservations, held...)
		if err != nil || !slices.Contains(r.excluded, port) {
			return port, err
		}
	}
}

// loopbackListener is what reservePort binds with; net.ListenConfig in
// production.
type loopbackListener interface {
	Listen(ctx context.Context, network, address string) (net.Listener, error)
	ListenPacket(ctx context.Context, network, address string) (net.PacketConn, error)
}

// reserveAttempts bounds the search for a port free on both TCP and UDP;
// the first systemAttempts take the port the system picks, the rest a
// random one in [randomPortLow, randomPortHigh).
const (
	reserveAttempts = 32
	systemAttempts  = 16
	randomPortLow   = 20000
	randomPortHigh  = 49000
)

// ReservePort binds a loopback port, on UDP as well when udp is set, and
// returns the sockets that hold it. For a shared port it alternates which
// protocol binds first: Windows excludes port ranges per protocol (Hyper-V,
// WinNAT), so a TCP port the system picks can sit in a UDP exclusion and
// the other way round. Every half that found its partner taken is kept
// open until the search ends, so the system never hands the same port back.
// Those exclusions are blocks of 100 ports in the dynamic range, and the
// system hands out ports from it in order, so it can keep picking from one
// block; the later attempts then pick at random below that range, which
// one step takes out of any block.
func ReservePort(ctx context.Context, lc loopbackListener, udp bool) (int, []io.Closer, error) {
	if !udp {
		l, err := lc.Listen(ctx, "tcp4", Address(0))
		if err != nil {
			return 0, nil, fmt.Errorf("allocate loopback TCP port: %w", err)
		}
		return l.Addr().(*net.TCPAddr).Port, []io.Closer{l}, nil
	}
	var held []io.Closer
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	var lastErr error
	for i := 0; i < reserveAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return 0, nil, fmt.Errorf("allocate shared TCP and UDP loopback port: %w", errors.Join(err, lastErr))
		}
		var tcp net.Listener
		var packet net.PacketConn
		var port int
		var err error
		if i >= systemAttempts {
			if port, err = randomPort(); err != nil {
				return 0, nil, fmt.Errorf("allocate shared TCP and UDP loopback port: %w", err)
			}
			if tcp, err = lc.Listen(ctx, "tcp4", Address(port)); err == nil {
				if packet, err = lc.ListenPacket(ctx, "udp4", Address(port)); err != nil {
					_ = tcp.Close() // a random port is not handed out again anyway
				}
			}
		} else if i%2 == 0 {
			if tcp, err = lc.Listen(ctx, "tcp4", Address(0)); err == nil {
				port = tcp.Addr().(*net.TCPAddr).Port
				if packet, err = lc.ListenPacket(ctx, "udp4", Address(port)); err != nil {
					held = append(held, tcp)
				}
			}
		} else {
			if packet, err = lc.ListenPacket(ctx, "udp4", Address(0)); err == nil {
				port = packet.LocalAddr().(*net.UDPAddr).Port
				if tcp, err = lc.Listen(ctx, "tcp4", Address(port)); err != nil {
					held = append(held, packet)
				}
			}
		}
		if err == nil {
			return port, []io.Closer{tcp, packet}, nil
		}
		lastErr = err
	}
	return 0, nil, fmt.Errorf("allocate shared TCP and UDP loopback port in %d attempts: %w", reserveAttempts, lastErr)
}

func randomPort() (int, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return randomPortLow + int(binary.BigEndian.Uint32(b[:])%(randomPortHigh-randomPortLow)), nil
}

func Address(port int) string {
	return net.JoinHostPort(Loopback, strconv.Itoa(port))
}

func RandomToken(bytes int) (string, error) {
	data := make([]byte, bytes)
	if _, err := rand.Read(data); err != nil {
		return "", fmt.Errorf("generate private engine binding: %w", err)
	}
	return hex.EncodeToString(data), nil
}

func ProxyPorts(d session.Deployment) []int {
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
// TCP listeners on one private interface, never wildcard UDP.
func installInbounds(cfg catalog.Config, in session.Inbounds, mixed int) error {
	if in.HTTP != 0 {
		cfg["port"] = in.HTTP
	}
	if in.SOCKS != 0 {
		cfg["socks-port"] = in.SOCKS
	}
	if in.Address == "" {
		return nil
	}
	addr, err := netip.ParseAddr(in.Address)
	if err != nil || !addr.Is4() || !addr.IsPrivate() || (in.User == "") != (in.Password == "") {
		return errors.New("invalid LAN listener settings")
	}
	// An empty list means no account; leaving it out would mean mihomo's own.
	users := []any{}
	if in.User != "" {
		users = append(users, catalog.Config{"username": in.User, "password": in.Password})
	}
	listeners, _ := cfg["listeners"].([]any)
	for _, entry := range []struct {
		kind string
		port int
	}{{"mixed", mixed}, {"http", in.HTTP}, {"socks", in.SOCKS}} {
		if entry.port == 0 {
			continue
		}
		listeners = append(listeners, catalog.Config{"name": session.LANInbound + entry.kind, "type": entry.kind, "port": entry.port, "listen": in.Address, "udp": false, "users": users})
	}
	cfg["listeners"] = listeners
	return nil
}

// LANPresent reports whether d shares on an address this machine has now. A
// network change takes the address away; that ends the sharing, and must not
// keep the session, or a rollback to it, from running.
func LANPresent(ctx context.Context, d session.Deployment) bool {
	if d.LANAddress == "" {
		return false
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort(d.LANAddress, "0"))
	return err == nil && listener.Close() == nil
}

// CheckLAN checks the requested interface after the old deployment stops.
// Startup cleanup must not require an old DHCP address to still exist.
func CheckLAN(ctx context.Context, d session.Deployment) error {
	if !LANPresent(ctx, d) {
		return nil
	}
	for _, port := range ProxyPorts(d) {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort(d.LANAddress, strconv.Itoa(port)))
		if err != nil {
			return session.Because(session.ReasonPortInUse, fmt.Errorf("LAN TCP listener %d unavailable: %w", port, err))
		}
		if err := listener.Close(); err != nil {
			return err
		}
	}
	return nil
}

// VerifyLAN proves a starting engine listens where d shares. Only a start
// asks: a running session outlives the network it shares on.
func VerifyLAN(ctx context.Context, d session.Deployment) error {
	if !LANPresent(ctx, d) {
		return nil
	}
	return dialPorts(ctx, d.LANAddress, ProxyPorts(d))
}

// Gateway adds the inbound a router gateway redirects to. The same values
// configure the firewall adapter, so both sides agree without a handshake.
type Gateway struct {
	FlowUpdate    func(context.Context, string, [128]uint8, [128]uint8, int) (string, error) `json:"-"`
	EngineSockets func(int) []string                                                         `json:"-"`
	// RedirPort receives TCP redirected by the firewall (all addresses).
	RedirPort       int
	TProxyPort, MTU int
	Tun, IPv6       bool
	Stack           string
	// DNSPort, when set, serves the profile's DNS on all addresses.
	DNSPort int
	// RoutingMark tags mihomo's and Xray's own outbound sockets so the
	// firewall can exempt them and never loop the proxy back into itself.
	// Only a takeover of the router's own traffic needs it, and setting it
	// needs CAP_NET_ADMIN; 0 sets no mark, so a LAN-only gateway engine runs
	// without privileges.
	RoutingMark uint32
}

func (g Gateway) Validate() error {
	if runtime.GOOS != "linux" {
		return errors.New("the router gateway inbound is only supported on Linux")
	}
	if g.RedirPort < 1 || g.RedirPort > 65535 || g.DNSPort < 0 || g.DNSPort > 65535 || g.DNSPort == g.RedirPort {
		return errors.New("gateway ports must be distinct and within 1-65535")
	}
	if g.TProxyPort != 0 && (g.TProxyPort < 1 || g.TProxyPort > 65535 || g.TProxyPort == g.RedirPort || g.TProxyPort == g.DNSPort || g.Tun) {
		return errors.New("invalid TPROXY port")
	}
	if g.Tun && (g.MTU < 1280 || g.MTU > 9000 || g.Stack != "mixed" && g.Stack != "system" && g.Stack != "gvisor") {
		return errors.New("invalid TUN stack or MTU")
	}
	if g.RoutingMark > 1<<31-1 {
		return errors.New("gateway routing mark must be within 0-2147483647")
	}
	return nil
}

// renderGateway adds the gateway inbound after the loopback-only cleanup.
func renderGateway(config catalog.Config, g *Gateway) error {
	if g == nil {
		return nil
	}
	// mihomo enables IPV6_RECVORIGDSTADDR only for an IPv6 listen address.
	listen := "0.0.0.0"
	if g.IPv6 {
		listen = "::"
	}
	config["listeners"] = []any{catalog.Config{
		"name": "mimox-gateway", "type": "redir", "port": g.RedirPort, "listen": listen,
	}}
	if g.TProxyPort != 0 {
		config["listeners"] = append(config["listeners"].([]any), catalog.Config{"name": "mimox-transparent", "type": "tproxy", "udp": true, "port": g.TProxyPort, "listen": listen})
	}
	if g.Tun {
		config["tun"] = catalog.Config{"enable": true, "device": "mx-tun", "stack": g.Stack, "mtu": g.MTU, "auto-route": false, "auto-redirect": false, "auto-detect-interface": false, "dns-hijack": []any{}}
	}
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
	dns["listen"] = net.JoinHostPort(listen, fmt.Sprint(g.DNSPort))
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
