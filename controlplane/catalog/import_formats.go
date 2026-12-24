package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// MaxNodeImportBytes bounds one pasted or picked node import.
const MaxNodeImportBytes = 1 << 20

// maxImportOutbounds bounds the outbounds read from one JSON config.
const (
	maxImportOutbounds = 2000
	maxImportDepth     = 64
)

// jsonTooDeep reports objects and arrays nested past maxImportDepth,
// before the decoder builds them.
func jsonTooDeep(text string) bool {
	depth, quoted, escaped := 0, false, false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case escaped:
			escaped = false
		case quoted:
			escaped, quoted = c == '\\', c != '"'
		case c == '"':
			quoted = true
		case c == '{' || c == '[':
			if depth++; depth > maxImportDepth {
				return true
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return false
}

// XrayConverter turns a native spec into the Xray outbound that runs the
// same node, or nil when Xray cannot. The policy package supplies it.
type XrayConverter func(Config) Config

// ParseNodeImport reads one text the user pasted or picked as own nodes,
// detecting its format: a sing-box JSON config, a full Xray JSON config, a
// WireGuard or AmneziaWG .conf, an OpenVPN .ovpn, or share links (one per
// line or base64-wrapped). An unusable item of a list becomes a warning
// and does not stop the others. toXray gives native nodes their Xray
// outbound where a format does not carry one. The warnings name every item
// left out, also when none is usable and an error returns. Errors and
// warnings name items and fields, never keys, passwords or the raw text.
func ParseNodeImport(text string, toXray XrayConverter) ([]SubscriptionNode, []string, error) {
	if len(text) > MaxNodeImportBytes {
		return nil, nil, errors.New("import exceeds size limit")
	}
	text = strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
	var nodes []SubscriptionNode
	var warnings []string
	var err error
	switch {
	case strings.HasPrefix(text, "{"):
		nodes, warnings, err = parseJSONImport(text, toXray)
	case looksLikeWireGuardConf(text):
		var spec Config
		if spec, err = parseWireGuardConf(text); err == nil {
			nodes = []SubscriptionNode{nativeSubscriptionNode(spec, nil)}
		}
	case looksLikeOVPN(text):
		var spec Config
		if spec, err = parseOVPN(text); err == nil {
			node := nativeSubscriptionNode(spec, nil)
			// It asks for a username and password the user must add.
			node.NeedsReview = !OpenVPNHasAuth(spec)
			nodes = []SubscriptionNode{node}
		}
	default:
		nodes, warnings, err = ParseShareLinks(text)
	}
	if err != nil {
		return nil, warnings, err
	}
	return checkImported(nodes, warnings, toXray)
}

// checkImported is the one gate between every parser and storage: each
// native spec meets CheckNodeSpec, and only then does toXray derive its
// Xray outbound where the source carried none. A node that fails keeps
// the Xray outbound its source carried, when there is one, and is
// otherwise dropped with a warning; a single-node format fails as a whole.
func checkImported(nodes []SubscriptionNode, warnings []string, toXray XrayConverter) ([]SubscriptionNode, []string, error) {
	kept := nodes[:0]
	for _, n := range nodes {
		if n.Spec == nil {
			kept = append(kept, n)
			continue
		}
		err := checkNode(n.Spec, !n.NeedsReview)
		switch {
		case err == nil && n.XrayOutbound == nil && toXray != nil:
			derived := nativeSubscriptionNode(n.Spec, toXray(n.Spec))
			derived.NeedsReview = n.NeedsReview
			kept = append(kept, derived)
		case err == nil:
			kept = append(kept, n)
		case n.XrayOutbound != nil:
			kept = append(kept, xrayOnlySubscriptionNode(n.XrayOutbound, n.Name))
		default:
			warnings = append(warnings, fmt.Sprintf("node %q: %v", n.Name, err))
			if len(nodes) == 1 {
				return nil, warnings, err
			}
		}
	}
	return kept, warnings, nil
}

func decodeJSONImport(text string) (Config, error) {
	if jsonTooDeep(text) {
		return nil, fmt.Errorf("JSON config nests deeper than %d levels", maxImportDepth)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var doc Config
	if err := dec.Decode(&doc); err != nil {
		return nil, errors.New("invalid JSON config")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("invalid JSON config: trailing data")
	}
	if err := NormalizeNumbers(doc); err != nil {
		return nil, errors.New("invalid JSON config: number out of range")
	}
	return doc, nil
}

// IgnoredImport names what an import of a sing-box or Xray config leaves
// out besides the items ParseNodeImport warns about: its other sections,
// such as routing and dns, and the outbounds that are no nodes, such as
// freedom and blackhole. Any other text has none.
func IgnoredImport(text string) []string {
	doc, err := decodeJSONImport(text)
	if err != nil {
		return nil
	}
	var ignored []string
	for _, section := range slices.Sorted(maps.Keys(doc)) {
		if section != "outbounds" && section != "endpoints" {
			ignored = append(ignored, section)
			continue
		}
		items, _ := doc[section].([]any)
		for _, item := range items {
			o, _ := item.(Config)
			kind, nodes := configString(o, "protocol"), xrayNodeProtocols
			if kind == "" {
				kind, nodes = strings.ToLower(strings.TrimSpace(configString(o, "type"))), singboxNodeTypes
			}
			if kind == "" || slices.Contains(nodes, kind) {
				continue
			}
			if tag := configString(o, "tag"); tag != "" && tag != kind {
				kind += " (" + tag + ")"
			}
			ignored = append(ignored, kind)
		}
	}
	return ignored
}

func parseJSONImport(text string, toXray XrayConverter) ([]SubscriptionNode, []string, error) {
	doc, err := decodeJSONImport(text)
	if err != nil {
		return nil, nil, err
	}
	outbounds, _ := doc["outbounds"].([]any)
	endpoints, _ := doc["endpoints"].([]any)
	if len(outbounds)+len(endpoints) > maxImportOutbounds {
		return nil, nil, errors.New("JSON config has too many outbounds")
	}
	var nodes []SubscriptionNode
	var warnings []string
	switch {
	case slices.ContainsFunc(outbounds, func(v any) bool { o, _ := v.(Config); return o["protocol"] != nil }):
		nodes, warnings = parseXrayConfig(outbounds, toXray)
	case slices.ContainsFunc(append(outbounds, endpoints...), func(v any) bool { o, _ := v.(Config); return o["type"] != nil }):
		nodes, warnings = parseSingboxConfig(append(outbounds, endpoints...))
	default:
		return nil, nil, errors.New("JSON is neither a sing-box nor an Xray config with outbounds")
	}
	if len(nodes) == 0 {
		if len(warnings) > 0 {
			return nil, warnings, errors.New("no usable outbound: " + warnings[0])
		}
		return nil, nil, errors.New("JSON config has no proxy outbounds")
	}
	return nodes, warnings, nil
}

// uniqueName returns name, or name with a counter when taken.
func uniqueName(taken map[string]bool, name string) string {
	unique := name
	for i := 2; taken[unique]; i++ {
		unique = name + " " + strconv.Itoa(i)
	}
	taken[unique] = true
	return unique
}

var (
	wgInterface = regexp.MustCompile(`(?im)^\s*\[interface\]\s*$`)
	wgPeer      = regexp.MustCompile(`(?im)^\s*\[peer\]\s*$`)
	wgSection   = regexp.MustCompile(`^\[([^\]]+)\]$`)
	lineComment = regexp.MustCompile(`\s+[#;]`)
)

func looksLikeWireGuardConf(text string) bool {
	return wgInterface.MatchString(text) && wgPeer.MatchString(text)
}

// parseWireGuardConf reads a WireGuard or AmneziaWG client .conf into a
// mihomo outbound: keys are checked as 32-byte base64, Address with
// netip, MTU defaults to 1280, an IPv4-only interface sets ip-version
// ipv4, and the AmneziaWG 1 and 2 fields go into amnezia-wg-option.
// AmneziaWG 3 needs another engine mode and is refused: a node without its
// options would never connect.
func parseWireGuardConf(text string) (Config, error) {
	iface := map[string]string{}
	var peers []map[string]string
	section := ""
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if m := wgSection.FindStringSubmatch(line); m != nil {
			section = strings.ToLower(strings.TrimSpace(m[1]))
			if section == "peer" {
				peers = append(peers, map[string]string{})
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) == "" {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if loc := lineComment.FindStringIndex(value); loc != nil {
			value = strings.TrimSpace(value[:loc[0]])
		}
		switch {
		case value == "":
		case section == "interface":
			iface[key] = value
		case section == "peer":
			peers[len(peers)-1][key] = value
		}
	}
	private, err := wireGuardKey(iface["privatekey"])
	if err != nil {
		return nil, errors.New("WireGuard config: PrivateKey is missing or not a 32-byte base64 key")
	}
	if len(peers) != 1 {
		return nil, errors.New("WireGuard config must have exactly one [Peer]")
	}
	peer, err := wireGuardConfPeer(peers[0], iface["reserved"])
	if err != nil {
		return nil, fmt.Errorf("WireGuard config peer: %w", err)
	}
	spec := Config{"type": "wireguard", "private-key": private, "udp": true}
	for k, v := range peer {
		spec[k] = v
	}
	spec["name"] = "WireGuard (" + peer["server"].(string) + ")"
	for _, raw := range strings.Split(iface["address"], ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		addr, err := wireGuardAddress(raw)
		if err != nil {
			return nil, errors.New("WireGuard config: Address is not an IP address or prefix")
		}
		key := "ip"
		if addr.Is6() && !addr.Is4In6() {
			key = "ipv6"
		}
		if spec[key] == nil {
			spec[key] = addr.Unmap().String()
		}
	}
	if spec["ip"] == nil && spec["ipv6"] == nil {
		return nil, errors.New("WireGuard config: Address is missing")
	}
	if spec["ipv6"] == nil {
		spec["ip-version"] = "ipv4"
	}
	spec["mtu"] = int64(1280)
	if raw := iface["mtu"]; raw != "" {
		mtu, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || mtu < 576 || mtu > 9000 {
			return nil, errors.New("WireGuard config: MTU must be between 576 and 9000")
		}
		spec["mtu"] = mtu
	}
	var dns []any
	for _, d := range strings.Split(iface["dns"], ",") {
		if d = strings.TrimSpace(d); d != "" {
			if _, err := netip.ParseAddr(d); err != nil {
				return nil, errors.New("WireGuard config: DNS must list IP addresses")
			}
			dns = append(dns, d)
		}
	}
	if dns != nil {
		spec["dns"], spec["remote-dns-resolve"] = dns, true
	}
	for _, k := range amnezia3Keys {
		if iface[k] != "" {
			return nil, errors.New("AmneziaWG 3 configs are not supported")
		}
	}
	awg := Config{}
	for k := range amneziaFields {
		if raw := iface[k]; raw != "" {
			awg[k] = raw
			if n, isInt := configInt(raw); isInt {
				awg[k] = n
			}
		}
	}
	if len(awg) > 0 {
		spec["amnezia-wg-option"] = awg
	}
	return spec, nil
}

func wireGuardConfPeer(peer map[string]string, ifaceReserved string) (Config, error) {
	pub, err := wireGuardKey(peer["publickey"])
	if err != nil {
		return nil, errors.New("PublicKey is missing or not a 32-byte base64 key")
	}
	host, port := splitEndpoint(peer["endpoint"])
	if host == "" || port == nil || *port < 1 || *port > 65535 {
		return nil, errors.New("Endpoint must be host:port")
	}
	p := Config{"server": host, "port": *port, "public-key": pub}
	if raw := peer["presharedkey"]; raw != "" {
		psk, err := wireGuardKey(raw)
		if err != nil {
			return nil, errors.New("PresharedKey is not a 32-byte base64 key")
		}
		p["pre-shared-key"] = psk
	}
	var allowed []any
	for _, a := range strings.Split(peer["allowedips"], ",") {
		if a = strings.TrimSpace(a); a != "" {
			if _, err := netip.ParsePrefix(a); err != nil {
				return nil, errors.New("AllowedIPs must list CIDR prefixes")
			}
			allowed = append(allowed, a)
		}
	}
	if allowed == nil {
		return nil, errors.New("AllowedIPs is missing")
	}
	p["allowed-ips"] = allowed
	if raw := fallbackString(peer["reserved"], ifaceReserved); raw != "" {
		reserved, err := wireGuardReserved(raw)
		if err != nil {
			return nil, err
		}
		p["reserved"] = reserved
	}
	if raw := peer["persistentkeepalive"]; raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 || n > 65535 {
			return nil, errors.New("PersistentKeepalive must be seconds")
		}
		if n > 0 {
			p["persistent-keepalive"] = n
		}
	}
	return p, nil
}

var (
	ovpnRemote  = regexp.MustCompile(`(?im)^\s*remote\s+\S+`)
	ovpnHint    = regexp.MustCompile(`(?im)^\s*(?:client\b|dev\s+(?:tun|tap)|proto\s+(?:udp|tcp)|<ca>|<connection>|cipher\s+|data-ciphers\s+|auth-user-pass\b)`)
	ovpnOpenTag = regexp.MustCompile(`(?i)^<([a-z0-9_-]+)>$`)
)

func looksLikeOVPN(text string) bool {
	return ovpnRemote.MatchString(text) && ovpnHint.MatchString(text)
}

// parseOVPN reads an OpenVPN client profile into mihomo's native openvpn
// outbound. Certificates and keys must be inline; the first remote (or
// first <connection>) is used.
func parseOVPN(text string) (Config, error) {
	var remote, cipher, fallbackCipher, auth, compLZO, keyDirection, username, password string
	var remoteProto, globalProto string
	var port, mtu int64
	var dataCiphers, dns []any
	inline := map[string]string{}
	needsUserPass := false
	activeTag := ""
	var tagBuf strings.Builder
	inConnection, connections := false, 0
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		line := strings.TrimSpace(raw)
		if activeTag != "" {
			if strings.EqualFold(line, "</"+activeTag+">") {
				inline[activeTag] = strings.TrimSpace(tagBuf.String())
				activeTag = ""
				tagBuf.Reset()
			} else {
				tagBuf.WriteString(raw)
				tagBuf.WriteByte('\n')
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.EqualFold(line, "</connection>") {
			inConnection = false
			continue
		}
		if m := ovpnOpenTag.FindStringSubmatch(line); m != nil {
			if tag := strings.ToLower(m[1]); tag == "connection" {
				inConnection = true
				connections++
			} else {
				activeTag = tag
			}
			continue
		}
		if inConnection && connections > 1 {
			continue
		}
		tokens := ovpnTokens(line)
		if len(tokens) == 0 {
			continue
		}
		dir, args := strings.ToLower(tokens[0]), tokens[1:]
		arg := func(i int) string {
			if i < len(args) {
				return args[i]
			}
			return ""
		}
		switch dir {
		case "verify-x509-name", "peer-fingerprint":
			return nil, fmt.Errorf(".ovpn: %s is not supported by the built-in OpenVPN; refused rather than ignored", dir)
		case "dev":
			if strings.HasPrefix(strings.ToLower(arg(0)), "tap") {
				return nil, errors.New(".ovpn: only dev tun is supported, not TAP")
			}
		case "remote":
			if remote == "" && arg(0) != "" {
				remote = arg(0)
				if p, err := strconv.ParseInt(arg(1), 10, 64); err == nil && p > 0 && p <= 65535 {
					port = p
				}
				if arg(2) != "" {
					remoteProto = ovpnProto(arg(2))
				}
			}
		case "port", "rport":
			if p, err := strconv.ParseInt(arg(0), 10, 64); port == 0 && err == nil && p > 0 && p <= 65535 {
				port = p
			}
		case "proto":
			if arg(0) != "" {
				if inConnection {
					if remoteProto == "" {
						remoteProto = ovpnProto(arg(0))
					}
				} else {
					globalProto = ovpnProto(arg(0))
				}
			}
		case "cipher":
			if cipher == "" && arg(0) != "" {
				cipher = ovpnCipher(arg(0))
			}
		case "data-ciphers":
			for _, c := range strings.Split(arg(0), ":") {
				if c = ovpnCipher(c); slices.Contains(openVPNCiphers, c) {
					dataCiphers = append(dataCiphers, c)
				}
			}
			if cipher == "" && len(dataCiphers) > 0 {
				cipher = dataCiphers[0].(string)
			}
		case "data-ciphers-fallback":
			if c := ovpnCipher(arg(0)); slices.Contains(openVPNCiphers, c) {
				fallbackCipher = c
			}
		case "auth":
			auth = strings.ToUpper(arg(0))
		case "key-direction":
			if arg(0) == "0" || arg(0) == "1" {
				keyDirection = arg(0)
			}
		case "auth-user-pass":
			needsUserPass = true
		case "comp-lzo":
			compLZO = fallbackString(strings.ToLower(arg(0)), "adaptive")
		case "compress":
			if strings.Contains(strings.ToLower(arg(0)), "lzo") {
				compLZO = "yes"
			}
		case "tun-mtu", "mtu":
			if v, err := strconv.ParseInt(arg(0), 10, 64); err == nil && v >= 576 && v <= 9000 {
				mtu = v
			}
		case "dhcp-option":
			if strings.EqualFold(arg(0), "DNS") && arg(1) != "" && !slices.Contains(dns, any(arg(1))) {
				dns = append(dns, arg(1))
			}
		case "ca", "cert", "key", "tls-auth", "tls-crypt", "tls-crypt-v2":
			if arg(0) != "" && arg(0) != "[inline]" {
				return nil, fmt.Errorf(".ovpn: put %s inline (<%s>…</%s>); file paths are not supported", dir, dir, dir)
			}
			if dir == "tls-auth" && (arg(1) == "0" || arg(1) == "1") {
				keyDirection = arg(1)
			}
		}
	}
	if activeTag != "" {
		return nil, fmt.Errorf(".ovpn: inline <%s> is not closed", activeTag)
	}
	if inConnection {
		return nil, errors.New(".ovpn: inline <connection> is not closed")
	}
	if remote == "" {
		return nil, errors.New(".ovpn has no remote server")
	}
	if rawCreds := strings.TrimSpace(inline["auth-user-pass"]); rawCreds != "" {
		lines := strings.Split(strings.ReplaceAll(rawCreds, "\r", ""), "\n")
		if len(lines) >= 2 {
			username = strings.TrimSpace(lines[0])
			password = strings.TrimRight(lines[1], "\r\n")
		} else if creds := strings.Fields(rawCreds); len(creds) > 0 {
			username = creds[0]
			if len(creds) > 1 {
				password = creds[1]
			}
		}
	}
	if port == 0 {
		port = 1194
	}
	proto := fallbackString(remoteProto, fallbackString(globalProto, "udp"))
	switch {
	case cipher == "":
		cipher = "AES-256-GCM"
		if len(dataCiphers) == 0 {
			dataCiphers = []any{"AES-256-GCM", "AES-128-GCM", "CHACHA20-POLY1305"}
		}
	case !slices.Contains(openVPNCiphers, cipher):
		return nil, errors.New(".ovpn: the built-in OpenVPN does not support this cipher")
	case len(dataCiphers) == 0:
		for _, c := range []string{cipher, "AES-256-GCM", "AES-128-GCM", "CHACHA20-POLY1305"} {
			if !slices.Contains(dataCiphers, any(c)) {
				dataCiphers = append(dataCiphers, c)
			}
		}
		fallbackCipher = fallbackString(fallbackCipher, cipher)
	}
	auth = fallbackString(auth, "SHA256")
	spec := Config{
		"name": "OpenVPN (" + remote + ")", "type": "openvpn", "server": remote, "port": port, "proto": proto,
		"cipher": cipher, "data-ciphers": dataCiphers, "auth": auth, "udp": true,
	}
	copyNonempty(spec, "data-ciphers-fallback", fallbackCipher)
	copyNonempty(spec, "comp-lzo", compLZO)
	for _, tag := range []string{"ca", "cert", "key", "tls-auth", "tls-crypt", "tls-crypt-v2"} {
		copyNonempty(spec, tag, inline[tag])
	}
	if inline["tls-auth"] != "" {
		copyNonempty(spec, "key-direction", keyDirection)
	}
	copyNonempty(spec, "username", username)
	copyNonempty(spec, "password", password)
	if mtu > 0 {
		spec["mtu"] = mtu
	}
	if dns != nil {
		spec["dns"], spec["remote-dns-resolve"] = dns, true
	}
	if username == "" && spec["cert"] == nil && !needsUserPass {
		return nil, errors.New(".ovpn: needs auth-user-pass or a client certificate")
	}
	return spec, nil
}

func ovpnProto(raw string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "tcp") {
		return "tcp"
	}
	return "udp"
}

func ovpnCipher(raw string) string {
	up := strings.ToUpper(strings.TrimSpace(raw))
	if up == "AES-CBC" {
		return "AES-128-CBC"
	}
	return up
}

func ovpnTokens(line string) []string {
	var out []string
	var buf bytes.Buffer
	quoted := false
	for _, ch := range line {
		switch {
		case ch == '"':
			quoted = !quoted
			continue
		case !quoted && (ch == '#' || ch == ';'):
			if buf.Len() > 0 {
				out = append(out, buf.String())
			}
			return out
		case !quoted && (ch == ' ' || ch == '\t'):
			if buf.Len() > 0 {
				out = append(out, buf.String())
				buf.Reset()
			}
			continue
		}
		buf.WriteRune(ch)
	}
	if buf.Len() > 0 {
		out = append(out, buf.String())
	}
	return out
}
