package catalog

import (
	"bytes"
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math"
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
func CheckNodeSpec(spec Config) error { return checkNode(spec, true) }

// checkNode is CheckNodeSpec; without runnable it lets a node lack the
// credentials the user still has to add (an imported .ovpn that asks for
// them), which is then stored for review and never run as it is.
func checkNode(spec Config, runnable bool) error {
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
	case "vless", "vmess":
		return checkUUID(spec)
	case "tuic":
		// TUIC v4 signs in with a token alone, v5 with a UUID and a password.
		if configString(spec, "token") != "" {
			return nil
		}
		if err := checkUUID(spec); err != nil {
			return err
		}
		if configString(spec, "password") == "" {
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
		return checkOpenVPN(spec, runnable)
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

func checkUUID(spec Config) error {
	if !uuidPattern.MatchString(configString(spec, "uuid")) {
		return errors.New("uuid is not a UUID")
	}
	return nil
}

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
// Xray agree on: VLESS/VMess/Trojan carry transports,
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
		case "type", "server", "port":
		case "username", "password":
			if _, isText := front[key].(string); !isText {
				return fmt.Errorf("x-front-proxy %s must be text", key)
			}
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

// patchKinds are the kinds of value an edit must keep on any node,
// including an upstream node the full matrix does not vouch for; nested
// fields go by dotted path. Fields not listed are the upstream's own.
var patchKinds = map[string]string{
	"name": "text", "uuid": "text", "password": "text", "username": "text", "cipher": "text", "sni": "text",
	"servername": "text", "client-fingerprint": "text", "flow": "text", "network": "text", "fingerprint": "text",
	"private-key": "text", "public-key": "text", "pre-shared-key": "text", "ip": "text", "ipv6": "text",
	"ca": "text", "cert": "text", "key": "text", "obfs": "text", "obfs-password": "text", "plugin": "text",
	"ports": "text", "hop-interval": "text", "dialer-proxy": "text",
	"tls": "bool", "udp": "bool", "skip-cert-verify": "bool", "tfo": "bool",
	"alpn": "texts", "allowed-ips": "texts", "dns": "texts", "mtu": "int",
	"reality-opts": "map", "reality-opts.public-key": "text", "reality-opts.short-id": "text",
	"ws-opts": "map", "ws-opts.path": "text", "ws-opts.headers": "map", "ws-opts.max-early-data": "int", "ws-opts.v2ray-http-upgrade": "bool",
	"grpc-opts": "map", "grpc-opts.grpc-service-name": "text",
	"h2-opts": "map", "h2-opts.path": "text", "h2-opts.host": "texts",
	"http-opts": "map", "http-opts.method": "text", "http-opts.path": "texts", "http-opts.headers": "map",
	"xhttp-opts": "map", "xhttp-opts.path": "text", "xhttp-opts.host": "text", "xhttp-opts.mode": "text",
	"ech-opts": "map", "ech-opts.enable": "bool", "ech-opts.config": "text", "ech-opts.query-server-name": "text",
	"plugin-opts": "map", "plugin-opts.mode": "text", "plugin-opts.host": "text", "plugin-opts.path": "text",
	"plugin-opts.tls": "bool", "plugin-opts.mux": "bool", "plugin-opts.password": "text",
	"smux": "map", "smux.enabled": "bool", "smux.protocol": "text", "smux.max-connections": "int",
	"amnezia-wg-option": "map",
}

// requiredFields are what a node of each type cannot run without; an edit
// may not remove them.
func requiredFields(proto string) []string {
	switch proto {
	case "vless", "vmess", "tuic":
		return []string{"uuid"}
	case "trojan", "anytls", "hysteria2":
		return []string{"password"}
	case "ss":
		return []string{"cipher", "password"}
	case "wireguard":
		return []string{"private-key", "public-key", "allowed-ips"}
	case "openvpn":
		return []string{"ca"}
	}
	return nil
}

// CheckPatchedFields checks what patch, a JSON merge patch, wrote to
// spec, the edited node: the endpoint stays a host and port, every listed
// field and sub-field keeps its kind, a front proxy is checked in full,
// and no field the node's type requires is removed. It is the check for
// upstream nodes CheckNodeSpec does not pass as they came; it leaves
// their other fields alone.
func CheckPatchedFields(spec, patch Config) error {
	required := append([]string{"server", "port"}, requiredFields(configString(spec, "type"))...)
	var walk func(prefix string, patch, merged Config) error
	walk = func(prefix string, patch, merged Config) error {
		for key, written := range patch {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			if written == nil {
				if slices.Contains(required, path) {
					return fmt.Errorf("%s cannot be removed", path)
				}
				continue
			}
			v := merged[key]
			if !valueOfPatchKind(v, patchKinds[path]) || slices.Contains(required, path) && v == "" {
				return fmt.Errorf("%s has the wrong kind of value", path)
			}
			if sub, ok := written.(Config); ok && path != FrontProxyKey {
				inner, _ := v.(Config)
				if err := walk(path, sub, inner); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("", patch, spec); err != nil {
		return err
	}
	_, server := patch["server"]
	_, port := patch["port"]
	if server || port {
		if err := checkEndpoint(spec); err != nil {
			return err
		}
	}
	if err := checkPatchedEssentials(spec, patch); err != nil {
		return err
	}
	if raw, ok := patch[FrontProxyKey]; ok && raw != nil {
		if err := checkFrontProxy(spec[FrontProxyKey]); err != nil {
			return err
		}
	}
	if spec[FrontProxyKey] != nil && spec["dialer-proxy"] != nil {
		return errors.New("a node has either dialer-proxy or an embedded front proxy, not both")
	}
	return nil
}

// checkPatchedEssentials checks the edited node as a whole wherever patch
// touched what it needs to reach its server: a kept REALITY block has a
// valid public key, a WireGuard node a valid interface address, allowed
// IPs and AmneziaWG values, and an OpenVPN node a username or a client
// cert and key that belong together.
func checkPatchedEssentials(spec, patch Config) error {
	touched := func(keys ...string) bool {
		for _, key := range keys {
			if _, ok := patch[key]; ok {
				return true
			}
		}
		return false
	}
	if touched("reality-opts") && spec["reality-opts"] != nil {
		opts, isMap := spec["reality-opts"].(Config)
		if !isMap {
			return errors.New("reality-opts must be a mapping")
		}
		if err := checkRealityKey(configString(opts, "public-key")); err != nil {
			return err
		}
	}
	switch configString(spec, "type") {
	case "wireguard":
		if touched("ip", "ipv6") {
			if err := checkInterfaceAddresses(spec); err != nil {
				return err
			}
		}
		if touched("allowed-ips") {
			if err := checkAllowedIPs(spec); err != nil {
				return err
			}
		}
		if patch["amnezia-wg-option"] != nil {
			return checkAmnezia(spec["amnezia-wg-option"])
		}
	case "openvpn":
		if !touched("username", "cert", "key") {
			return nil
		}
		cert, key := configString(spec, "cert"), configString(spec, "key")
		if (cert == "") != (key == "") {
			return errors.New("OpenVPN cert and key go together")
		}
		if !OpenVPNHasAuth(spec) {
			return errors.New("OpenVPN needs a username or a client certificate and key")
		}
		if cert != "" && touched("cert", "key") {
			return checkClientPair(cert, key)
		}
	}
	return nil
}

func valueOfPatchKind(v any, kind string) bool {
	switch kind {
	case "text":
		_, ok := v.(string)
		return ok
	case "bool":
		_, ok := v.(bool)
		return ok
	case "int":
		_, ok := configInt(v)
		return ok
	case "map":
		_, ok := v.(Config)
		return ok
	case "texts":
		_, ok := textList(v)
		return ok
	}
	return true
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

// amneziaFields are the obfuscation fields of AmneziaWG 1 and 2 and their
// checks: junk packet count and sizes, the padding of each message type,
// their four 32-bit headers (from version 2 also a range), and the packets
// sent before (i) and, in 1.5 only, after (j) a handshake.
var amneziaFields = map[string]amneziaCheck{
	"jc": amneziaNumber(128), "jmin": amneziaNumber(1280), "jmax": amneziaNumber(1280),
	"s1": amneziaNumber(1280), "s2": amneziaNumber(1280), "s3": amneziaNumber(1280), "s4": amneziaNumber(1280),
	"h1": amneziaHeader, "h2": amneziaHeader, "h3": amneziaHeader, "h4": amneziaHeader,
	"i1": amneziaPacket, "i2": amneziaPacket, "i3": amneziaPacket, "i4": amneziaPacket, "i5": amneziaPacket,
	"j1": amneziaPacket, "j2": amneziaPacket, "j3": amneziaPacket, "itime": amneziaNumber(math.MaxUint32),
}

// amnezia3Keys are the .conf fields only AmneziaWG 3 has, in lower case.
var amnezia3Keys = []string{"headerprotectionkey", "contentpaddingaddition", "rekeyaftertime", "rekeytimeout",
	"rejectaftertime", "keepalivetimeout", "maxhandshakeattempts", "randomtrailers", "disablecookies"}

// amneziaPackets is a run of tags such as <b 0x0a1b><r 16><t>, on one line.
var amneziaPackets = regexp.MustCompile(`^(<[^<>[:cntrl:]]+> *)+$`)

// An amneziaCheck returns what the field must be, or "" when v is fine.
type amneziaCheck func(v any) string

func amneziaNumber(limit int64) amneziaCheck {
	return func(v any) string {
		_, isText := v.(string)
		if n, isInt := configInt(v); isText || !isInt || n < 0 || n > limit {
			return fmt.Sprintf("a whole number from 0 to %d", limit)
		}
		return ""
	}
}

func amneziaHeader(v any) string {
	if text, _ := v.(string); strings.Contains(text, "-") {
		low, high, _ := strings.Cut(text, "-")
		from, err1 := strconv.ParseUint(low, 10, 32)
		to, err2 := strconv.ParseUint(high, 10, 32)
		if err1 == nil && err2 == nil && from <= to {
			return ""
		}
	} else if amneziaNumber(math.MaxUint32)(v) == "" {
		return ""
	}
	return fmt.Sprintf("a whole number from 0 to %d or a range such as 100-200", uint32(math.MaxUint32))
}

func amneziaPacket(v any) string {
	if text, _ := v.(string); !amneziaPackets.MatchString(text) {
		return "tags such as <b 0x0a1b><r 16>"
	}
	return ""
}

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
	if err := checkInterfaceAddresses(spec); err != nil {
		return err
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
	if err := checkAllowedIPs(spec); err != nil {
		return err
	}
	if raw, ok := spec["ip-version"]; ok && raw != "ipv4" && raw != "ipv6" && raw != "dual" && raw != "ipv4-prefer" && raw != "ipv6-prefer" {
		return errors.New("unknown ip-version")
	}
	if raw, ok := spec["amnezia-wg-option"]; ok {
		return checkAmnezia(raw)
	}
	return nil
}

// checkInterfaceAddresses requires a WireGuard interface address, each
// of its family.
func checkInterfaceAddresses(spec Config) error {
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
	return nil
}

func checkAllowedIPs(spec Config) error {
	list, isList := textList(spec["allowed-ips"])
	if !isList {
		return errors.New("allowed-ips must be a non-empty list of CIDR prefixes")
	}
	for _, cidr := range list {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return errors.New("allowed-ips must be a non-empty list of CIDR prefixes")
		}
	}
	return nil
}

func checkAmnezia(raw any) error {
	opts, isMap := raw.(Config)
	if !isMap || len(opts) == 0 {
		return errors.New("amnezia-wg-option must be a mapping")
	}
	for key, v := range opts {
		check, known := amneziaFields[key]
		if !known {
			return errors.New("amnezia-wg-option has an unknown field")
		}
		if want := check(v); want != "" {
			return fmt.Errorf("amnezia-wg-option %s must be %s", key, want)
		}
	}
	jmin, _ := configInt(opts["jmin"])
	if jmax, ok := configInt(opts["jmax"]); ok && jmin > jmax {
		return errors.New("amnezia-wg-option jmin must not exceed jmax")
	}
	return nil
}

// textList reads a non-empty list of non-empty strings.
func textList(v any) ([]string, bool) {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, _ := item.(string)
		if s = strings.TrimSpace(s); s == "" {
			return nil, false
		}
		out = append(out, s)
	}
	return out, len(out) > 0
}

var (
	openVPNCiphers = []string{"AES-256-GCM", "AES-128-GCM", "AES-192-GCM", "CHACHA20-POLY1305", "AES-256-CBC", "AES-128-CBC", "AES-192-CBC"}
	openVPNAuths   = []string{"SHA256", "SHA512", "SHA384", "SHA1", "MD5"}
	staticKeyHex   = regexp.MustCompile(`^[0-9a-fA-F]{512}$`)
)

// checkOpenVPN checks a native mihomo OpenVPN outbound: inline PEM
// material, one control-channel key of the right format, and supported
// ciphers. Errors never quote the key material.
func checkOpenVPN(spec Config, runnable bool) error {
	if proto := configString(spec, "proto"); proto != "" && proto != "udp" && proto != "tcp" {
		return errors.New("OpenVPN proto must be udp or tcp")
	}
	cas, err := certificates(configString(spec, "ca"))
	if err != nil {
		return fmt.Errorf("OpenVPN ca: %w", err)
	}
	for _, ca := range cas {
		if !ca.IsCA {
			return errors.New("OpenVPN ca holds a certificate that is not a CA")
		}
	}
	cert, key := configString(spec, "cert"), configString(spec, "key")
	if (cert == "") != (key == "") {
		return errors.New("OpenVPN client cert and key go together")
	}
	if cert != "" {
		if err := checkClientPair(cert, key); err != nil {
			return err
		}
	} else if runnable && !OpenVPNHasAuth(spec) {
		return errors.New("OpenVPN needs a username or a client certificate and key")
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
		list, ok := textList(raw)
		if !ok {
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

// pemBlocks decodes text made only of PEM blocks.
func pemBlocks(text string) ([]*pem.Block, error) {
	var blocks []*pem.Block
	rest := []byte(strings.TrimSpace(text))
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("is not complete PEM")
		}
		blocks = append(blocks, block)
		rest = bytes.TrimSpace(rest)
	}
	if len(blocks) == 0 {
		return nil, errors.New("is missing")
	}
	return blocks, nil
}

// certificates parses one or more PEM X.509 certificates.
func certificates(text string) ([]*x509.Certificate, error) {
	blocks, err := pemBlocks(text)
	if err != nil {
		return nil, err
	}
	out := make([]*x509.Certificate, len(blocks))
	for i, b := range blocks {
		if b.Type != "CERTIFICATE" {
			return nil, errors.New("must hold only certificates")
		}
		if out[i], err = x509.ParseCertificate(b.Bytes); err != nil {
			return nil, errors.New("holds a certificate that does not parse")
		}
	}
	return out, nil
}

// checkClientPair parses the client certificate chain and its unencrypted
// private key, and checks that the key belongs to the first certificate.
func checkClientPair(certText, keyText string) error {
	chain, err := certificates(certText)
	if err != nil {
		return fmt.Errorf("OpenVPN cert: %w", err)
	}
	blocks, err := pemBlocks(keyText)
	if err != nil || len(blocks) != 1 {
		return errors.New("OpenVPN key must be one PEM private key")
	}
	b := blocks[0]
	if b.Type == "ENCRYPTED PRIVATE KEY" || b.Headers["Proc-Type"] != "" {
		return errors.New("OpenVPN key is encrypted; give the key without a passphrase")
	}
	var private any
	switch b.Type {
	case "PRIVATE KEY":
		private, err = x509.ParsePKCS8PrivateKey(b.Bytes)
	case "RSA PRIVATE KEY":
		private, err = x509.ParsePKCS1PrivateKey(b.Bytes)
	case "EC PRIVATE KEY":
		private, err = x509.ParseECPrivateKey(b.Bytes)
	default:
		return errors.New("OpenVPN key is not a private key")
	}
	if err != nil {
		return errors.New("OpenVPN key does not parse")
	}
	signer, ok := private.(crypto.Signer)
	if !ok {
		return errors.New("OpenVPN key is not a signing key")
	}
	public, ok := chain[0].PublicKey.(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !public.Equal(signer.Public()) {
		return errors.New("OpenVPN key does not belong to the client certificate")
	}
	return nil
}

// checkControlKey checks a control-channel key's container: tls-auth and
// tls-crypt take an OpenVPN Static key V1 (2048 bits of hex between its
// markers); tls-crypt-v2 a client key PEM holding Kc (256 bytes) and the
// wrapped key WKc, whose last two bytes give WKc's own length.
func checkControlKey(kind, key string) error {
	if kind == "tls-crypt-v2" {
		blocks, err := pemBlocks(key)
		if err != nil || len(blocks) != 1 || blocks[0].Type != "OpenVPN tls-crypt-v2 client key" {
			return errors.New("tls-crypt-v2 key must be an OpenVPN tls-crypt-v2 client key PEM")
		}
		raw := blocks[0].Bytes
		wkc := len(raw) - 256
		if wkc < 32+256+2 || wkc > 1024 || int(binary.BigEndian.Uint16(raw[len(raw)-2:])) != wkc {
			return errors.New("tls-crypt-v2 client key has a malformed wrapped key")
		}
		return nil
	}
	var lines []string
	for line := range strings.SplitSeq(strings.ReplaceAll(strings.TrimSpace(key), "\r", ""), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	if len(lines) < 2 || lines[0] != "-----BEGIN OpenVPN Static key V1-----" || lines[len(lines)-1] != "-----END OpenVPN Static key V1-----" ||
		!staticKeyHex.MatchString(strings.Join(lines[1:len(lines)-1], "")) {
		return fmt.Errorf("%s key must be an OpenVPN Static key V1 (2048 bits of hex)", kind)
	}
	return nil
}

// OpenVPNHasAuth tells whether an OpenVPN spec carries a username or a
// client certificate and key.
func OpenVPNHasAuth(spec Config) bool {
	return configString(spec, "username") != "" || configString(spec, "cert") != "" && configString(spec, "key") != ""
}

// MergePatch applies patch to target as a JSON merge patch (RFC 7386):
// null removes a field, mappings merge, anything else replaces.
func MergePatch(target, patch Config) Config {
	if len(patch) == 0 {
		return target
	}
	out := maps.Clone(target)
	for key, value := range patch {
		sub, isMap := value.(Config)
		base, baseMap := target[key].(Config)
		switch {
		case value == nil:
			delete(out, key)
		case isMap && baseMap:
			out[key] = MergePatch(base, sub)
		default:
			out[key] = value
		}
	}
	return out
}
