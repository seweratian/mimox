package openwrt

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"bytes"
)

// These bindings are an explicit LAN gateway exception, not an inference
// from arbitrary subscription DNS. The operator owns the dedicated IPs.
func validHost(s string) bool {
	if len(s) == 0 || len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	if _, e := netip.ParseAddr(s); e == nil {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func validateDomains(s GatewaySpec) error {
	bad := errors.New("invalid dedicated DNS binding or filter")
	if len(s.DomainPins) > 32 || len(s.DomainRules) > 32 || !s.Flow && len(s.DomainPins)+len(s.DomainRules) > 0 {
		return bad
	}
	for _, pair := range s.DomainPins {
		host, raw, _ := strings.Cut(pair, "=")
		ip, e := netip.ParseAddr(raw)
		if !validHost(host) || e != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" || ip.Is4() && !s.IPv4 || ip.Is6() && !s.IPv6 || netip.MustParsePrefix("198.18.0.0/15").Contains(ip) {
			return bad
		}
	}
	for _, rule := range s.DomainRules {
		kind, value, _ := strings.Cut(strings.TrimPrefix(rule, "!"), ":")
		switch kind {
		case "exact", "suffix":
			if !validHost(value) {
				return bad
			}
		case "keyword":
			if !validHost("k." + value) {
				return bad
			}
		default:
			return bad
		}
	}
	return nil
}
func pinAddresses(s GatewaySpec) []string {
	out := make([]string, len(s.DomainPins))
	for i, pair := range s.DomainPins {
		_, ip, _ := strings.Cut(pair, "=")
		out[i] = netip.MustParseAddr(ip).String()
	}
	return out
}

// Vetoes dominate positive matches. A shared address is ambiguous even
// if both names currently agree. No DNS response can widen this set.
func permittedPins(s GatewaySpec) (allow [32]bool) {
	ips := pinAddresses(s)
	counts := map[string]int{}
	for _, ip := range ips {
		counts[ip]++
	}
	for i, pair := range s.DomainPins {
		if counts[ips[i]] != 1 {
			continue
		}
		host, _, _ := strings.Cut(pair, "=")
		for _, r := range s.DomainRules {
			rule, deny := strings.CutPrefix(r, "!")
			kind, v, _ := strings.Cut(rule, ":")
			if kind == "suffix" && (host == v || strings.HasSuffix(host, "."+v)) || kind == "exact" && host == v || kind == "keyword" && strings.Contains(host, v) {
				allow[i] = !deny
				if deny {
					break
				}
			}
		}
	}
	return
}
func resolvePins(ctx context.Context, s GatewaySpec, query func(context.Context, string, netip.Addr) int64) (expires [32]int64) {
	if len(s.DomainPins) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	allowed := permittedPins(s)
	var work sync.WaitGroup
	for i, pair := range s.DomainPins {
		if !allowed[i] {
			continue
		}
		host, ip, _ := strings.Cut(pair, "=")
		work.Go(func() { expires[i] = query(ctx, host, netip.MustParseAddr(ip)) })
	}
	work.Wait()
	return
}

// Query only the explicitly configured router's local DNS service. Use
// the actual wire TTL. No search domain, external fallback or fake-IP.
func queryPin(ctx context.Context, host string, ip netip.Addr) int64 {
	data := pinQuestion(host, ip)
	if _, err := rand.Read(data[:2]); err != nil {
		return 0
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", "127.0.0.1:53")
	if err != nil {
		return 0
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok || conn.SetDeadline(deadline) != nil {
		return 0
	}
	if _, err = conn.Write(data); err != nil {
		return 0
	}
	var buf [4096]byte
	n, err := conn.Read(buf[:])
	if err != nil {
		return 0
	}
	ttl := pinTTL(buf[:n], data, ip)
	if ttl == 0 {
		return 0
	}
	return time.Now().Add(time.Duration(ttl) * time.Second).UnixMilli()
}

// Only validated ASCII hosts reach the local DNS client. Require one
// IN answer for the original name. Do not follow CNAME or pointer chains.
func pinQuestion(host string, ip netip.Addr) []byte {
	q := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, part := range strings.Split(host, ".") {
		q = append(q, byte(len(part)))
		q = append(q, part...)
	}
	typ := byte(1)
	if ip.Is6() {
		typ = 28
	}
	return append(q, 0, 0, typ, 0, 1)
}
func pinTTL(reply, q []byte, ip netip.Addr) uint32 {
	if len(q) < 17 || len(reply) < len(q) || !bytes.Equal(reply[:2], q[:2]) || reply[2]&0xfa != 0x80 || reply[3]&0x0f != 0 ||
		binary.BigEndian.Uint16(reply[4:]) != 1 || binary.BigEndian.Uint16(reply[6:]) != 1 || !bytes.Equal(reply[12:len(q)], q[12:]) {
		return 0
	}
	answer := reply[len(q):]
	name := q[12 : len(q)-4]
	if bytes.HasPrefix(answer, []byte{192, 12}) {
		answer = answer[2:]
	} else if bytes.HasPrefix(answer, name) {
		answer = answer[len(name):]
	} else {
		return 0
	}
	size := ip.BitLen() / 8
	if len(answer) < 10+size || !bytes.Equal(answer[:4], q[len(q)-4:]) || int(binary.BigEndian.Uint16(answer[8:])) != size || !bytes.Equal(answer[10:10+size], ip.AsSlice()) {
		return 0
	}
	return min(120, binary.BigEndian.Uint32(answer[4:8]))
}
