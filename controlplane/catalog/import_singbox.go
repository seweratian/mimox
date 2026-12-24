package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var singboxNodeTypes = []string{"vless", "vmess", "trojan", "shadowsocks", "hysteria2", "tuic", "anytls", "wireguard", "socks", "http"}

// parseSingboxConfig converts the proxy outbounds (and WireGuard
// endpoints) of a sing-box config into native nodes. Selectors, direct,
// block, dns and the like are skipped; an outbound that cannot be read
// becomes a warning naming its position and tag.
func parseSingboxConfig(items []any) ([]SubscriptionNode, []string) {
	var nodes []SubscriptionNode
	var warnings []string
	taken := map[string]bool{}
	for i, raw := range items {
		o, ok := raw.(Config)
		if !ok {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(configString(o, "type")))
		if !slices.Contains(singboxNodeTypes, kind) {
			continue
		}
		tag := strings.TrimSpace(configString(o, "tag"))
		label := fmt.Sprintf("outbound %d (%s)", i+1, kind)
		name := tag
		if name == "" {
			name = fmt.Sprintf("%s %d", strings.ToUpper(kind), i+1)
		}
		spec, err := singboxOutbound(o, kind)
		if err != nil {
			warnings = append(warnings, label+": "+err.Error())
			continue
		}
		spec["name"] = uniqueName(taken, name)
		nodes = append(nodes, nativeSubscriptionNode(spec, nil))
	}
	return nodes, warnings
}

func sbText(o Config, key string) string {
	switch v := o[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return ""
}

func sbInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), n == float64(int64(n))
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	}
	return 0, false
}

func sbRequire(o Config, key string) (string, error) {
	if s := sbText(o, key); s != "" {
		return s, nil
	}
	return "", errors.New("missing " + key)
}

func sbPort(o Config, key string) (int64, error) {
	if p, ok := sbInt(o[key]); ok && p >= 1 && p <= 65535 {
		return p, nil
	}
	return 0, errors.New("missing or invalid " + key)
}

func sbList(v any) []any {
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			return []any{s}
		}
	case []any:
		var out []any
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

var sbDuration = regexp.MustCompile(`^([0-9]+)\s*([smh]?)$`)

func sbSeconds(v any) (int64, bool) {
	if n, ok := sbInt(v); ok {
		return n, true
	}
	s, _ := v.(string)
	m := sbDuration.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, false
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	switch m[2] {
	case "m":
		n *= 60
	case "h":
		n *= 3600
	}
	return n, true
}

func sbMilliseconds(v any) (int64, error) {
	if n, ok := sbSeconds(v); ok {
		return n * 1000, nil
	}
	s, _ := v.(string)
	d, err := time.ParseDuration(strings.TrimSpace(s))
	return d.Milliseconds(), err
}

func singboxOutbound(o Config, kind string) (Config, error) {
	udp := !strings.EqualFold(configString(o, "network"), "tcp")
	m := Config{}
	endpoint := func() error {
		server, err := sbRequire(o, "server")
		if err != nil {
			return err
		}
		port, err := sbPort(o, "server_port")
		if err != nil {
			return err
		}
		m["server"], m["port"] = server, port
		return nil
	}
	var err error
	switch kind {
	case "vless", "vmess":
		if err = endpoint(); err != nil {
			return nil, err
		}
		if m["uuid"], err = sbRequire(o, "uuid"); err != nil {
			return nil, err
		}
		m["type"], m["udp"] = kind, udp
		if kind == "vless" {
			copyNonempty(m, "flow", sbText(o, "flow"))
		} else {
			alter, _ := sbInt(o["alter_id"])
			m["alterId"], m["cipher"] = alter, fallbackString(sbText(o, "security"), "auto")
		}
		copyNonempty(m, "packet-encoding", sbText(o, "packet_encoding"))
		if err = singboxTLS(o, m, "servername", false); err == nil {
			err = singboxTransport(o, m)
		}
	case "trojan":
		if err = endpoint(); err != nil {
			return nil, err
		}
		if m["password"], err = sbRequire(o, "password"); err != nil {
			return nil, err
		}
		m["type"], m["udp"] = "trojan", udp
		if err = singboxTLS(o, m, "sni", true); err == nil {
			err = singboxTransport(o, m)
		}
	case "shadowsocks":
		if err = endpoint(); err != nil {
			return nil, err
		}
		if m["cipher"], err = sbRequire(o, "method"); err != nil {
			return nil, err
		}
		m["type"], m["password"], m["udp"] = "ss", sbText(o, "password"), udp
		if plugin := sbText(o, "plugin"); plugin != "" {
			if err := singboxSSPlugin(m, plugin, sbText(o, "plugin_opts")); err != nil {
				return nil, err
			}
		}
		if uot, _ := o["udp_over_tcp"].(Config); o["udp_over_tcp"] == true || uot["enabled"] == true {
			m["udp-over-tcp"] = true
		}
	case "hysteria2":
		err = singboxHysteria2(o, m)
	case "tuic":
		if err = endpoint(); err != nil {
			return nil, err
		}
		if m["uuid"], err = sbRequire(o, "uuid"); err != nil {
			return nil, err
		}
		m["type"], m["password"] = "tuic", sbText(o, "password")
		copyNonempty(m, "congestion-controller", sbText(o, "congestion_control"))
		copyNonempty(m, "udp-relay-mode", sbText(o, "udp_relay_mode"))
		if o["zero_rtt_handshake"] == true {
			m["reduce-rtt"] = true
		}
		if raw, present := o["heartbeat"]; present {
			// mihomo's heartbeat-interval is a number of milliseconds.
			if m["heartbeat-interval"], err = sbMilliseconds(raw); err != nil {
				return nil, errors.New("invalid heartbeat")
			}
		}
		err = singboxTLS(o, m, "sni", true)
	case "anytls":
		if err = endpoint(); err != nil {
			return nil, err
		}
		if m["password"], err = sbRequire(o, "password"); err != nil {
			return nil, err
		}
		m["type"], m["udp"] = "anytls", udp
		if n, ok := sbSeconds(o["idle_session_check_interval"]); ok {
			m["idle-session-check-interval"] = n
		}
		if n, ok := sbSeconds(o["idle_session_timeout"]); ok {
			m["idle-session-timeout"] = n
		}
		if n, ok := sbInt(o["min_idle_session"]); ok {
			m["min-idle-session"] = n
		}
		err = singboxTLS(o, m, "sni", true)
	case "wireguard":
		err = singboxWireGuard(o, m)
	case "socks", "http":
		if err = endpoint(); err != nil {
			return nil, err
		}
		copyNonempty(m, "username", sbText(o, "username"))
		copyNonempty(m, "password", sbText(o, "password"))
		if kind == "socks" {
			m["type"], m["udp"] = "socks5", udp
		} else {
			m["type"] = "http"
			err = singboxTLS(o, m, "sni", false)
		}
	}
	if err != nil {
		return nil, err
	}
	if detour := sbText(o, "detour"); detour != "" {
		m["dialer-proxy"] = detour
	}
	return m, nil
}

func singboxSSPlugin(m Config, plugin, raw string) error {
	opts := Config{}
	for _, part := range strings.Split(raw, ";") {
		key, value, hasValue := strings.Cut(strings.TrimSpace(part), "=")
		switch {
		case key == "":
		case hasValue:
			opts[key] = strings.TrimSpace(value)
		default:
			opts[key] = true
		}
	}
	switch plugin {
	case "obfs-local", "simple-obfs":
		mode := configString(opts, "obfs")
		if mode != "http" && mode != "tls" {
			return errors.New("obfs plugin mode must be http or tls")
		}
		native := Config{"mode": mode}
		copyNonempty(native, "host", configString(opts, "obfs-host"))
		m["plugin"], m["plugin-opts"] = "obfs", native
	case "v2ray-plugin":
		native := Config{"mode": "websocket"}
		copyNonempty(native, "host", configString(opts, "host"))
		copyNonempty(native, "path", configString(opts, "path"))
		if opts["tls"] == true {
			native["tls"] = true
		}
		m["plugin"], m["plugin-opts"] = "v2ray-plugin", native
	default:
		return errors.New("unsupported Shadowsocks plugin")
	}
	return nil
}

func singboxHysteria2(o Config, m Config) error {
	server, err := sbRequire(o, "server")
	if err != nil {
		return err
	}
	var ports []string
	switch v := o["server_ports"].(type) {
	case string:
		ports = []string{v}
	case []any:
		for _, p := range v {
			if s, ok := p.(string); ok {
				ports = append(ports, s)
			}
		}
	}
	for i, p := range ports {
		ports[i] = strings.ReplaceAll(strings.TrimSpace(p), ":", "-")
	}
	hop := strings.Join(ports, ",")
	port, ok := sbInt(o["server_port"])
	if !ok && hop != "" {
		first, _, _ := strings.Cut(strings.SplitN(hop, ",", 2)[0], "-")
		port, ok = sbInt(first)
	}
	if !ok || port < 1 || port > 65535 {
		return errors.New("missing or invalid server_port")
	}
	if m["password"], err = sbRequire(o, "password"); err != nil {
		return err
	}
	m["type"], m["server"], m["port"] = "hysteria2", server, port
	if hop != "" {
		if !validPortSpec(hop) {
			return errors.New("invalid server_ports")
		}
		m["ports"] = hop
	}
	if raw, present := o["hop_interval"]; present {
		seconds, ok := sbSeconds(raw)
		if !ok {
			return errors.New("invalid hop_interval")
		}
		// mihomo's hop-interval is text ("30" or "30-60").
		m["hop-interval"] = strconv.FormatInt(seconds, 10)
	}
	for _, f := range [][2]string{{"up_mbps", "up"}, {"down_mbps", "down"}} {
		if n, ok := sbInt(o[f[0]]); ok && n > 0 {
			m[f[1]] = strconv.FormatInt(n, 10) + " Mbps"
		}
	}
	if obfs, ok := o["obfs"].(Config); ok && configString(obfs, "type") != "" {
		m["obfs"] = configString(obfs, "type")
		copyNonempty(m, "obfs-password", configString(obfs, "password"))
	}
	return singboxTLS(o, m, "sni", true)
}

func singboxWireGuard(o Config, m Config) error {
	var peer Config
	if peers, _ := o["peers"].([]any); len(peers) > 0 {
		peer, _ = peers[0].(Config)
		if len(peers) > 1 {
			return errors.New("WireGuard with several peers is not supported")
		}
	}
	server := fallbackString(sbText(o, "server"), fallbackString(sbText(peer, "address"), sbText(peer, "server")))
	port, ok := sbInt(o["server_port"])
	if !ok {
		port, ok = sbInt(peer["port"])
	}
	if server == "" || !ok || port < 1 || port > 65535 {
		return errors.New("missing WireGuard server or port")
	}
	private, err := wireGuardKey(sbText(o, "private_key"))
	if err != nil {
		return errors.New("private_key is not a 32-byte base64 key")
	}
	public, err := wireGuardKey(fallbackString(sbText(o, "peer_public_key"), sbText(peer, "public_key")))
	if err != nil {
		return errors.New("peer public_key is not a 32-byte base64 key")
	}
	m["type"], m["server"], m["port"], m["private-key"], m["public-key"], m["udp"] = "wireguard", server, port, private, public, true
	if raw := fallbackString(sbText(o, "pre_shared_key"), sbText(peer, "pre_shared_key")); raw != "" {
		psk, err := wireGuardKey(raw)
		if err != nil {
			return errors.New("pre_shared_key is not a 32-byte base64 key")
		}
		m["pre-shared-key"] = psk
	}
	addresses := sbList(o["local_address"])
	if addresses == nil {
		addresses = sbList(o["address"])
	}
	for _, raw := range addresses {
		addr, err := wireGuardAddress(raw.(string))
		if err != nil {
			return errors.New("local_address is not an IP prefix")
		}
		key := "ip"
		if addr.Is6() && !addr.Is4In6() {
			key = "ipv6"
		}
		if m[key] == nil {
			m[key] = addr.Unmap().String()
		}
	}
	if m["ip"] == nil && m["ipv6"] == nil {
		return errors.New("missing WireGuard local_address")
	}
	allowed := sbList(peer["allowed_ips"])
	if allowed == nil {
		return errors.New("missing WireGuard allowed_ips")
	}
	m["allowed-ips"] = allowed
	reserved := o["reserved"]
	if reserved == nil {
		reserved = peer["reserved"]
	}
	if list, ok := reserved.([]any); ok && len(list) > 0 {
		if len(list) != 3 {
			return errors.New("reserved must be three bytes")
		}
		out := make([]any, 3)
		for i, b := range list {
			n, ok := sbInt(b)
			if !ok || n < 0 || n > 255 {
				return errors.New("reserved must be three bytes")
			}
			out[i] = n
		}
		m["reserved"] = out
	}
	if mtu, ok := sbInt(o["mtu"]); ok && mtu > 0 {
		m["mtu"] = mtu
	}
	return nil
}

// singboxTLS maps sing-box's tls block: SNI, insecure, ALPN, uTLS,
// REALITY and ECH. implicit protocols always use TLS and take no switch.
func singboxTLS(o, m Config, sniKey string, implicit bool) error {
	tls, ok := o["tls"].(Config)
	if !ok {
		return nil
	}
	if !(tls["enabled"] == true || implicit && tls["enabled"] != false) {
		return nil
	}
	if !implicit {
		m["tls"] = true
	}
	copyNonempty(m, sniKey, sbText(tls, "server_name"))
	if tls["insecure"] == true {
		m["skip-cert-verify"] = true
	}
	if alpn := sbList(tls["alpn"]); alpn != nil {
		m["alpn"] = alpn
	}
	if utls, ok := tls["utls"].(Config); ok && utls["enabled"] != false {
		copyNonempty(m, "client-fingerprint", sbText(utls, "fingerprint"))
	}
	if reality, ok := tls["reality"].(Config); ok && reality["enabled"] == true {
		public := sbText(reality, "public_key")
		if public == "" {
			return errors.New("REALITY needs a public_key")
		}
		opts := Config{"public-key": public}
		copyNonempty(opts, "short-id", sbText(reality, "short_id"))
		m["reality-opts"] = opts
		return nil
	}
	if ech, ok := tls["ech"].(Config); ok && ech["enabled"] == true {
		opts := Config{"enable": true}
		var config string
		switch v := ech["config"].(type) {
		case []any:
			lines := make([]string, 0, len(v))
			for _, line := range v {
				s, _ := line.(string)
				lines = append(lines, s)
			}
			config = stripECH(strings.Join(lines, "\n"))
		case string:
			config = strings.TrimSpace(v)
			if strings.Contains(config, "-----BEGIN") {
				config = stripECH(config)
			}
		}
		copyNonempty(opts, "config", config)
		copyNonempty(opts, "query-server-name", sbText(ech, "query_server_name"))
		m["ech-opts"] = opts
	}
	return nil
}

// singboxTransport maps sing-box's V2Ray transport block. Its "http"
// transport is HTTP/2, mihomo's h2 network.
func singboxTransport(o, m Config) error {
	t, ok := o["transport"].(Config)
	if !ok {
		return nil
	}
	switch kind := strings.ToLower(sbText(t, "type")); kind {
	case "", "tcp":
	case "ws":
		m["network"] = "ws"
		opts := Config{}
		copyNonempty(opts, "path", sbText(t, "path"))
		if headers, ok := t["headers"].(Config); ok {
			native := Config{}
			for k, v := range headers {
				var value string
				if list := sbList(v); list != nil {
					parts := make([]string, len(list))
					for i, p := range list {
						parts[i] = p.(string)
					}
					value = strings.Join(parts, ",")
				}
				copyNonempty(native, k, value)
			}
			if len(native) > 0 {
				opts["headers"] = native
			}
		}
		if n, ok := sbInt(t["max_early_data"]); ok && n > 0 {
			opts["max-early-data"] = n
		}
		copyNonempty(opts, "early-data-header-name", sbText(t, "early_data_header_name"))
		if len(opts) > 0 {
			m["ws-opts"] = opts
		}
	case "httpupgrade":
		m["network"] = "ws"
		opts := Config{"v2ray-http-upgrade": true}
		copyNonempty(opts, "path", sbText(t, "path"))
		if host := sbText(t, "host"); host != "" {
			opts["headers"] = Config{"Host": host}
		}
		m["ws-opts"] = opts
	case "grpc":
		m["network"] = "grpc"
		if name := sbText(t, "service_name"); name != "" {
			m["grpc-opts"] = Config{"grpc-service-name": name}
		}
	case "http":
		m["network"] = "h2"
		opts := Config{}
		if host := sbList(t["host"]); host != nil {
			opts["host"] = host
		}
		copyNonempty(opts, "path", sbText(t, "path"))
		if len(opts) > 0 {
			m["h2-opts"] = opts
		}
	default:
		return errors.New("unsupported transport " + kind)
	}
	return nil
}
