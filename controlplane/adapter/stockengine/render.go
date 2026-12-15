package stockengine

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
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

const loopback = "127.0.0.1"

type rendered struct {
	mihomo, xray []byte
	mixed        int
	excluded     []int
	controller   string
	secret       string
	privPort     int
	privUser     string
	privPass     string
	bindings     catalog.Config
	endpoints    []socksEndpoint
	reservations []io.Closer
}

func (r *rendered) close() error {
	var err error
	for _, reservation := range r.reservations {
		err = errors.Join(err, reservation.Close())
	}
	r.reservations = nil
	return err
}

func render(ctx context.Context, candidate session.Candidate, gateway *Gateway) (*rendered, error) {
	return renderWith(ctx, candidate, gateway, false, false)
}

func renderFor(ctx context.Context, candidate session.Candidate, gateway *Gateway, privilegedUpstream bool) (*rendered, error) {
	return renderWith(ctx, candidate, gateway, false, privilegedUpstream)
}

// Hosted is a deployment rendered for a platform host that runs the stock
// engines in its own process, such as the Android VpnService.
type Hosted struct {
	Mihomo, Xray []byte
	MixedPort    int
	// Secret protects the controller the host opens on its private socket.
	Secret   string
	Bindings catalog.Config
}

// RenderHosted renders candidate without a controller listener: the host
// injects its private controller socket, the secret and its TUN descriptor
// at start, as the stock engine's managed options allow. The loopback ports
// are released on return, as Prepare releases them before Activate.
func RenderHosted(ctx context.Context, candidate session.Candidate) (Hosted, error) {
	r, err := renderWith(ctx, candidate, nil, true, false)
	if err != nil {
		return Hosted{}, err
	}
	if err := r.close(); err != nil {
		return Hosted{}, err
	}
	return Hosted{Mihomo: r.mihomo, Xray: r.xray, MixedPort: r.mixed, Secret: r.secret, Bindings: r.bindings}, nil
}

func renderWith(ctx context.Context, candidate session.Candidate, gateway *Gateway, hosted, privilegedUpstream bool) (_ *rendered, err error) {
	if candidate.PlanID == "" || len(candidate.Unbound) != 0 {
		return nil, errors.New("semantic plan has missing or conflicting runtime bindings")
	}
	r := &rendered{bindings: maps.Clone(candidate.Bindings)}
	defer func() {
		if err != nil {
			err = errors.Join(err, r.close())
		}
	}()
	if _, ok := r.bindings["managed.mixed-port"]; !ok {
		return nil, errors.New("semantic plan has no mixed-port slot")
	}
	in := candidate.Inbounds
	r.excluded = []int{in.Mixed, in.HTTP, in.SOCKS}
	if gateway != nil {
		for _, port := range r.excluded {
			if port != 0 && (port == gateway.RedirPort || port == gateway.DNSPort) {
				return nil, errors.New("proxy port conflicts with gateway")
			}
		}
		r.excluded = append(r.excluded, gateway.RedirPort, gateway.DNSPort)
	}
	r.mixed = in.Mixed
	if r.mixed == 0 {
		r.mixed, err = r.reserve(ctx, true)
		if err != nil {
			return nil, err
		}
	}
	if !hosted {
		controller, err := r.reserve(ctx, false)
		if err != nil {
			return nil, err
		}
		r.controller = address(controller)
		if privilegedUpstream {
			port, err := r.reserve(ctx, true)
			if err != nil {
				return nil, err
			}
			user, err := randomToken(12)
			if err != nil {
				return nil, err
			}
			pass, err := randomToken(16)
			if err != nil {
				return nil, err
			}
			r.privPort, r.privUser, r.privPass = port, user, pass
		}
	}
	if r.secret, err = randomToken(32); err != nil {
		return nil, err
	}
	r.bindings["managed.mixed-port"] = r.mixed
	for slot, value := range (catalog.Config{"managed.port": in.HTTP, "managed.socks-port": in.SOCKS, "managed.authentication": nil}) {
		if _, exists := r.bindings[slot]; exists {
			r.bindings[slot] = value
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(candidate.Bindings)) {
		if !strings.HasPrefix(slot, "xray.") || !strings.HasSuffix(slot, ".port") {
			continue
		}
		stem := strings.TrimSuffix(slot, ".port")
		_, hasUser := r.bindings[stem+".user"]
		_, hasPassword := r.bindings[stem+".pass"]
		if !hasUser || !hasPassword {
			return nil, errors.New("Xray SOCKS account slots missing")
		}
		port, err := r.reserve(ctx, true)
		if err != nil {
			return nil, err
		}
		user, err := randomToken(16)
		if err != nil {
			return nil, err
		}
		password, err := randomToken(24)
		if err != nil {
			return nil, err
		}
		r.bindings[slot], r.bindings[stem+".user"], r.bindings[stem+".pass"] = port, user, password
		r.endpoints = append(r.endpoints, socksEndpoint{port: port, user: user, password: password})
	}
	plan := compiler.SemanticPlan{ID: candidate.PlanID, Body: candidate.Plan, Bindings: candidate.Bindings}
	config, err := plan.Materialize(r.bindings)
	if err != nil {
		return nil, fmt.Errorf("materialize runtime configuration: %w", err)
	}
	if plugin, ok := config["x-mimox-xray"]; ok {
		if err := markXrayOutbounds(plugin, gateway); err != nil {
			return nil, err
		}
		r.xray, err = json.MarshalIndent(plugin, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("encode Xray configuration: %w", err)
		}
		actual, err := readSocksEndpoints(r.xray)
		if err != nil {
			return nil, err
		}
		if len(actual) != len(r.endpoints) {
			return nil, errors.New("Xray inbounds do not match the bound SOCKS endpoints")
		}
		for _, endpoint := range actual {
			if !slices.Contains(r.endpoints, endpoint) {
				return nil, errors.New("Xray inbound escaped its owned SOCKS binding")
			}
		}
	} else if len(r.endpoints) != 0 {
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
	config["bind-address"] = loopback
	if !hosted {
		config["external-controller"] = r.controller
		config["secret"] = r.secret
	}
	config["mixed-port"] = r.mixed
	if dns, ok := config["dns"].(catalog.Config); ok {
		delete(dns, "listen")
	}
	if tun, ok := config["tun"].(catalog.Config); ok {
		tun["enable"] = false
	}
	if err := renderGateway(config, gateway); err != nil {
		return nil, err
	}
	if err := installInbounds(config, in, r.mixed); err != nil {
		return nil, err
	}
	if r.privPort != 0 {
		// Dedicated authenticated loopback SOCKS5 listener for the Windows
		// privileged service (mimox-svc); the unauthenticated mixed-port stays
		// untouched for desktop system proxy users.
		privListener := catalog.Config{
			"name":   "mimox-privileged-socks",
			"type":   "socks",
			"listen": loopback,
			"port":   r.privPort,
			"udp":    true,
			"users": []any{
				catalog.Config{"username": r.privUser, "password": r.privPass},
			},
		}
		if existing, ok := config["listeners"].([]any); ok {
			config["listeners"] = append(existing, privListener)
		} else {
			config["listeners"] = []any{privListener}
		}
	}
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
	config["profile"] = profile
	r.mihomo, err = yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode mihomo configuration: %w", err)
	}
	return r, nil
}

func (r *rendered) reserve(ctx context.Context, udp bool) (int, error) {
	// Fixed ports may still belong to the previous deployment. Skip them
	// during allocation and verify their availability only after it stops.
	for {
		port, held, err := reservePort(ctx, &net.ListenConfig{}, udp)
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

// reservePort binds a loopback port, on UDP as well when udp is set, and
// returns the sockets that hold it. For a shared port it alternates which
// protocol binds first: Windows excludes port ranges per protocol (Hyper-V,
// WinNAT), so a TCP port the system picks can sit in a UDP exclusion and
// the other way round. Every half that found its partner taken is kept
// open until the search ends, so the system never hands the same port back.
// Those exclusions are blocks of 100 ports in the dynamic range, and the
// system hands out ports from it in order, so it can keep picking from one
// block; the later attempts then pick at random below that range, which
// one step takes out of any block.
func reservePort(ctx context.Context, lc loopbackListener, udp bool) (int, []io.Closer, error) {
	if !udp {
		l, err := lc.Listen(ctx, "tcp4", address(0))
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
			if tcp, err = lc.Listen(ctx, "tcp4", address(port)); err == nil {
				if packet, err = lc.ListenPacket(ctx, "udp4", address(port)); err != nil {
					_ = tcp.Close() // a random port is not handed out again anyway
				}
			}
		} else if i%2 == 0 {
			if tcp, err = lc.Listen(ctx, "tcp4", address(0)); err == nil {
				port = tcp.Addr().(*net.TCPAddr).Port
				if packet, err = lc.ListenPacket(ctx, "udp4", address(port)); err != nil {
					held = append(held, tcp)
				}
			}
		} else {
			if packet, err = lc.ListenPacket(ctx, "udp4", address(0)); err == nil {
				port = packet.LocalAddr().(*net.UDPAddr).Port
				if tcp, err = lc.Listen(ctx, "tcp4", address(port)); err != nil {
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

func address(port int) string {
	return net.JoinHostPort(loopback, strconv.Itoa(port))
}

func randomToken(bytes int) (string, error) {
	data := make([]byte, bytes)
	if _, err := rand.Read(data); err != nil {
		return "", fmt.Errorf("generate private engine binding: %w", err)
	}
	return hex.EncodeToString(data), nil
}
