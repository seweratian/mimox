package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter"
	N "github.com/metacubex/mihomo/common/net"
	C "github.com/metacubex/mihomo/constant"
)

type fakeConn struct {
	N.ExtendedConn
	endpoint netip.Addr
	closed   atomic.Bool
}

func (c *fakeConn) Chains() C.Chain               { return nil }
func (c *fakeConn) ProviderChains() C.Chain       { return nil }
func (c *fakeConn) AppendToChains(C.ProxyAdapter) {}
func (c *fakeConn) RemoteDestination() string     { return c.endpoint.String() }
func (c *fakeConn) Upstream() any                 { return nil }
func (c *fakeConn) Close() error                  { c.closed.Store(true); return nil }

type fakeAdapter struct {
	name      string
	dialFn    func(ctx context.Context, md *C.Metadata) (C.Conn, error)
	packetFn  func(ctx context.Context, md *C.Metadata) (C.PacketConn, error)
	closed    atomic.Bool
	dialCalls atomic.Int32
}

func (f *fakeAdapter) Name() string                     { return f.name }
func (f *fakeAdapter) Type() C.AdapterType              { return C.WireGuard }
func (f *fakeAdapter) Addr() string                     { return "wg.example.com:51820" }
func (f *fakeAdapter) SupportUDP() bool                 { return true }
func (f *fakeAdapter) SupportUOT() bool                 { return false }
func (f *fakeAdapter) ProxyInfo() C.ProxyInfo           { return C.ProxyInfo{} }
func (f *fakeAdapter) MarshalJSON() ([]byte, error)     { return []byte(`{"type":"WireGuard"}`), nil }
func (f *fakeAdapter) IsL3Protocol(*C.Metadata) bool    { return true }
func (f *fakeAdapter) Unwrap(*C.Metadata, bool) C.Proxy { return nil }
func (f *fakeAdapter) Close() error                     { f.closed.Store(true); return nil }
func (f *fakeAdapter) DialContext(ctx context.Context, md *C.Metadata) (C.Conn, error) {
	f.dialCalls.Add(1)
	if f.dialFn != nil {
		return f.dialFn(ctx, md)
	}
	return nil, errors.New("not implemented")
}
func (f *fakeAdapter) ListenPacketContext(ctx context.Context, md *C.Metadata) (C.PacketConn, error) {
	if f.packetFn != nil {
		return f.packetFn(ctx, md)
	}
	return nil, errors.New("not implemented")
}

var (
	f3V4 = netip.MustParseAddr("198.51.100.1")
	f3V6 = netip.MustParseAddr("2001:db8::1")
	dst  = netip.MustParseAddr("203.0.113.9")
)

func f3Raw(extra map[string]any) map[string]any {
	raw := map[string]any{"name": "wg-he", "type": "wireguard", "server": "he.example.com", "port": 51820, "ip": "10.14.0.2/16"}
	for k, v := range extra {
		raw[k] = v
	}
	return raw
}

func bothFamilies(context.Context, string) ([]netip.Addr, []netip.Addr, error) {
	return []netip.Addr{f3V4}, []netip.Addr{f3V6}, nil
}

// wgRig builds a fresh fake WireGuard device for every buildChild and
// records each build and close. Its cleanup, run for every test, fails
// the test if two devices were ever alive at once or if a device or a
// packet conn is still open after Close.
type wgRig struct {
	w       *dualStackWG
	dial    func(ep netip.Addr, ctx context.Context, md *C.Metadata) (C.Conn, error)
	listen  func(ep netip.Addr, ctx context.Context, md *C.Metadata) (C.PacketConn, error)
	live    atomic.Int32
	maxLive atomic.Int32
	packets atomic.Int32

	mu      sync.Mutex
	events  []string
	devices map[netip.Addr]*rigDevice
}

type rigDevice struct {
	fakeAdapter
	r    *wgRig
	ep   netip.Addr
	once sync.Once
}

func (d *rigDevice) Close() error {
	d.once.Do(func() {
		d.closed.Store(true)
		d.r.live.Add(-1)
		d.r.event("close " + d.ep.String())
	})
	return nil
}

func newWGRig(t *testing.T, raw map[string]any, resolve wgResolveFunc) *wgRig {
	r := &wgRig{devices: map[netip.Addr]*rigDevice{}}
	r.dial = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.Conn, error) {
		return &fakeConn{endpoint: ep}, nil
	}
	r.listen = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.PacketConn, error) {
		return r.packet(ep, false), nil
	}
	w := newDualStackWG(&fakeAdapter{name: stringVal(raw["name"])}, raw)
	w.failoverDelay = 40 * time.Millisecond
	w.resolveOuter = resolve
	w.buildChild = r.build
	w.innerResolveV4 = func(context.Context, string) (netip.Addr, error) {
		return netip.MustParseAddr("93.184.216.34"), nil
	}
	w.innerResolveV6 = func(context.Context, string) (netip.Addr, error) {
		return netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946"), nil
	}
	r.w = w
	t.Cleanup(func() {
		_ = w.Close()
		if n := r.maxLive.Load(); n > 1 {
			t.Errorf("%d WireGuard devices were alive at once; events %v", n, r.log())
		}
		if n := r.live.Load(); n != 0 {
			t.Errorf("%d devices still open after Close", n)
		}
		if n := r.packets.Load(); n != 0 {
			t.Errorf("%d packet conns still open after Close", n)
		}
	})
	return r
}

func (r *wgRig) build(ep netip.Addr) (C.ProxyAdapter, error) {
	n := r.live.Add(1)
	for m := r.maxLive.Load(); n > m && !r.maxLive.CompareAndSwap(m, n); m = r.maxLive.Load() {
	}
	r.event("build " + ep.String())
	d := &rigDevice{fakeAdapter: fakeAdapter{name: ep.String()}, r: r, ep: ep}
	d.dialFn = func(ctx context.Context, md *C.Metadata) (C.Conn, error) {
		if d.closed.Load() {
			return nil, net.ErrClosed
		}
		return r.dial(ep, ctx, md)
	}
	d.packetFn = func(ctx context.Context, md *C.Metadata) (C.PacketConn, error) {
		if d.closed.Load() {
			return nil, net.ErrClosed
		}
		return r.listen(ep, ctx, md)
	}
	r.mu.Lock()
	r.devices[ep] = d
	r.mu.Unlock()
	return d, nil
}

func (r *wgRig) event(e string) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *wgRig) log() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *wgRig) device(ep netip.Addr) *rigDevice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.devices[ep]
}

func (r *wgRig) assertEvents(t *testing.T, want ...string) {
	t.Helper()
	if got := r.log(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("device events %v, want %v", got, want)
	}
}

func (r *wgRig) tcp(port uint16) (C.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return r.w.DialContext(ctx, &C.Metadata{DstIP: dst, DstPort: port})
}

func (r *wgRig) udp() (C.PacketConn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return r.w.ListenPacketContext(ctx, &C.Metadata{DstIP: dst, DstPort: 443, NetWork: C.UDP})
}

// rigPacketConn answers every read, or, when dark, lets every read time
// out like a QUIC session whose replies are black-holed.
type rigPacketConn struct {
	C.PacketConn
	r        *wgRig
	endpoint netip.Addr
	dark     bool
	closed   atomic.Bool
}

func (r *wgRig) packet(ep netip.Addr, dark bool) *rigPacketConn {
	r.packets.Add(1)
	return &rigPacketConn{r: r, endpoint: ep, dark: dark}
}

func (c *rigPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	_, _, addr, err := c.WaitReadFrom()
	return len(p), addr, err
}

func (c *rigPacketConn) WaitReadFrom() ([]byte, func(), net.Addr, error) {
	switch {
	case c.closed.Load():
		return nil, nil, nil, net.ErrClosed
	case c.dark:
		return nil, nil, nil, os.ErrDeadlineExceeded
	}
	return []byte{1}, func() {}, net.UDPAddrFromAddrPort(netip.AddrPortFrom(dst, 443)), nil
}

func (c *rigPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return len(p), nil
}

func (c *rigPacketConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.r.packets.Add(-1)
	}
	return nil
}

func endpointOf(pc C.PacketConn) netip.Addr {
	return pc.(*wgPacketConn).PacketConn.(*rigPacketConn).endpoint
}

// stagedLookup answers A after a and AAAA after aaaa (or when its context
// ends), counting lookups still running.
type stagedLookup struct {
	a, aaaa time.Duration
	running atomic.Int32
}

func (l *stagedLookup) lookup(ctx context.Context, _ string, v6 bool) ([]netip.Addr, error) {
	l.running.Add(1)
	defer l.running.Add(-1)
	wait, addr := l.a, f3V4
	if v6 {
		wait, addr = l.aaaa, f3V6
	}
	select {
	case <-time.After(wait):
		return []netip.Addr{addr}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *wgRig) useLookup(l *stagedLookup) {
	r.w.resolveOuter, r.w.lookupOuter = nil, l.lookup
}

func waitNoLookups(t *testing.T, l *stagedLookup) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for l.running.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d lookups still running after the dial returned", l.running.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func blackHole(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestOrderWGCandidatesInterleavesFamilies(t *testing.T) {
	v4 := []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("1.1.1.2")}
	v6 := []netip.Addr{netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8::2")}

	gotV4Pref := orderWGCandidates(v4, v6, C.IPv4Prefer)
	wantV4Pref := []netip.Addr{v4[0], v6[0], v4[1], v6[1]}
	if len(gotV4Pref) != len(wantV4Pref) {
		t.Fatalf("len=%d want %d", len(gotV4Pref), len(wantV4Pref))
	}
	for i := range wantV4Pref {
		if gotV4Pref[i] != wantV4Pref[i] {
			t.Fatalf("ipv4-prefer[%d]=%s want %s", i, gotV4Pref[i], wantV4Pref[i])
		}
	}

	gotV6Pref := orderWGCandidates(v4, v6, C.IPv6Prefer)
	if gotV6Pref[0] != v6[0] || gotV6Pref[1] != v4[0] {
		t.Fatalf("ipv6-prefer got %v, want v6 then v4 interleaved", gotV6Pref)
	}

	gotV6OnlyDomain := orderWGCandidates(nil, v6, C.IPv4Prefer)
	if len(gotV6OnlyDomain) != 2 || gotV6OnlyDomain[0] != v6[0] {
		t.Fatalf("AAAA-only domain under ipv4-prefer got %v, want %v", gotV6OnlyDomain, v6)
	}
}

// RFC 8305: a slow AAAA never holds up the first connection.
func TestDualStackWG_SlowAAAANeverBlocksTheFirstDial(t *testing.T) {
	for _, pref := range []string{"", "ipv6-prefer"} {
		t.Run("ip-version="+pref, func(t *testing.T) {
			extra := map[string]any{}
			if pref != "" {
				extra["ip-version"] = pref
				extra["ipv6"] = "fd00::2/64"
			}
			r := newWGRig(t, f3Raw(extra), nil)
			l := &stagedLookup{a: 10 * time.Millisecond, aaaa: 3 * time.Second}
			r.useLookup(l)

			start := time.Now()
			conn, err := r.tcp(443)
			took := time.Since(start)
			if err != nil || conn.RemoteDestination() != f3V4.String() {
				t.Fatalf("dial = %v, %v", conn, err)
			}
			if took > 300*time.Millisecond {
				t.Fatalf("first dial took %s behind a slow AAAA", took)
			}
			if pref == "ipv6-prefer" && took < r.w.resolutionDelay {
				t.Fatalf("A was used after %s, before the %s resolution delay for the preferred AAAA", took, r.w.resolutionDelay)
			}
			r.assertEvents(t, "build "+f3V4.String())
			waitNoLookups(t, l)
		})
	}
}

// An IPv4 endpoint that swallows the handshake costs one bounded probe;
// its device is closed before the IPv6 one is built.
func TestDualStackWG_IPv4BlackHoleSwitchesToIPv6(t *testing.T) {
	r := newWGRig(t, f3Raw(nil), bothFamilies)
	r.dial = func(ep netip.Addr, ctx context.Context, _ *C.Metadata) (C.Conn, error) {
		if ep == f3V4 {
			return nil, blackHole(ctx)
		}
		return &fakeConn{endpoint: ep}, nil
	}
	start := time.Now()
	conn, err := r.tcp(443)
	if err != nil || conn.RemoteDestination() != f3V6.String() || r.w.activeEndpoint() != f3V6 {
		t.Fatalf("dial = %v, %v; active %s", conn, err, r.w.activeEndpoint())
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the black hole held the dial for %s", took)
	}
	r.assertEvents(t, "build "+f3V4.String(), "close "+f3V4.String(), "build "+f3V6.String())
}

// An unreachable IPv6 endpoint fails over to an A record that resolved
// after the walk had started.
func TestDualStackWG_IPv6UnreachableSwitchesToALateIPv4(t *testing.T) {
	r := newWGRig(t, f3Raw(map[string]any{"ip-version": "ipv6-prefer", "ipv6": "fd00::2/64"}), nil)
	l := &stagedLookup{a: 120 * time.Millisecond, aaaa: 5 * time.Millisecond}
	r.useLookup(l)
	r.dial = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.Conn, error) {
		if ep == f3V6 {
			return nil, errors.New("connect: network is unreachable")
		}
		return &fakeConn{endpoint: ep}, nil
	}
	conn, err := r.tcp(443)
	if err != nil || conn.RemoteDestination() != f3V4.String() || r.w.activeEndpoint() != f3V4 {
		t.Fatalf("dial = %v, %v; active %s", conn, err, r.w.activeEndpoint())
	}
	r.assertEvents(t, "build "+f3V6.String(), "close "+f3V6.String(), "build "+f3V4.String())
	waitNoLookups(t, l)
}

// A destination that fails through every endpoint, or refuses, never costs
// the endpoint; a dead endpoint is replaced, its device closed at once.
func TestDualStackWG_OnlyARealEndpointFailureSwitches(t *testing.T) {
	const badPort, refusedPort = 81, 82
	r := newWGRig(t, f3Raw(nil), bothFamilies)
	var deadV4 atomic.Bool
	r.dial = func(ep netip.Addr, _ context.Context, md *C.Metadata) (C.Conn, error) {
		switch {
		case ep == f3V4 && deadV4.Load(), md.DstPort == badPort:
			return nil, errors.New("i/o timeout")
		case md.DstPort == refusedPort:
			return nil, fmt.Errorf("connect: %w", errors.New("connection refused"))
		}
		return &fakeConn{endpoint: ep}, nil
	}
	if _, err := r.tcp(443); err != nil || r.w.activeEndpoint() != f3V4 {
		t.Fatalf("first dial: %v, active %s", err, r.w.activeEndpoint())
	}

	before := len(r.log())
	for i := 0; i < 6; i++ {
		_, _ = r.tcp(refusedPort)
	}
	if len(r.log()) != before || r.w.activeEndpoint() != f3V4 {
		t.Fatalf("refusals were blamed on the endpoint: %v", r.log()[before:])
	}

	for i := 0; i < 4; i++ {
		_, err := r.tcp(badPort)
		if err == nil {
			t.Fatal("bad destination connected")
		}
		if r.w.activeEndpoint() != f3V4 {
			t.Fatalf("a bad destination evicted the endpoint after %d dials: %v", i+1, err)
		}
		if i == 1 && !strings.Contains(err.Error(), "kept endpoint "+f3V4.String()) {
			t.Fatalf("the comparison's failure is not reported clearly: %v", err)
		}
	}
	if conn, err := r.tcp(443); err != nil || conn.RemoteDestination() != f3V4.String() {
		t.Fatalf("endpoint unusable after bad destinations: %v, %v", conn, err)
	}

	deadV4.Store(true)
	old := r.device(f3V4)
	if _, err := r.tcp(443); err == nil {
		t.Fatal("first failure through a dead endpoint succeeded")
	}
	conn, err := r.tcp(443)
	if err != nil || conn.RemoteDestination() != f3V6.String() || r.w.activeEndpoint() != f3V6 {
		t.Fatalf("second failure did not switch: %v, %v, active %s", conn, err, r.w.activeEndpoint())
	}
	if !old.closed.Load() {
		t.Fatal("the dead endpoint's device was still open when the switch returned")
	}
}

// A first UDP candidate that never answers is given up after one probe,
// and the AAAA that resolved meanwhile is used.
func TestDualStackWG_UDPBlockedCandidateYieldsToALateAAAA(t *testing.T) {
	r := newWGRig(t, f3Raw(nil), nil)
	l := &stagedLookup{a: 5 * time.Millisecond, aaaa: 100 * time.Millisecond}
	r.useLookup(l)
	r.listen = func(ep netip.Addr, ctx context.Context, _ *C.Metadata) (C.PacketConn, error) {
		if ep == f3V4 {
			return nil, blackHole(ctx)
		}
		return r.packet(ep, false), nil
	}
	start := time.Now()
	pc, err := r.udp()
	if err != nil || endpointOf(pc) != f3V6 || r.w.activeEndpoint() != f3V6 {
		t.Fatalf("udp = %v, %v; active %s", pc, err, r.w.activeEndpoint())
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("a blocked candidate held UDP for %s", took)
	}
	r.assertEvents(t, "build "+f3V4.String(), "close "+f3V4.String(), "build "+f3V6.String())
	waitNoLookups(t, l)
}

// QUIC over a black hole: sessions open, but what is sent is never
// answered. Unanswered reads count against the device; at the threshold
// it is replaced and its packet conns are closed with it.
func TestDualStackWG_UDPBlackHoleSwitchesTheEndpoint(t *testing.T) {
	r := newWGRig(t, f3Raw(nil), bothFamilies)
	r.listen = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.PacketConn, error) {
		return r.packet(ep, ep == f3V4), nil
	}
	pc, err := r.udp()
	if err != nil || endpointOf(pc) != f3V4 {
		t.Fatalf("udp = %v, %v", pc, err)
	}
	inner := pc.(*wgPacketConn).PacketConn.(*rigPacketConn)
	buf := make([]byte, 16)

	// Idle: a timeout with nothing sent is not a failure.
	for i := 0; i < 3; i++ {
		if _, _, err := pc.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("read = %v", err)
		}
	}
	if r.w.activeEndpoint() != f3V4 || len(r.log()) != 1 {
		t.Fatalf("idle timeouts switched the endpoint: %v", r.log())
	}

	for i := 0; i < wgEvictAfterConsecutiveFail; i++ {
		if _, err := pc.WriteTo(buf, net.UDPAddrFromAddrPort(netip.AddrPortFrom(dst, 443))); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, _, _ = pc.ReadFrom(buf)
	}
	if r.w.activeEndpoint() != f3V6 {
		t.Fatalf("unanswered reads did not switch: active %s, events %v", r.w.activeEndpoint(), r.log())
	}
	if !inner.closed.Load() || !r.device(f3V4).closed.Load() {
		t.Fatal("the black-holed packet conn or device is still open")
	}
	r.assertEvents(t, "build "+f3V4.String(), "close "+f3V4.String(), "build "+f3V6.String())

	next, err := r.udp()
	if err != nil || endpointOf(next) != f3V6 {
		t.Fatalf("udp after the switch = %v, %v", next, err)
	}
	if _, err := next.WriteTo(buf, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := next.ReadFrom(buf); err != nil {
		t.Fatalf("the new endpoint does not answer: %v", err)
	}
}

// A network change while an election walks its candidates drops what the
// election finds: it resolved and probed on the old network.
func TestDualStackWG_ResetDuringAnElectionDropsItsResult(t *testing.T) {
	r := newWGRig(t, f3Raw(nil), bothFamilies)
	probing := make(chan struct{}, 1)
	r.dial = func(ep netip.Addr, ctx context.Context, _ *C.Metadata) (C.Conn, error) {
		if ep == f3V4 {
			probing <- struct{}{}
			return nil, blackHole(ctx)
		}
		return &fakeConn{endpoint: ep}, nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.tcp(443)
		done <- err
	}()
	<-probing
	r.w.ResetEndpoints()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ep := r.w.activeEndpoint(); ep.IsValid() {
		t.Fatalf("the election from before the reset left %s in the slot", ep)
	}
	if r.live.Load() != 0 {
		t.Fatal("the dropped device is still open")
	}
}

// TCP and UDP from many goroutines, endpoints failing and recovering, the
// network changing and the proxy closing: never two devices, nothing left.
func TestDualStackWG_ConcurrentDialsResetAndCloseKeepOneDevice(t *testing.T) {
	r := newWGRig(t, f3Raw(nil), bothFamilies)
	var down [2]atomic.Bool
	isDown := func(ep netip.Addr) bool { return down[map[bool]int{false: 0, true: 1}[ep.Is6()]].Load() }
	r.dial = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.Conn, error) {
		time.Sleep(time.Millisecond)
		if isDown(ep) {
			return nil, errors.New("i/o timeout")
		}
		return &fakeConn{endpoint: ep}, nil
	}
	r.listen = func(ep netip.Addr, _ context.Context, _ *C.Metadata) (C.PacketConn, error) {
		return r.packet(ep, isDown(ep)), nil
	}

	stop := make(chan struct{})
	var chaos, workers sync.WaitGroup
	chaos.Add(2)
	go func() {
		defer chaos.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Millisecond):
				down[i%2].Store(i%3 == 0)
			}
		}
	}()
	go func() {
		defer chaos.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(7 * time.Millisecond):
				r.w.ResetEndpoints()
			}
		}
	}()
	for g := 0; g < 6; g++ {
		workers.Add(2)
		go func() {
			defer workers.Done()
			for i := 0; i < 25; i++ {
				if conn, err := r.tcp(443); err == nil {
					_ = conn.Close()
				}
			}
		}()
		go func(keep bool) {
			defer workers.Done()
			buf := make([]byte, 8)
			for i := 0; i < 25; i++ {
				pc, err := r.udp()
				if err != nil {
					continue
				}
				_, _ = pc.WriteTo(buf, nil)
				_, _, _ = pc.ReadFrom(buf)
				if !keep {
					_ = pc.Close()
				}
			}
		}(g%2 == 0)
	}
	workers.Wait()
	close(stop)
	chaos.Wait()
	if err := r.w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tcp(443); err == nil {
		t.Fatal("a closed proxy dialed")
	}
	// newWGRig's cleanup checks the device count and that nothing is open.
}

// More than one peer, or an address literal: Mihomo's own adapter runs
// it unchanged and no device of ours is ever built.
func TestDualStackWG_MultiPeerPassesThrough(t *testing.T) {
	for name, raw := range map[string]map[string]any{
		"two peers": f3Raw(map[string]any{"peers": []any{
			map[string]any{"server": "a.example.com", "port": 51820},
			map[string]any{"server": "b.example.com", "port": 51820},
		}}),
		"literal": f3Raw(map[string]any{"server": "198.51.100.7"}),
	} {
		t.Run(name, func(t *testing.T) {
			r := newWGRig(t, raw, func(context.Context, string) ([]netip.Addr, []netip.Addr, error) {
				t.Error("a pass-through proxy resolved its endpoint")
				return nil, nil, errors.New("unexpected")
			})
			base := r.w.base.(*fakeAdapter)
			base.dialFn = func(context.Context, *C.Metadata) (C.Conn, error) { return &fakeConn{}, nil }
			var listened atomic.Int32
			base.packetFn = func(context.Context, *C.Metadata) (C.PacketConn, error) {
				listened.Add(1)
				return &rigPacketConn{}, nil
			}
			if r.w.isSinglePeerDomain {
				t.Fatal("treated as a single-peer domain")
			}
			if _, err := r.tcp(443); err != nil {
				t.Fatal(err)
			}
			pc, err := r.udp()
			if err != nil {
				t.Fatal(err)
			}
			if _, wrapped := pc.(*wgPacketConn); wrapped || listened.Load() != 1 || base.dialCalls.Load() != 1 {
				t.Fatalf("not passed through: %T, %d listens, %d dials", pc, listened.Load(), base.dialCalls.Load())
			}
			if got := r.log(); len(got) != 0 {
				t.Fatalf("devices built: %v", got)
			}
		})
	}
}

// IPv4-only inner tunnel over an AAAA-only outer endpoint: the outer side
// connects over IPv6, an inner IPv6 destination fails at once, and an
// inner name resolves to IPv4.
func TestDualStackWG_DecouplesInnerIPv4TunnelFromOuterIPv6Endpoint(t *testing.T) {
	v6Addr := netip.MustParseAddr("2001:db8::42")
	r := newWGRig(t, map[string]any{
		"name": "wg-v4-tunnel-v6-outer", "type": "wireguard", "server": "v6only.example.com",
		"port": 51820, "ip": "10.14.0.2/16",
	}, func(context.Context, string) ([]netip.Addr, []netip.Addr, error) {
		return nil, []netip.Addr{v6Addr}, nil
	})
	var seenInnerIP netip.Addr
	r.dial = func(ep netip.Addr, _ context.Context, md *C.Metadata) (C.Conn, error) {
		seenInnerIP = md.DstIP
		return &fakeConn{endpoint: ep}, nil
	}

	_, err := r.w.DialContext(context.Background(), &C.Metadata{DstIP: netip.MustParseAddr("2606:4700:4700::1111"), DstPort: 443})
	if !errors.Is(err, ErrWGTunnelIPv4Only) {
		t.Fatalf("inner IPv6 dst on IPv4-only tunnel got err=%v, want ErrWGTunnelIPv4Only", err)
	}
	if len(r.log()) != 0 {
		t.Fatal("inner IPv6 reject must fail before any device is built")
	}
	conn, err := r.w.DialContext(context.Background(), &C.Metadata{Host: "example.com", DstPort: 443})
	if err != nil || conn.RemoteDestination() != v6Addr.String() {
		t.Fatalf("inner domain over AAAA-only outer endpoint = %v, %v", conn, err)
	}
	if !seenInnerIP.Is4() {
		t.Fatalf("inner destination should be resolved to IPv4, got %s", seenInnerIP)
	}
}

// End-to-end integration test with Mihomo config parser + real outbound.WireGuard construction.
func TestInstallWireGuardDualStackIntegration(t *testing.T) {
	cfgYAML := []byte(`mixed-port: 0
mode: rule
proxies:
  - name: WG-Test
    type: wireguard
    server: mo-mfm.prod.surfshark.com
    port: 51820
    ip: 10.14.0.2/16
    private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
    public-key: BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
    mtu: 1280
    udp: true
proxy-groups:
  - name: PROXY
    type: select
    proxies:
      - WG-Test
rules:
  - MATCH,PROXY
`)
	cfg, err := parse(cfgYAML)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	wgs := installWireGuardDualStack(cfg, cfgYAML)
	if len(wgs) != 1 {
		t.Fatalf("installed %d dualStackWGs, want 1", len(wgs))
	}
	ap, ok := cfg.Proxies["WG-Test"].(*adapter.Proxy)
	if !ok {
		t.Fatalf("proxy WG-Test is not *adapter.Proxy")
	}
	dswg, ok := ap.Adapter().(*dualStackWG)
	if !ok {
		t.Fatalf("adapter is %T, want *dualStackWG", ap.Adapter())
	}
	if dswg.innerPolicy != C.IPv4Only {
		t.Fatalf("innerPolicy=%v, want IPv4Only", dswg.innerPolicy)
	}
	if dswg.outerPolicy != C.IPv4Prefer {
		t.Fatalf("outerPolicy=%v, want IPv4Prefer", dswg.outerPolicy)
	}
	// Verify real Mihomo child construction succeeds for BOTH IPv4 and IPv6 literal endpoints!
	ch4, err := dswg.defaultBuildChild(netip.MustParseAddr("62.197.154.17"))
	if err != nil {
		t.Fatalf("defaultBuildChild(v4) failed: %v", err)
	}
	defer ch4.Close()
	ch6, err := dswg.defaultBuildChild(netip.MustParseAddr("2001:db8::17"))
	if err != nil {
		t.Fatalf("defaultBuildChild(v6) failed: %v", err)
	}
	defer ch6.Close()
}
