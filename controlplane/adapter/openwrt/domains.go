package openwrt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"path"
	"strings"
	"sync"
	"time"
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
	if len(s.DomainPins) > 128 || len(s.DomainRules) > 128 || !s.Flow && len(s.DomainPins)+len(s.DomainRules) > 0 {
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
		case "glob", "tree":
			if !validHost(strings.ReplaceAll(strings.ReplaceAll(value, "*", "a"), "?", "a")) {
				return bad
			}
		case "wildcard":
			if !strings.HasPrefix(value, "*.") || !validHost(value[2:]) {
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
func permittedPins(s GatewaySpec) (allow [128]bool) {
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
			if matchesDomain(host, rule) {
				allow[i] = !deny
				if deny {
					break
				}
			}
		}
	}
	return
}
func resolvePins(ctx context.Context, s GatewaySpec, query func(context.Context, string, netip.Addr) int64) (expires [128]int64) {
	if len(s.DomainPins) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	allowed := permittedPins(s)
	var work sync.WaitGroup
	limit := make(chan struct{}, 16)
	for i, pair := range s.DomainPins {
		if !allowed[i] {
			continue
		}
		host, ip, _ := strings.Cut(pair, "=")
		select {
		case limit <- struct{}{}:
			work.Go(func() { defer func() { <-limit }(); expires[i] = query(ctx, host, netip.MustParseAddr(ip)) })
		case <-ctx.Done():
			work.Wait()
			return expires
		}
	}
	work.Wait()
	return
}

// Query only the explicitly configured router's local DNS service. Use
// the actual wire TTL. No search domain, external fallback or fake-IP.
func queryPin(ctx context.Context, host string, ip netip.Addr, rules []string) int64 {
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
	ttl := pinTTL(buf[:n], data, ip, rules...)
	if ttl == 0 {
		return 0
	}
	return time.Now().Add(time.Duration(ttl) * time.Second).UnixMilli()
}

// Only validated ASCII hosts reach the local DNS client.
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

// dnsName decodes backward DNS compression references with bounded work.
func dnsName(msg []byte, pos int) (string, int) {
	var name strings.Builder
	next := -1
	for hops := 0; hops < 128 && pos >= 12 && pos < len(msg); hops++ {
		n := int(msg[pos])
		pos++
		if n == 0 {
			if next < 0 {
				next = pos
			}
			return strings.ToLower(name.String()), next
		}
		if n&192 == 192 && pos < len(msg) {
			to := (n&63)<<8 | int(msg[pos])
			if to >= pos-1 {
				break
			}
			if next < 0 {
				next = pos + 1
			}
			pos = to
			continue
		}
		if n > 63 || pos+n > len(msg) || name.Len()+n > 253 || bytes.IndexByte(msg[pos:pos+n], '.') >= 0 {
			break
		}
		if name.Len() > 0 {
			name.WriteByte('.')
		}
		name.Write(msg[pos : pos+n])
		pos += n
	}
	return "", -1
}

// Only the configured address can be granted. Follow an ordered CNAME
// chain within this response, never issue a second lookup for an alias.
func pinTTL(reply, q []byte, ip netip.Addr, rules ...string) uint32 {
	if len(q) < 17 || len(reply) < len(q) || !bytes.Equal(reply[:2], q[:2]) || reply[2]&0xfa != 0x80 || reply[3]&15 != 0 || binary.BigEndian.Uint16(reply[4:]) != 1 || !bytes.Equal(reply[12:len(q)], q[12:]) {
		return 0
	}
	count := int(binary.BigEndian.Uint16(reply[6:]))
	if count < 1 || count > 64 {
		return 0
	}
	want, _ := dnsName(q, 12)
	seen := map[string]bool{want: true}
	ttl := uint32(120)
	pos := len(q)
	aliases := map[string]string{}
	terminal := ""
	found := false
	for i := 0; i < count; i++ {
		owner, off := dnsName(reply, pos)
		if off < 0 || off+10 > len(reply) || !validHost(owner) || binary.BigEndian.Uint16(reply[off+2:]) != 1 {
			return 0
		}
		kind := binary.BigEndian.Uint16(reply[off:])
		ttl = min(ttl, binary.BigEndian.Uint32(reply[off+4:]))
		start := off + 10
		pos = start + int(binary.BigEndian.Uint16(reply[off+8:]))
		if pos > len(reply) {
			return 0
		}
		if kind == 5 {
			alias, end := dnsName(reply, start)
			if end != pos || !validHost(alias) || aliases[owner] != "" || len(aliases) >= 8 {
				return 0
			}
			for _, rule := range rules {
				if strings.HasPrefix(rule, "!") && matchesDomain(alias, rule[1:]) {
					return 0
				}
			}
			aliases[owner] = alias
			continue
		}
		if kind != binary.BigEndian.Uint16(q[len(q)-4:]) || pos-start != ip.BitLen()/8 {
			return 0
		}
		if terminal != "" && terminal != owner {
			return 0
		}
		terminal = owner
		found = found || bytes.Equal(reply[start:pos], ip.AsSlice())
	}
	// Resolve after reading the complete answer. Require one connected,
	// acyclic chain and a single terminal owner, regardless of RR order.
	for aliases[want] != "" {
		want = aliases[want]
		if seen[want] {
			return 0
		}
		seen[want] = true
	}
	if !found || terminal != want || len(seen) != len(aliases)+1 {
		return 0
	}
	return ttl
}

func matchesDomain(host, rule string) bool {
	kind, v, _ := strings.Cut(rule, ":")
	if kind == "tree" {
		// Explicit opt-in recursive labels. One DP row, bounded by the
		// validated DNS name lengths. No backtracking over ** combinations.
		labels := strings.Split(host, ".")
		row := make([]bool, len(labels)+1)
		row[0] = true
		for _, part := range strings.Split(v, ".") {
			if part == "**" {
				for j := 1; j < len(row); j++ {
					row[j] = row[j] || row[j-1]
				}
				continue
			}
			for j := len(labels); j > 0; j-- {
				match := false
				if row[j-1] {
					match, _ = path.Match(part, labels[j-1])
				}
				row[j] = match
			}
			row[0] = false
		}
		return row[len(labels)]
	}
	if kind == "glob" {
		// DNS labels become path components. * and ? cannot cross them.
		ok, err := path.Match(strings.ReplaceAll(v, ".", "/"), strings.ReplaceAll(host, ".", "/"))
		return err == nil && ok
	}
	return kind == "wildcard" && strings.HasSuffix(host, v[1:]) || kind == "suffix" && (host == v || strings.HasSuffix(host, "."+v)) || kind == "exact" && host == v || kind == "keyword" && strings.Contains(host, v)
}
