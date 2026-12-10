package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/common/yaml"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	T "github.com/metacubex/mihomo/tunnel"
)

const (
	// defaultWGResolutionDelay is RFC 8305's Resolution Delay: how long a
	// non-preferred family's answer waits for the preferred one.
	defaultWGResolutionDelay    = 50 * time.Millisecond
	defaultWGFailoverDelay      = 1500 * time.Millisecond
	minDynamicWGFailoverDelay   = 200 * time.Millisecond
	wgMaxCandidates             = 4
	wgEvictAfterConsecutiveFail = 2
)

var (
	// ErrWGTunnelIPv4Only is returned immediately when an IPv6 destination is
	// dialed through an IPv4-only WireGuard tunnel, avoiding blackhole timeouts.
	ErrWGTunnelIPv4Only = errors.New("wireguard tunnel is IPv4-only: IPv6 destination unsupported")
	// ErrWGTunnelIPv6Only is returned immediately when an IPv4 destination is
	// dialed through an IPv6-only WireGuard tunnel.
	ErrWGTunnelIPv6Only = errors.New("wireguard tunnel is IPv6-only: IPv4 destination unsupported")
)

type wgResolveFunc func(ctx context.Context, host string) (v4 []netip.Addr, v6 []netip.Addr, err error)
type wgLookupFunc func(ctx context.Context, host string, v6 bool) ([]netip.Addr, error)
type wgChildBuilderFunc func(candidate netip.Addr) (C.ProxyAdapter, error)
type wgInnerResolveFunc func(ctx context.Context, host string) (netip.Addr, error)

// dualStackWG wraps a Mihomo WireGuard ProxyAdapter to separate:
//
//  1. Outer endpoint IP family & handshake failover: resolves BOTH A and AAAA
//     records for single-peer domain endpoints, orders them by preference
//     (interleaving families per RFC 8305) and tries them one device at a
//     time, each for a bounded probe, so an unreachable or blackholed
//     address family switches to the other. The working endpoint's device
//     is the only one alive; it is replaced on repeated failures and
//     dropped on a network switch.
//  2. Inner tunnel IP family isolation: derives tunnel capability from local
//     `ip` / `ipv6` prefixes so an IPv4-only tunnel never stalls on IPv6
//     destinations — WITHOUT locking the outer endpoint to IPv4 (so an
//     IPv4-only tunnel can still connect over an IPv6-only or dual-stack outer
//     endpoint).
type dualStackWG struct {
	base C.ProxyAdapter
	raw  map[string]any
	name string

	outerHost          string
	isSinglePeerDomain bool
	remoteDNS          bool
	hasV4Tunnel        bool
	hasV6Tunnel        bool
	outerPolicy        C.DNSPrefer
	innerPolicy        C.DNSPrefer

	failoverDelay   time.Duration
	resolutionDelay time.Duration
	// lookupOuter resolves one address family of the endpoint; both run at
	// once (RFC 8305). resolveOuter, when set, replaces both with one
	// blocking call (tests of the dial logic).
	lookupOuter    wgLookupFunc
	resolveOuter   wgResolveFunc
	buildChild     wgChildBuilderFunc
	innerResolveV4 wgInnerResolveFunc
	innerResolveV6 wgInnerResolveFunc

	// switchMu serializes every change to the slot: at most one device
	// exists at any time. mu guards the fields below and is never held
	// across a dial or a Close.
	switchMu sync.Mutex
	// life ends with Close and cancels a switch still walking candidates.
	life     context.Context
	stopLife context.CancelFunc

	mu               sync.Mutex
	closed           bool
	generation       uint64
	activeAddr       netip.Addr
	activeChild      C.ProxyAdapter
	consecutiveFails int
	packets          map[*wgPacketConn]struct{}
}

// installWireGuardDualStack wraps every WireGuard proxy in cfg.Proxies with
// dualStackWG before ApplyConfig runs, so every proxy group referencing that
// *adapter.Proxy automatically inherits dual-stack failover and inner tunnel
// isolation without forking Mihomo.
func installWireGuardDualStack(cfg *config.Config, configYAML []byte) []*dualStackWG {
	rawByName := extractWireGuardRawSpecs(configYAML)
	if len(rawByName) == 0 {
		return nil
	}
	var installed []*dualStackWG
	for name, px := range cfg.Proxies {
		ap, ok := px.(*adapter.Proxy)
		if !ok || ap.Type() != C.WireGuard {
			continue
		}
		raw, ok := rawByName[name]
		if !ok {
			continue
		}
		wrapped := newDualStackWG(ap.ProxyAdapter, raw)
		ap.ProxyAdapter = wrapped
		installed = append(installed, wrapped)
	}
	return installed
}

func extractWireGuardRawSpecs(configYAML []byte) map[string]map[string]any {
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(configYAML, &doc); err != nil {
		return nil
	}
	out := make(map[string]map[string]any)
	for _, m := range doc.Proxies {
		if !strings.EqualFold(stringVal(m["type"]), "wireguard") {
			continue
		}
		name := strings.TrimSpace(stringVal(m["name"]))
		if name == "" {
			continue
		}
		out[name] = m
	}
	return out
}

func newDualStackWG(base C.ProxyAdapter, raw map[string]any) *dualStackWG {
	hasV4 := strings.TrimSpace(stringVal(raw["ip"])) != ""
	hasV6 := strings.TrimSpace(stringVal(raw["ipv6"])) != ""
	userPref := parseIPVersionPref(stringVal(raw["ip-version"]))
	innerPolicy := deriveInnerPolicy(hasV4, hasV6, userPref)
	outerPolicy := deriveOuterPolicy(userPref)

	outerHost, isSinglePeer := extractSinglePeerServer(raw)
	isDomain := isSinglePeer && outerHost != "" && !isIPAddress(outerHost)

	remoteDNS := false
	if b, ok := raw["remote-dns-resolve"].(bool); ok && b {
		if dnsList, ok := raw["dns"].([]any); ok && len(dnsList) > 0 {
			remoteDNS = true
		}
	}

	w := &dualStackWG{
		base:               base,
		raw:                deepCopyMap(raw),
		name:               base.Name(),
		outerHost:          outerHost,
		isSinglePeerDomain: isDomain,
		remoteDNS:          remoteDNS,
		hasV4Tunnel:        hasV4,
		hasV6Tunnel:        hasV6,
		outerPolicy:        outerPolicy,
		innerPolicy:        innerPolicy,
		failoverDelay:      defaultWGFailoverDelay,
		resolutionDelay:    defaultWGResolutionDelay,
	}
	w.life, w.stopLife = context.WithCancel(context.Background())
	w.lookupOuter = defaultLookupOuter
	w.buildChild = w.defaultBuildChild
	w.innerResolveV4 = func(ctx context.Context, host string) (netip.Addr, error) {
		return resolver.ResolveIPv4WithResolver(ctx, host, resolver.DefaultResolver)
	}
	w.innerResolveV6 = func(ctx context.Context, host string) (netip.Addr, error) {
		return resolver.ResolveIPv6WithResolver(ctx, host, resolver.DefaultResolver)
	}
	return w
}

func parseIPVersionPref(v string) C.DNSPrefer {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "ipv4":
		return C.IPv4Only
	case "ipv6":
		return C.IPv6Only
	case "ipv4-prefer":
		return C.IPv4Prefer
	case "ipv6-prefer":
		return C.IPv6Prefer
	default:
		return C.DualStack
	}
}

// deriveInnerPolicy separates inner tunnel capability from outer endpoint
// resolution: single-stack tunnels strictly enforce their own address family,
// while dual-stack tunnels follow the user's ip-version preference.
func deriveInnerPolicy(hasV4, hasV6 bool, userPref C.DNSPrefer) C.DNSPrefer {
	if hasV4 && !hasV6 {
		return C.IPv4Only
	}
	if !hasV4 && hasV6 {
		return C.IPv6Only
	}
	return userPref
}

// deriveOuterPolicy selects outer endpoint ordering. Unless the user explicitly
// pinned ip-version to ipv4 or ipv6, outer resolution stays dual-stack (with
// ipv4-prefer as default so IPv4 is tried first and IPv6 serves as automatic
// failover — or primary if the domain only publishes AAAA records).
func deriveOuterPolicy(userPref C.DNSPrefer) C.DNSPrefer {
	switch userPref {
	case C.IPv4Only, C.IPv6Only, C.IPv6Prefer:
		return userPref
	default:
		return C.IPv4Prefer
	}
}

func extractSinglePeerServer(raw map[string]any) (string, bool) {
	if peersRaw, ok := raw["peers"]; ok && peersRaw != nil {
		if peers, ok := peersRaw.([]any); ok && len(peers) > 0 {
			if len(peers) > 1 {
				return "", false
			}
			if pm, ok := peers[0].(map[string]any); ok {
				return strings.TrimSpace(stringVal(pm["server"])), true
			}
			return "", false
		}
	}
	return strings.TrimSpace(stringVal(raw["server"])), true
}

func isIPAddress(host string) bool {
	h := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(host), "]"), "[")
	_, err := netip.ParseAddr(h)
	return err == nil
}

func defaultLookupOuter(ctx context.Context, host string, v6 bool) ([]netip.Addr, error) {
	if v6 {
		return resolver.LookupIPv6WithResolver(ctx, host, resolver.ProxyServerHostResolver)
	}
	return resolver.LookupIPv4WithResolver(ctx, host, resolver.ProxyServerHostResolver)
}

// wgFamily is one address family's answer.
type wgFamily struct {
	v6  bool
	ips []netip.Addr
	err error
}

// resolveCandidates returns the endpoint candidates to start with and, when
// the other family has not answered yet, a channel that delivers it once.
// It never waits for a slow family (RFC 8305): the preferred family's answer
// is used at once, a non-preferred one after at most resolutionDelay. The
// lookups end with ctx, so the caller cancels it to drop a late answer.
func (w *dualStackWG) resolveCandidates(ctx context.Context) ([]netip.Addr, <-chan wgFamily, error) {
	if w.resolveOuter != nil {
		v4, v6, err := w.resolveOuter(ctx, w.outerHost)
		if err != nil {
			return nil, nil, err
		}
		return w.usable(orderWGCandidates(v4, v6, w.outerPolicy))
	}
	ordered := func(families ...wgFamily) []netip.Addr {
		var v4, v6 []netip.Addr
		for _, f := range families {
			if f.v6 {
				v6 = f.ips
			} else {
				v4 = f.ips
			}
		}
		return orderWGCandidates(v4, v6, w.outerPolicy)
	}
	answers := make(chan wgFamily, 2)
	lookup := func(v6 bool) {
		go func() {
			ips, err := w.lookupOuter(ctx, w.outerHost, v6)
			answers <- wgFamily{v6: v6, ips: ips, err: err}
		}()
	}
	wait := func() (wgFamily, error) {
		select {
		case f := <-answers:
			return f, nil
		case <-ctx.Done():
			return wgFamily{}, fmt.Errorf("resolve %s: %w", w.outerHost, ctx.Err())
		}
	}
	switch w.outerPolicy {
	case C.IPv4Only, C.IPv6Only:
		lookup(w.outerPolicy == C.IPv6Only)
		only, err := wait()
		if err != nil {
			return nil, nil, err
		}
		if len(only.ips) == 0 {
			return nil, nil, resolveError(w.outerHost, only)
		}
		return w.usable(ordered(only))
	}
	preferV6 := w.outerPolicy == C.IPv6Prefer
	lookup(false)
	lookup(true)
	first, err := wait()
	if err != nil {
		return nil, nil, err
	}
	if len(first.ips) == 0 {
		// Nothing to start with: the other family is all there is.
		second, err := wait()
		if err != nil {
			return nil, nil, err
		}
		if len(second.ips) == 0 {
			return nil, nil, resolveError(w.outerHost, first, second)
		}
		return w.usable(ordered(second))
	}
	if first.v6 != preferV6 {
		delay := time.NewTimer(w.resolutionDelay)
		defer delay.Stop()
		select {
		case second := <-answers:
			return w.usable(ordered(first, second))
		case <-delay.C:
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("resolve %s: %w", w.outerHost, ctx.Err())
		}
	}
	candidates, _, err := w.usable(ordered(first))
	return candidates, answers, err
}

func (w *dualStackWG) usable(candidates []netip.Addr) ([]netip.Addr, <-chan wgFamily, error) {
	if len(candidates) == 0 {
		return nil, nil, fmt.Errorf("wireguard endpoint %s: no usable %s addresses", w.outerHost, w.outerPolicy)
	}
	return candidates, nil, nil
}

func resolveError(host string, families ...wgFamily) error {
	var parts []string
	for _, f := range families {
		family := "ipv4"
		if f.v6 {
			family = "ipv6"
		}
		if f.err != nil {
			parts = append(parts, fmt.Sprintf("%s=%v", family, f.err))
		}
	}
	if len(parts) == 0 {
		return fmt.Errorf("resolve %s: no A or AAAA records", host)
	}
	return fmt.Errorf("resolve %s: %s", host, strings.Join(parts, "; "))
}

// mergeLate adds a late family to the candidates not tried yet, keeping the
// families interleaved and the total within wgMaxCandidates.
func (w *dualStackWG) mergeLate(candidates []netip.Addr, next int, late wgFamily, exclude netip.Addr) []netip.Addr {
	seen := make(map[netip.Addr]bool, len(candidates))
	for _, a := range candidates {
		seen[a] = true
	}
	var fresh []netip.Addr
	for _, a := range orderWGCandidates(familyOf(late, false), familyOf(late, true), w.outerPolicy) {
		if !seen[a] && a != exclude {
			fresh = append(fresh, a)
		}
	}
	rest := candidates[next:]
	merged := append([]netip.Addr(nil), candidates[:next]...)
	for i := 0; i < len(rest) || i < len(fresh); i++ {
		if i < len(fresh) {
			merged = append(merged, fresh[i])
		}
		if i < len(rest) {
			merged = append(merged, rest[i])
		}
	}
	if len(merged) > wgMaxCandidates && next < wgMaxCandidates {
		merged = merged[:wgMaxCandidates]
	}
	return merged
}

func familyOf(f wgFamily, v6 bool) []netip.Addr {
	if f.v6 == v6 {
		return f.ips
	}
	return nil
}

// orderWGCandidates deduplicates, unmaps, and orders A/AAAA candidates.
// For dual-stack policies it interleaves address families (RFC 8305) so the
// very first failover crosses from IPv4 to IPv6 (or vice versa) instead of
// timing out across multiple dead addresses of the same family.
func orderWGCandidates(v4, v6 []netip.Addr, policy C.DNSPrefer) []netip.Addr {
	clean := func(in []netip.Addr, wantV4 bool) []netip.Addr {
		seen := make(map[netip.Addr]struct{}, len(in))
		out := make([]netip.Addr, 0, len(in))
		for _, a := range in {
			if !a.IsValid() {
				continue
			}
			a = a.Unmap()
			if wantV4 && !a.Is4() {
				continue
			}
			if !wantV4 && !a.Is6() {
				continue
			}
			if _, dup := seen[a]; dup {
				continue
			}
			seen[a] = struct{}{}
			out = append(out, a)
		}
		return out
	}

	f4 := clean(v4, true)
	f6 := clean(v6, false)

	capOut := func(in []netip.Addr) []netip.Addr {
		if len(in) > wgMaxCandidates {
			return in[:wgMaxCandidates]
		}
		return in
	}

	switch policy {
	case C.IPv4Only:
		return capOut(f4)
	case C.IPv6Only:
		return capOut(f6)
	}

	first, second := f4, f6
	if policy == C.IPv6Prefer {
		first, second = f6, f4
	}
	out := make([]netip.Addr, 0, min(wgMaxCandidates, len(first)+len(second)))
	for i := 0; len(out) < wgMaxCandidates && (i < len(first) || i < len(second)); i++ {
		if i < len(first) {
			out = append(out, first[i])
		}
		if len(out) < wgMaxCandidates && i < len(second) {
			out = append(out, second[i])
		}
	}
	return out
}

func (w *dualStackWG) defaultBuildChild(candidate netip.Addr) (C.ProxyAdapter, error) {
	cloned := deepCopyMap(w.raw)
	addrStr := candidate.Unmap().String()
	if peersRaw, ok := cloned["peers"]; ok && peersRaw != nil {
		if peers, ok := peersRaw.([]any); ok && len(peers) == 1 {
			if pm, ok := peers[0].(map[string]any); ok {
				pm["server"] = addrStr
			}
		}
	}
	if _, hasServer := cloned["server"]; hasServer {
		cloned["server"] = addrStr
	}

	// Never pass ipv4/ipv6 single-stack lock into the child Mihomo WireGuard
	// adapter, because Mihomo applies it to the outer endpoint dialer too.
	// Keep prefer hints for dual-stack tunnels; single-stack inner enforcement
	// is handled strictly by prepareInnerMetadata.
	switch w.innerPolicy {
	case C.IPv4Prefer:
		cloned["ip-version"] = "ipv4-prefer"
	case C.IPv6Prefer:
		cloned["ip-version"] = "ipv6-prefer"
	default:
		delete(cloned, "ip-version")
	}

	px, err := adapter.ParseProxy(cloned, adapter.WithTunnelForAPI(T.Tunnel))
	if err != nil {
		return nil, err
	}
	return px.Adapter(), nil
}

func (w *dualStackWG) prepareInnerMetadata(ctx context.Context, metadata *C.Metadata) (*C.Metadata, error) {
	if metadata == nil {
		return nil, nil
	}
	md := *metadata
	if md.DstIP.IsValid() {
		ip := md.DstIP.Unmap()
		if w.innerPolicy == C.IPv4Only && ip.Is6() {
			return nil, ErrWGTunnelIPv4Only
		}
		if w.innerPolicy == C.IPv6Only && ip.Is4() {
			return nil, ErrWGTunnelIPv6Only
		}
		return &md, nil
	}
	if md.Host != "" && !w.remoteDNS {
		switch w.innerPolicy {
		case C.IPv4Only:
			ip, err := w.innerResolveV4(ctx, md.Host)
			if err != nil {
				return nil, fmt.Errorf("wireguard inner ipv4 resolve %s: %w", md.Host, err)
			}
			md.DstIP = ip.Unmap()
		case C.IPv6Only:
			ip, err := w.innerResolveV6(ctx, md.Host)
			if err != nil {
				return nil, fmt.Errorf("wireguard inner ipv6 resolve %s: %w", md.Host, err)
			}
			md.DstIP = ip.Unmap()
		}
	}
	return &md, nil
}

// The slot holds the only device this proxy runs. Every change to it
// happens under switchMu, and the old device is closed, synchronously,
// before the next one is built: two WireGuard devices of one peer never
// exist at the same time, not even for a moment during a switch.

var errWGClosed = errors.New("wireguard proxy closed")

// active returns the device in the slot, if any, and its generation.
func (w *dualStackWG) active() (uint64, netip.Addr, C.ProxyAdapter) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.generation, w.activeAddr, w.activeChild
}

func (w *dualStackWG) activeEndpoint() netip.Addr {
	_, addr, _ := w.active()
	return addr
}

// install puts child in the empty slot under a new generation. Must hold switchMu.
func (w *dualStackWG) install(addr netip.Addr, child C.ProxyAdapter) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		_ = child.Close()
		return errWGClosed
	}
	w.generation++
	w.activeAddr = addr
	w.activeChild = child
	w.consecutiveFails = 0
	w.mu.Unlock()
	log.Infoln("[WG-DualStack](%s) endpoint %s", w.name, addr)
	return nil
}

// evict empties the slot and closes its device and the packet conns opened
// on it before returning. Must hold switchMu.
func (w *dualStackWG) evict() {
	w.mu.Lock()
	child, packets := w.activeChild, w.packets
	w.generation++
	w.activeAddr = netip.Addr{}
	w.activeChild = nil
	w.consecutiveFails = 0
	w.packets = nil
	w.mu.Unlock()
	for pc := range packets {
		_ = pc.PacketConn.Close()
	}
	if child != nil {
		_ = child.Close()
	}
}

// ResetEndpoints drops the device after a network change; the next dial
// resolves and elects again.
func (w *dualStackWG) ResetEndpoints() {
	w.switchMu.Lock()
	defer w.switchMu.Unlock()
	w.evict()
}

func (w *dualStackWG) effectiveStagger(ctx context.Context) time.Duration {
	d := w.failoverDelay
	if d <= 0 {
		d = defaultWGFailoverDelay
	}
	if deadline, ok := ctx.Deadline(); ok {
		rem := time.Until(deadline)
		if rem > 0 {
			slice := rem / 3
			if slice < d {
				d = slice
			}
			// Keep a reasonable floor for real network deadlines, while still
			// honoring explicit sub-200ms test delays.
			floor := min(minDynamicWGFailoverDelay, w.failoverDelay)
			if d < floor {
				d = floor
			}
		}
	}
	return d
}

// targetAnswered reports a failure that proves the tunnel works: the
// destination itself refused the connection through it.
func targetAnswered(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "connection refused") || strings.Contains(text, "connection was refused")
}

// healthy records evidence that generation gen's tunnel works.
func (w *dualStackWG) healthy(gen uint64) {
	w.mu.Lock()
	if w.generation == gen {
		w.consecutiveFails = 0
	}
	w.mu.Unlock()
}

// suspect counts a failure through generation gen and reports when enough
// have accumulated to try another endpoint. A failure on a device that was
// already replaced counts for nothing.
func (w *dualStackWG) suspect(gen uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.generation != gen || w.activeChild == nil {
		return false
	}
	w.consecutiveFails++
	if w.consecutiveFails < wgEvictAfterConsecutiveFail {
		return false
	}
	w.consecutiveFails = 0
	return true
}

// DialContext implements C.ProxyAdapter.
func (w *dualStackWG) DialContext(ctx context.Context, metadata *C.Metadata) (C.Conn, error) {
	md, err := w.prepareInnerMetadata(ctx, metadata)
	if err != nil {
		return nil, err
	}
	if !w.isSinglePeerDomain {
		return w.base.DialContext(ctx, md)
	}
	gen, addr, child := w.active()
	if child == nil {
		return w.dialSwitch(ctx, md, gen, netip.Addr{})
	}
	conn, err := child.DialContext(ctx, md)
	switch {
	case err == nil:
		w.healthy(gen)
		return conn, nil
	case ctx.Err() != nil:
		return nil, err
	case targetAnswered(err):
		w.healthy(gen)
		return nil, err
	case !w.suspect(gen):
		return nil, err
	}
	// Repeated failures may be the endpoint or only the destinations: the
	// same destination is tried through the other endpoints, one device at
	// a time, and addr comes back if none of them gets through either.
	conn, peerErr := w.dialSwitch(ctx, md, gen, addr)
	if peerErr != nil {
		return nil, fmt.Errorf("%w (no other endpoint reached it either: %v)", err, peerErr)
	}
	log.Warnln("[WG-DualStack](%s) endpoint %s failed where another succeeded; switched", w.name, addr)
	return conn, nil
}

// dialSwitch replaces the device generation seen ran on, unless another
// caller already did while this one waited for switchMu.
func (w *dualStackWG) dialSwitch(ctx context.Context, md *C.Metadata, seen uint64, prev netip.Addr) (C.Conn, error) {
	w.switchMu.Lock()
	defer w.switchMu.Unlock()
	if gen, _, child := w.active(); gen != seen && child != nil {
		return child.DialContext(ctx, md)
	}
	return handoff(w, ctx, prev, func(ctx context.Context, child C.ProxyAdapter) (C.Conn, error) {
		mdCopy := *md
		return child.DialContext(ctx, &mdCopy)
	})
}

// handoff replaces the device in the slot. Must hold switchMu.
//
// It closes the current device, resolves the endpoint and walks its
// candidates other than prev one at a time: build, probe for at most
// effectiveStagger, and on failure close that device before building the
// next. A family that resolves late joins the walk. The first candidate
// whose probe passes, or whose destination answers, is installed; probe nil
// installs the first that builds. If none does and prev is set, prev is
// built again and installed, so that a destination no endpoint reaches does
// not leave the proxy without a tunnel.
func handoff[T io.Closer](w *dualStackWG, ctx context.Context, prev netip.Addr, probe func(context.Context, C.ProxyAdapter) (T, error)) (T, error) {
	var zero T
	if w.life.Err() != nil {
		return zero, errWGClosed
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // also ends a slow family's lookup
	defer context.AfterFunc(w.life, cancel)()
	w.evict()

	var errs []string
	candidates, late, err := w.resolveCandidates(ctx)
	if err != nil {
		errs = append(errs, err.Error())
	}
	candidates = without(candidates, prev)
	timeout := w.effectiveStagger(ctx)
walk:
	for i := 0; i < len(candidates) || late != nil; i++ {
		if i == len(candidates) {
			select {
			case f := <-late:
				late = nil
				candidates = w.mergeLate(candidates, i, f, prev)
				i--
				continue
			case <-ctx.Done():
				break walk
			}
		}
		addr := candidates[i]
		result, err := tryCandidate(w, ctx, addr, timeout, probe)
		if err == nil || targetAnswered(err) || errors.Is(err, errWGClosed) {
			return result, err
		}
		errs = append(errs, fmt.Sprintf("%s: %v", addr, err))
		if ctx.Err() != nil {
			break
		}
		select {
		case f := <-late:
			late = nil
			candidates = w.mergeLate(candidates, i+1, f, prev)
		default:
		}
	}
	if len(errs) == 0 {
		errs = append(errs, "no endpoint other than "+prev.String())
	}
	failed := fmt.Errorf("wireguard %s: %s", w.outerHost, strings.Join(errs, "; "))
	if prev.IsValid() {
		child, err := w.buildChild(prev)
		if err == nil {
			err = w.install(prev, child)
		}
		if err != nil {
			return zero, fmt.Errorf("%w; endpoint %s not restored: %v", failed, prev, err)
		}
		return zero, fmt.Errorf("%w; kept endpoint %s", failed, prev)
	}
	return zero, failed
}

// tryCandidate builds one device for addr and probes it. A device that
// fails is closed before this returns.
func tryCandidate[T io.Closer](w *dualStackWG, ctx context.Context, addr netip.Addr, timeout time.Duration, probe func(context.Context, C.ProxyAdapter) (T, error)) (T, error) {
	var zero T
	child, err := w.buildChild(addr)
	if err != nil {
		return zero, err
	}
	if probe == nil {
		return zero, w.install(addr, child)
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	result, err := probe(probeCtx, child)
	cancel()
	if err != nil && !targetAnswered(err) {
		_ = child.Close()
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("no answer within %s: %w", timeout, err)
		}
		return zero, err
	}
	if ierr := w.install(addr, child); ierr != nil {
		if err == nil {
			_ = result.Close()
		}
		return zero, ierr
	}
	return result, err
}

func without(candidates []netip.Addr, exclude netip.Addr) []netip.Addr {
	if !exclude.IsValid() {
		return candidates
	}
	out := candidates[:0:0]
	for _, a := range candidates {
		if a != exclude {
			out = append(out, a)
		}
	}
	return out
}

// ListenPacketContext implements C.ProxyAdapter. UDP runs on the same
// device as TCP. A device that cannot open a session is replaced as a
// dial would be; one that opens sessions which never hear back (a QUIC
// black hole) is replaced once its packet conns have reported it.
func (w *dualStackWG) ListenPacketContext(ctx context.Context, metadata *C.Metadata) (C.PacketConn, error) {
	md, err := w.prepareInnerMetadata(ctx, metadata)
	if err != nil {
		return nil, err
	}
	if !w.isSinglePeerDomain {
		return w.base.ListenPacketContext(ctx, md)
	}
	gen, addr, child := w.active()
	if child == nil {
		return w.listenSwitch(ctx, md, gen, netip.Addr{})
	}
	pc, err := child.ListenPacketContext(ctx, md)
	if err == nil {
		return w.track(gen, pc)
	}
	if ctx.Err() != nil {
		return nil, err
	}
	pc, peerErr := w.listenSwitch(ctx, md, gen, addr)
	if peerErr != nil {
		return nil, fmt.Errorf("wireguard %s udp failed on %s: %w (others: %v)", w.outerHost, addr, err, peerErr)
	}
	log.Warnln("[WG-DualStack](%s) endpoint %s could not open UDP; switched", w.name, addr)
	return pc, nil
}

func (w *dualStackWG) listenSwitch(ctx context.Context, md *C.Metadata, seen uint64, prev netip.Addr) (C.PacketConn, error) {
	w.switchMu.Lock()
	defer w.switchMu.Unlock()
	if gen, _, child := w.active(); gen != seen && child != nil {
		pc, err := child.ListenPacketContext(ctx, md)
		if err != nil {
			return nil, err
		}
		return w.track(gen, pc)
	}
	pc, err := handoff(w, ctx, prev, func(ctx context.Context, child C.ProxyAdapter) (C.PacketConn, error) {
		mdCopy := *md
		return child.ListenPacketContext(ctx, &mdCopy)
	})
	if err != nil {
		return nil, err
	}
	gen, _, _ := w.active()
	return w.track(gen, pc)
}

// track wraps pc, opened on generation gen, so that its failures count
// against that device and a switch closes it. evict bumps the generation
// and takes the conns under mu, so a conn is either closed by it or
// refused here.
func (w *dualStackWG) track(gen uint64, pc C.PacketConn) (C.PacketConn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.generation != gen || w.activeChild == nil {
		_ = pc.Close()
		return nil, fmt.Errorf("wireguard %s: endpoint switched while opening udp", w.outerHost)
	}
	wpc := &wgPacketConn{PacketConn: pc, w: w, gen: gen}
	if w.packets == nil {
		w.packets = make(map[*wgPacketConn]struct{})
	}
	w.packets[wpc] = struct{}{}
	return wpc, nil
}

// packetFault counts a failed UDP exchange on generation gen and, at the
// threshold, moves the proxy to another endpoint. There is no destination
// to probe from a read, so the next device that builds is installed; if
// it is dark too, its own packet conns report it in turn.
func (w *dualStackWG) packetFault(gen uint64) {
	if !w.suspect(gen) {
		return
	}
	w.switchMu.Lock()
	defer w.switchMu.Unlock()
	cur, addr, child := w.active()
	if cur != gen || child == nil {
		return
	}
	ctx, cancel := context.WithTimeout(w.life, w.effectiveStagger(context.Background())*wgMaxCandidates)
	defer cancel()
	if _, err := handoff[C.PacketConn](w, ctx, addr, nil); err != nil {
		log.Warnln("[WG-DualStack](%s) endpoint %s lost UDP replies: %v", w.name, addr, err)
		return
	}
	log.Warnln("[WG-DualStack](%s) endpoint %s lost UDP replies; switched to %s", w.name, addr, w.activeEndpoint())
}

// wgPacketConn is a packet conn on one device generation. A read that
// times out after a write was never answered, as in a black hole, counts
// as a failure of that device; a timeout with nothing sent is just idle.
type wgPacketConn struct {
	C.PacketConn
	w        *dualStackWG
	gen      uint64
	awaiting atomic.Bool
}

func (c *wgPacketConn) Upstream() any { return c.PacketConn }

func (c *wgPacketConn) read(err error) {
	switch {
	case err == nil:
		c.awaiting.Store(false)
		c.w.healthy(c.gen)
	case errors.Is(err, net.ErrClosed):
	case isTimeout(err) && !c.awaiting.Load():
	default:
		c.awaiting.Store(false)
		c.w.packetFault(c.gen)
	}
}

func (c *wgPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)
	c.read(err)
	return n, addr, err
}

func (c *wgPacketConn) WaitReadFrom() ([]byte, func(), net.Addr, error) {
	data, put, addr, err := c.PacketConn.WaitReadFrom()
	c.read(err)
	return data, put, addr, err
}

func (c *wgPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, addr)
	switch {
	case err == nil:
		c.awaiting.Store(true)
	case !errors.Is(err, net.ErrClosed):
		c.w.packetFault(c.gen)
	}
	return n, err
}

func (c *wgPacketConn) Close() error {
	c.w.mu.Lock()
	delete(c.w.packets, c)
	c.w.mu.Unlock()
	return c.PacketConn.Close()
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Metadata & lifecycle delegation to base C.ProxyAdapter.
func (w *dualStackWG) Name() string                         { return w.base.Name() }
func (w *dualStackWG) Type() C.AdapterType                  { return w.base.Type() }
func (w *dualStackWG) Addr() string                         { return w.base.Addr() }
func (w *dualStackWG) SupportUDP() bool                     { return w.base.SupportUDP() }
func (w *dualStackWG) SupportUOT() bool                     { return w.base.SupportUOT() }
func (w *dualStackWG) ProxyInfo() C.ProxyInfo               { return w.base.ProxyInfo() }
func (w *dualStackWG) MarshalJSON() ([]byte, error)         { return w.base.MarshalJSON() }
func (w *dualStackWG) IsL3Protocol(m *C.Metadata) bool      { return w.base.IsL3Protocol(m) }
func (w *dualStackWG) Unwrap(m *C.Metadata, t bool) C.Proxy { return w.base.Unwrap(m, t) }

func (w *dualStackWG) Close() error {
	w.stopLife()
	w.switchMu.Lock()
	defer w.switchMu.Unlock()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.mu.Unlock()
	w.evict()
	return w.base.Close()
}

func stringVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopyValue(v)
	}
	return out
}

func deepCopyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return deepCopyMap(x)
	case []any:
		cp := make([]any, len(x))
		for i := range x {
			cp[i] = deepCopyValue(x[i])
		}
		return cp
	default:
		return v
	}
}
