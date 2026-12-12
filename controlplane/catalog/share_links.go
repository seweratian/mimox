package catalog

import (
	"encoding/base64"
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// ParseShareLinks reads the share links a user pasted or imported, one per
// line or base64-wrapped like a subscription body. A bad line becomes a
// warning naming its line number, without the link or its credentials, and
// does not stop the others. Besides the subscription schemes it reads
// anytls, WireGuard, SOCKS5 and HTTP(S) proxy links, as 1.0.x did for its
// own nodes; subscriptions keep their narrower set.
func ParseShareLinks(text string) ([]SubscriptionNode, []string, error) {
	text = strings.TrimSpace(strings.ToValidUTF8(strings.TrimPrefix(text, "\uFEFF"), "\uFFFD"))
	if text == "" {
		return nil, nil, errors.New("no share links")
	}
	if !strings.Contains(text, "://") {
		if decoded, ok := subscriptionBase64(text); ok && strings.Contains(decoded, "://") {
			text = decoded
		}
	}
	nodes, warnings := parseLinkLines(text, parseUserLink)
	if len(nodes) == 0 {
		if len(warnings) > 0 {
			return nil, warnings, errors.New("no usable share link: " + warnings[0])
		}
		return nil, nil, errors.New("no share links")
	}
	return nodes, warnings, nil
}

// parseLinkLines parses each non-comment line, collecting the accepted
// nodes and a warning for every rejected line.
func parseLinkLines(text string, parse func(string) (SubscriptionNode, error)) ([]SubscriptionNode, []string) {
	var nodes []SubscriptionNode
	var warnings []string
	for i, line := range strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		node, err := parse(line)
		if err != nil {
			warnings = append(warnings, "line "+strconv.Itoa(i+1)+": "+err.Error())
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, warnings
}

func parseUserLink(line string) (SubscriptionNode, error) {
	rawScheme, body, ok := strings.Cut(line, "://")
	if !ok {
		return SubscriptionNode{}, errors.New("unrecognized share link")
	}
	scheme := strings.ToLower(rawScheme)
	var spec Config
	var err error
	switch scheme {
	case "anytls":
		spec, err = parseAnyTLSLink(body)
	case "wireguard", "wg":
		spec, err = parseWireGuardLink(body)
	case "socks", "socks5", "http", "https":
		spec, err = parseSocksHTTPLink(scheme, body)
	default:
		return parseSubscriptionLink(line)
	}
	if err != nil {
		return SubscriptionNode{}, err
	}
	return nativeSubscriptionNode(spec, nil), nil
}

func hostPortLink(body string) (subscriptionURL, error) {
	u, err := parseSubscriptionURL(body)
	if err == nil && (u.host == "" || u.port == 0) {
		err = errors.New("missing server or port")
	}
	return u, err
}

func parseAnyTLSLink(body string) (Config, error) {
	u, err := hostPortLink(body)
	if err != nil {
		return nil, err
	}
	if u.userInfo == "" {
		return nil, errors.New("missing password")
	}
	p := nativeLinkBase("anytls", u)
	p["password"], p["udp"] = u.userInfo, true
	q := u.query
	copyNonempty(p, "sni", q["sni"])
	if subscriptionTruthy(q["insecure"]) {
		p["skip-cert-verify"] = true
	}
	if alpn := subscriptionCSV(q["alpn"]); alpn != nil {
		p["alpn"] = alpn
	}
	copyNonempty(p, "client-fingerprint", q["fp"])
	return p, nil
}

func parseWireGuardLink(body string) (Config, error) {
	u, err := hostPortLink(body)
	if err != nil {
		return nil, err
	}
	q := u.query
	p := nativeLinkBase("wireguard", u)
	private, err := wireGuardKey(u.userInfo)
	if err != nil {
		return nil, errors.New("invalid private key")
	}
	p["private-key"], p["udp"] = private, true
	pub, err := wireGuardKey(fallbackString(q["publickey"], fallbackString(q["public-key"], q["peer_public_key"])))
	if err != nil {
		return nil, errors.New("invalid peer public key")
	}
	p["public-key"] = pub
	if raw := fallbackString(q["presharedkey"], q["pre-shared-key"]); raw != "" {
		psk, err := wireGuardKey(raw)
		if err != nil {
			return nil, errors.New("invalid pre-shared key")
		}
		p["pre-shared-key"] = psk
	}
	for _, addr := range subscriptionCSV(fallbackString(q["address"], q["ip"])) {
		ip, err := wireGuardAddress(addr.(string))
		if err != nil {
			return nil, err
		}
		key := "ip"
		if ip.Is6() {
			key = "ipv6"
		}
		if p[key] != nil {
			return nil, errors.New("more than one interface address of a family")
		}
		p[key] = ip.String()
	}
	if p["ip"] == nil && p["ipv6"] == nil {
		return nil, errors.New("missing interface address")
	}
	// A link without allowed IPs means the full tunnel; one that lists
	// them lists valid prefixes.
	raw, present := q["allowedips"]
	if !present {
		raw, present = q["allowed-ips"]
	}
	if !present {
		p["allowed-ips"] = []any{"0.0.0.0/0", "::/0"}
	} else {
		allowed := subscriptionCSV(raw)
		if len(allowed) == 0 {
			return nil, errors.New("empty allowed IPs")
		}
		for _, a := range allowed {
			if _, err := netip.ParsePrefix(a.(string)); err != nil {
				return nil, errors.New("allowed IPs must be CIDR prefixes")
			}
		}
		p["allowed-ips"] = allowed
	}
	if raw := q["mtu"]; raw != "" {
		mtu, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || mtu < 576 || mtu > 65535 {
			return nil, errors.New("invalid MTU")
		}
		p["mtu"] = mtu
	}
	if raw := q["reserved"]; raw != "" {
		reserved, err := wireGuardReserved(raw)
		if err != nil {
			return nil, err
		}
		p["reserved"] = reserved
	}
	return p, nil
}

// wireGuardKey reads a 32-byte Curve25519 key in standard base64, or the
// URL-safe form a link may carry, and returns it in standard base64.
func wireGuardKey(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, " ", "+") // a query decodes + as a space
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	}
	if err != nil || len(decoded) != 32 {
		return "", errors.New("invalid key")
	}
	return base64.StdEncoding.EncodeToString(decoded), nil
}

// wireGuardAddress reads an interface address, with or without a prefix.
func wireGuardAddress(raw string) (netip.Addr, error) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "/") {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return netip.Addr{}, errors.New("invalid interface address")
		}
		return prefix.Addr(), nil
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, errors.New("invalid interface address")
	}
	return ip, nil
}

func wireGuardReserved(raw string) ([]any, error) {
	bad := errors.New("invalid reserved bytes")
	if strings.Contains(raw, ",") {
		parts := strings.Split(raw, ",")
		if len(parts) != 3 {
			return nil, bad
		}
		out := make([]any, 3)
		for i, part := range parts {
			n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || n < 0 || n > 255 {
				return nil, bad
			}
			out[i] = n
		}
		return out, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
	}
	if err != nil || len(decoded) != 3 {
		return nil, bad
	}
	return []any{int64(decoded[0]), int64(decoded[1]), int64(decoded[2])}, nil
}

func parseSocksHTTPLink(scheme, body string) (Config, error) {
	u, err := hostPortLink(body)
	if err != nil {
		return nil, err
	}
	isHTTP := scheme == "http" || scheme == "https"
	proto := "socks5"
	if isHTTP {
		proto = "http"
	}
	p := nativeLinkBase(proto, u)
	user, password, hasPassword := strings.Cut(u.userInfo, ":")
	// v2rayN writes SOCKS user info as base64(user:pass).
	if !isHTTP && !hasPassword && user != "" {
		if decoded, ok := subscriptionBase64(user); ok {
			if du, dp, found := strings.Cut(decoded, ":"); found {
				user, password = du, dp
			}
		}
	}
	copyNonempty(p, "username", user)
	copyNonempty(p, "password", password)
	if scheme == "https" {
		p["tls"] = true
	}
	if !isHTTP {
		p["udp"] = true
	}
	return p, nil
}
