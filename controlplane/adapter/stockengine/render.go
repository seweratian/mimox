package stockengine

import (
	"context"
	"crypto/rand"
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
	controller   string
	secret       string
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

func render(ctx context.Context, candidate session.Candidate, gateway *Gateway) (_ *rendered, err error) {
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
	mixed, err := r.reserve(ctx, true)
	if err != nil {
		return nil, err
	}
	controller, err := r.reserve(ctx, false)
	if err != nil {
		return nil, err
	}
	r.mixed, r.controller = mixed, address(controller)
	if r.secret, err = randomToken(32); err != nil {
		return nil, err
	}
	r.bindings["managed.mixed-port"] = mixed
	for _, extra := range []string{"managed.port", "managed.socks-port", "managed.authentication"} {
		if _, exists := r.bindings[extra]; exists {
			r.bindings[extra] = nil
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

	// This user-mode adapter owns one loopback data listener and one local
	// controller. Drop other inbound families and any imported management keys.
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
	config["external-controller"] = r.controller
	config["secret"] = r.secret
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
	if profile, ok := config["profile"].(catalog.Config); ok {
		// Controller readback against the captured choices is the only restore
		// source. The upstream cache can contain a different deployment's choices.
		profile["store-selected"] = false
	}
	r.mihomo, err = yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode mihomo configuration: %w", err)
	}
	return r, nil
}

func (r *rendered) reserve(ctx context.Context, udp bool) (int, error) {
	dial := &net.ListenConfig{}
	for i := 0; i < 16; i++ {
		l, err := dial.Listen(ctx, "tcp4", address(0))
		if err != nil {
			return 0, fmt.Errorf("allocate loopback TCP port: %w", err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		if !udp {
			r.reservations = append(r.reservations, l)
			return port, nil
		}
		packet, err := dial.ListenPacket(ctx, "udp4", address(port))
		if err == nil {
			r.reservations = append(r.reservations, l, packet)
			return port, nil
		}
		if closeErr := l.Close(); closeErr != nil {
			return 0, errors.Join(err, closeErr)
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
	}
	return 0, errors.New("allocate shared TCP and UDP loopback port")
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
