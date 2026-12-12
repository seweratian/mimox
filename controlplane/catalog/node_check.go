package catalog

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// FrontProxyKey is the extension field for a front proxy embedded in a
// node: {type: http|socks5, server, port, username?, password?, tls?}. The
// compiler expands it into a hidden outbound that the node dials through.
const FrontProxyKey = "x-front-proxy"

// CheckNodeSpec rejects a native node the user saves or imports by hand
// when its protocol, transport and security layer do not go together or a
// key, address or bound is malformed. Which engine runs it is the policy's
// question. Messages name fields, never their values.
func CheckNodeSpec(spec Config) error {
	name, _ := spec["name"].(string)
	proto, _ := spec["type"].(string)
	if strings.TrimSpace(name) == "" {
		return errors.New("node name is required")
	}
	switch proto {
	case "vless", "vmess", "trojan", "ss", "hysteria2", "tuic", "anytls", "wireguard", "openvpn", "socks5", "http":
	default:
		return errors.New("unsupported node type")
	}
	if err := checkEndpoint(spec); err != nil {
		return err
	}
	if spec["ports"] != nil && proto != "hysteria2" {
		return fmt.Errorf("%s does not support port hopping", proto)
	}
	if spec["dialer-proxy"] != nil && spec[FrontProxyKey] != nil {
		return errors.New("a node has either dialer-proxy or an embedded front proxy, not both")
	}
	if raw, ok := spec["dialer-proxy"]; ok {
		if s, isText := raw.(string); !isText || strings.TrimSpace(s) == "" {
			return errors.New("dialer-proxy must name a node or group")
		}
	}
	if spec[FrontProxyKey] != nil {
		if err := checkFrontProxy(spec[FrontProxyKey]); err != nil {
			return err
		}
	}
	if err := checkLayers(proto, spec); err != nil {
		return err
	}
	if err := checkTLSFields(spec); err != nil {
		return err
	}
	switch proto {
	case "vless", "vmess", "tuic":
		if !uuidPattern.MatchString(configString(spec, "uuid")) {
			return errors.New("uuid is not a UUID")
		}
		if proto == "tuic" && configString(spec, "password") == "" && configString(spec, "token") == "" {
			return errors.New("password is required")
		}
	case "trojan", "anytls", "hysteria2":
		if configString(spec, "password") == "" {
			return errors.New("password is required")
		}
	case "ss":
		return checkShadowsocks(spec)
	case "wireguard":
		return checkWireGuard(spec)
	case "openvpn":
		return CheckOpenVPN(spec)
	}
	if proto == "hysteria2" {
		return checkHysteria2(spec)
	}
	return nil
}

var (
	uuidPattern  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	shortID      = regexp.MustCompile(`^(?:[0-9a-fA-F]{2}){0,8}$`)
	certPin      = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	hopInterval  = regexp.MustCompile(`^([0-9]+)(?:-([0-9]+))?$`)
	portSpecPart = regexp.MustCompile(`^([0-9]+)(?:-([0-9]+))?$`)
	bandwidth    = regexp.MustCompile(`(?i)^[0-9]+(?:\.[0-9]+)?\s*(?:[kmgt]?(?:bps|b)?)?$`)
)

func checkEndpoint(spec Config) error {
	server, _ := spec["server"].(string)
	if strings.TrimSpace(server) == "" || strings.ContainsAny(server, "/?#@ \t\r\n") {
		return errors.New("server is not a host name or address")
	}
	port, ok := configInt(spec["port"])
	if !ok || port < 1 || port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

func configInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), n == float64(int64(n))
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	}
	return 0, false
}

// checkLayers is the protocol × transport × security matrix mihomo and
// Xray agree on (1.0.x node_builder): VLESS/VMess/Trojan carry transports,
// REALITY only over tcp, grpc and xhttp and never for VMess, Trojan always
// TLS, vision only for VLESS over raw TCP with TLS or REALITY. Protocols
// with their own transport take none of these fields.
func checkLayers(proto string, spec Config) error {
	network := strings.ToLower(configString(spec, "network"))
	reality := spec["reality-opts"] != nil
	carrier := proto == "vless" || proto == "vmess" || proto == "trojan"
	if !carrier {
		if network != "" && network != "tcp" {
			return fmt.Errorf("%s does not take a transport", proto)
		}
		if reality {
			return fmt.Errorf("%s does not support REALITY", proto)
		}
		if spec["flow"] != nil {
			return fmt.Errorf("%s does not support flow", proto)
		}
		if spec["tls"] == true && proto != "http" && proto != "socks5" {
			return fmt.Errorf("%s does not take a tls switch", proto)
		}
		return nil
	}
	switch network {
	case "", "tcp", "ws", "grpc", "http", "h2", "xhttp":
	default:
		return errors.New("unknown transport")
	}
	if proto == "trojan" && (network == "http" || network == "h2") {
		return errors.New("trojan does not support the HTTP disguise or h2")
	}
	if reality {
		if proto == "vmess" {
			return errors.New("vmess does not support REALITY")
		}
		if network != "" && network != "tcp" && network != "grpc" && network != "xhttp" {
			return errors.New("REALITY runs only over tcp, grpc or xhttp")
		}
		opts, _ := spec["reality-opts"].(Config)
		if err := checkRealityKey(configString(opts, "public-key")); err != nil {
			return err
		}
		if !shortID.MatchString(configString(opts, "short-id")) {
			return errors.New("REALITY short-id must be up to 16 hex digits of even length")
		}
		sni := "servername"
		if proto == "trojan" {
			sni = "sni"
		}
		if configString(spec, sni) == "" {
			return errors.New("REALITY needs an SNI")
		}
		if spec["ech-opts"] != nil {
			return errors.New("ECH does not go with REALITY")
		}
	}
	if proto == "trojan" && spec["tls"] == false {
		return errors.New("trojan always uses TLS")
	}
	if flow := configString(spec, "flow"); flow != "" {
		secure := reality || spec["tls"] == true
		if proto != "vless" || (network != "" && network != "tcp") || !secure {
			return errors.New("flow (vision) needs VLESS over TCP with TLS or REALITY")
		}
		if flow != "xtls-rprx-vision" {
			return errors.New("unknown flow")
		}
	}
	if spec["xhttp-opts"] != nil && network != "xhttp" {
		return errors.New("xhttp-opts needs the xhttp transport")
	}
	return nil
}

func checkRealityKey(raw string) error {
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	if err != nil || len(key) != 32 {
		return errors.New("REALITY public-key must be a 32-byte base64url key")
	}
	return nil
}

func checkTLSFields(spec Config) error {
	if pin := configString(spec, "fingerprint"); pin != "" && !certPin.MatchString(strings.ReplaceAll(pin, ":", "")) {
		return errors.New("certificate fingerprint must be a SHA-256 hex digest")
	}
	if raw, ok := spec["ech-opts"]; ok {
		opts, isMap := raw.(Config)
		if !isMap {
			return errors.New("ech-opts must be a mapping")
		}
		if enabled, set := opts["enable"]; set && enabled != true && enabled != false {
			return errors.New("ech-opts.enable must be a boolean")
		}
	}
	return nil
}

func checkFrontProxy(raw any) error {
	front, ok := raw.(Config)
	if !ok {
		return errors.New("x-front-proxy must be a mapping")
	}
	kind := configString(front, "type")
	if kind != "http" && kind != "socks5" {
		return errors.New("x-front-proxy type must be http or socks5")
	}
	for key := range front {
		switch key {
		case "type", "server", "port", "username", "password":
		case "tls":
			if kind != "http" {
				return errors.New("x-front-proxy tls is only for an HTTP front proxy")
			}
			if _, isBool := front[key].(bool); !isBool {
				return errors.New("x-front-proxy tls must be a boolean")
			}
		default:
			return errors.New("x-front-proxy has an unknown field")
		}
	}
	if err := checkEndpoint(front); err != nil {
		return fmt.Errorf("x-front-proxy: %w", err)
	}
	return nil
}

var shadowsocksCiphers = []string{
	"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
	"aes-128-gcm", "aes-192-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305", "none",
}

func checkShadowsocks(spec Config) error {
	cipher := configString(spec, "cipher")
	if !slices.Contains(shadowsocksCiphers, cipher) {
		return errors.New("unsupported Shadowsocks cipher")
	}
	password := configString(spec, "password")
	if cipher != "none" && password == "" {
		return errors.New("password is required")
	}
	if strings.HasPrefix(cipher, "2022-") {
		size := 32
		if strings.Contains(cipher, "128") {
			size = 16
		}
		for _, part := range strings.Split(password, ":") {
			key, err := base64.StdEncoding.DecodeString(part)
			if err != nil || len(key) != size {
				return fmt.Errorf("%s password must be base64 of a %d-byte key", cipher, size)
			}
		}
	}
	plugin, hasPlugin := spec["plugin"]
	if !hasPlugin {
		if spec["plugin-opts"] != nil {
			return errors.New("plugin-opts needs a plugin")
		}
		return nil
	}
	opts, _ := spec["plugin-opts"].(Config)
	switch plugin {
	case "obfs":
		if mode := configString(opts, "mode"); mode != "http" && mode != "tls" {
			return errors.New("obfs mode must be http or tls")
		}
	case "v2ray-plugin":
		if mode := configString(opts, "mode"); mode != "" && mode != "websocket" {
			return errors.New("v2ray-plugin mode must be websocket")
		}
	case "shadow-tls":
		if configString(opts, "host") == "" {
			return errors.New("shadow-tls needs a host")
		}
	default:
		return errors.New("unsupported Shadowsocks plugin")
	}
	return nil
}

func checkHysteria2(spec Config) error {
	if ports := configString(spec, "ports"); ports != "" && !validPortSpec(ports) {
		return errors.New("hysteria2 ports must look like 20000-30000 or 443,8443")
	} else if spec["ports"] != nil && ports == "" {
		return errors.New("hysteria2 ports must be text")
	}
	if raw, ok := spec["hop-interval"]; ok {
		s, isText := raw.(string)
		m := hopInterval.FindStringSubmatch(s)
		if !isText || m == nil {
			return errors.New("hysteria2 hop-interval must be text such as \"30\" or \"30-60\"")
		}
		low, _ := strconv.Atoi(m[1])
		if low < 5 || m[2] != "" && mustAtoi(m[2]) < low {
			return errors.New("hysteria2 hop-interval must be at least 5 seconds")
		}
		if spec["ports"] == nil {
			return errors.New("hysteria2 hop-interval needs ports")
		}
	}
	if obfs := configString(spec, "obfs"); obfs != "" {
		if obfs != "salamander" {
			return errors.New("hysteria2 obfs must be salamander")
		}
		if len(configString(spec, "obfs-password")) < 4 {
			return errors.New("salamander obfs-password must be at least 4 bytes")
		}
	}
	for _, key := range []string{"up", "down"} {
		raw, ok := spec[key]
		if !ok {
			continue
		}
		var s string
		switch v := raw.(type) {
		case string:
			s = strings.TrimSpace(v)
		case int64, float64:
			s = fmt.Sprint(v)
		}
		if !bandwidth.MatchString(s) {
			return fmt.Errorf("hysteria2 %s must look like 100 or \"100 Mbps\"", key)
		}
	}
	return nil
}

func mustAtoi(s string) int { n, _ := strconv.Atoi(s); return n }

func validPortSpec(s string) bool {
	for _, part := range strings.Split(s, ",") {
		m := portSpecPart.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			return false
		}
		low := mustAtoi(m[1])
		high := low
		if m[2] != "" {
			high = mustAtoi(m[2])
		}
		if low < 1 || high > 65535 || high < low {
			return false
		}
	}
	return true
}

var amneziaKeys = []string{"jc", "jmin", "jmax", "s1", "s2", "h1", "h2", "h3", "h4"}

func checkWireGuard(spec Config) error {
	for _, key := range []string{"private-key", "public-key"} {
		if _, err := wireGuardKey(configString(spec, key)); err != nil {
			return fmt.Errorf("%s must be a 32-byte base64 WireGuard key", key)
		}
	}
	if raw := configString(spec, "pre-shared-key"); raw != "" || spec["pre-shared-key"] != nil {
		if _, err := wireGuardKey(raw); err != nil {
			return errors.New("pre-shared-key must be a 32-byte base64 WireGuard key")
		}
	}
	if spec["peers"] != nil {
		return errors.New("WireGuard with several peers is not supported here")
	}
	found := false
	for _, f := range []struct {
		key string
		v6  bool
	}{{"ip", false}, {"ipv6", true}} {
		raw, ok := spec[f.key]
		if !ok {
			continue
		}
		s, _ := raw.(string)
		addr, err := wireGuardAddress(s)
		if err != nil || addr.Is6() != f.v6 || addr.Is4In6() {
			return fmt.Errorf("%s is not an interface address of its family", f.key)
		}
		found = true
	}
	if !found {
		return errors.New("WireGuard needs an IPv4 or IPv6 interface address")
	}
	if raw, ok := spec["mtu"]; ok {
		if mtu, isInt := configInt(raw); !isInt || mtu < 576 || mtu > 9000 {
			return errors.New("WireGuard mtu must be between 576 and 9000")
		}
	}
	if raw, ok := spec["reserved"]; ok {
		list, _ := raw.([]any)
		if len(list) != 3 {
			return errors.New("reserved must be three bytes")
		}
		for _, b := range list {
			if n, isInt := configInt(b); !isInt || n < 0 || n > 255 {
				return errors.New("reserved must be three bytes")
			}
		}
	}
	for _, cidr := range listOfText(spec["allowed-ips"]) {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return errors.New("allowed-ips must be CIDR prefixes")
		}
	}
	if raw, ok := spec["ip-version"]; ok && raw != "ipv4" && raw != "ipv6" && raw != "dual" && raw != "ipv4-prefer" && raw != "ipv6-prefer" {
		return errors.New("unknown ip-version")
	}
	if raw, ok := spec["amnezia-wg-option"]; ok {
		opts, isMap := raw.(Config)
		if !isMap || len(opts) == 0 {
			return errors.New("amnezia-wg-option must be a mapping")
		}
		for key, v := range opts {
			if !slices.Contains(amneziaKeys, key) {
				return errors.New("amnezia-wg-option has an unknown field")
			}
			if n, isInt := configInt(v); !isInt || n < 0 {
				return fmt.Errorf("amnezia-wg-option %s must be a whole number", key)
			}
		}
	}
	return nil
}

func listOfText(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, _ := item.(string)
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

var (
	openVPNCiphers = []string{"AES-256-GCM", "AES-128-GCM", "AES-192-GCM", "CHACHA20-POLY1305", "AES-256-CBC", "AES-128-CBC", "AES-192-CBC"}
	openVPNAuths   = []string{"SHA256", "SHA512", "SHA384", "SHA1", "MD5"}
	staticKeyHex   = regexp.MustCompile(`^[0-9a-fA-F]{512}$`)
	tlsCryptV2Body = regexp.MustCompile(`-----BEGIN OpenVPN tls-crypt-v2 client key-----([\s\S]*?)-----END OpenVPN tls-crypt-v2 client key-----`)
)

// CheckOpenVPN checks a native mihomo OpenVPN outbound: inline PEM
// material, one control-channel key of the right format, and supported
// ciphers. Errors never quote the key material.
func CheckOpenVPN(spec Config) error {
	if proto := configString(spec, "proto"); proto != "" && proto != "udp" && proto != "tcp" {
		return errors.New("OpenVPN proto must be udp or tcp")
	}
	if !looksLikePEM(configString(spec, "ca")) {
		return errors.New("OpenVPN needs an inline PEM CA certificate")
	}
	cert, key := configString(spec, "cert"), configString(spec, "key")
	if (cert == "") != (key == "") {
		return errors.New("OpenVPN client cert and key go together")
	}
	if cert != "" && (!looksLikePEM(cert) || !looksLikePEM(key)) {
		return errors.New("OpenVPN client cert or key is not PEM")
	}
	if cert == "" && configString(spec, "username") == "" {
		return errors.New("OpenVPN needs a username or a client certificate")
	}
	var control []string
	for _, kind := range []string{"tls-auth", "tls-crypt", "tls-crypt-v2"} {
		if spec[kind] != nil {
			control = append(control, kind)
		}
	}
	if len(control) > 1 {
		return errors.New("only one of tls-auth, tls-crypt and tls-crypt-v2 can be set")
	}
	if len(control) == 1 {
		if err := checkControlKey(control[0], configString(spec, control[0])); err != nil {
			return err
		}
	}
	if dir, ok := spec["key-direction"]; ok {
		if len(control) == 0 || control[0] != "tls-auth" {
			return errors.New("key-direction is only for tls-auth")
		}
		if d := fmt.Sprint(dir); d != "0" && d != "1" {
			return errors.New("key-direction must be 0 or 1")
		}
	}
	if c := configString(spec, "cipher"); c != "" && !slices.Contains(openVPNCiphers, c) {
		return errors.New("unsupported OpenVPN cipher")
	}
	if raw, ok := spec["data-ciphers"]; ok {
		list := listOfText(raw)
		if len(list) == 0 {
			return errors.New("data-ciphers must be a list")
		}
		for _, c := range list {
			if !slices.Contains(openVPNCiphers, c) {
				return errors.New("unsupported OpenVPN data cipher")
			}
		}
	}
	if a := configString(spec, "auth"); a != "" && !slices.Contains(openVPNAuths, a) {
		return errors.New("unsupported OpenVPN auth digest")
	}
	if raw, ok := spec["mtu"]; ok {
		if mtu, isInt := configInt(raw); !isInt || mtu < 576 || mtu > 9000 {
			return errors.New("OpenVPN mtu must be between 576 and 9000")
		}
	}
	return nil
}

func looksLikePEM(s string) bool {
	return strings.Contains(s, "-----BEGIN ") && strings.Contains(s, "-----END ")
}

func checkControlKey(kind, key string) error {
	key = strings.TrimSpace(key)
	if kind == "tls-crypt-v2" {
		m := tlsCryptV2Body.FindStringSubmatch(key)
		if m != nil {
			body := strings.Join(strings.Fields(m[1]), "")
			if decoded, err := base64.StdEncoding.DecodeString(body); err == nil && len(decoded) > 256 {
				return nil
			}
		}
		return errors.New("tls-crypt-v2 key must be an OpenVPN tls-crypt-v2 client key PEM")
	}
	var hex strings.Builder
	for line := range strings.SplitSeq(strings.ReplaceAll(key, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-----BEGIN OpenVPN Static key") ||
			strings.HasPrefix(line, "-----END OpenVPN Static key") {
			continue
		}
		hex.WriteString(line)
	}
	if !staticKeyHex.MatchString(hex.String()) {
		return fmt.Errorf("%s key must be an OpenVPN Static key V1 (256 bytes of hex)", kind)
	}
	return nil
}
