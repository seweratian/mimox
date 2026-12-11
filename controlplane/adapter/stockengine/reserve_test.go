package stockengine

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// Concurrent shared reservations while many UDP ports are already taken:
// every one succeeds and holds its port on both protocols.
func TestReservePortSharesTCPAndUDPUnderLoad(t *testing.T) {
	lc := &net.ListenConfig{}
	for i := 0; i < 64; i++ {
		taken, err := lc.ListenPacket(t.Context(), "udp4", address(0))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = taken.Close() })
	}
	const workers, each = 8, 12
	var mu sync.Mutex
	ports := map[int]bool{}
	var wg sync.WaitGroup
	errs := make(chan error, workers*each)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				port, held, err := reservePort(t.Context(), lc, true)
				if err != nil {
					errs <- err
					return
				}
				t.Cleanup(func() {
					for _, c := range held {
						_ = c.Close()
					}
				})
				if len(held) != 2 || held[0].(net.Listener).Addr().(*net.TCPAddr).Port != port ||
					held[1].(net.PacketConn).LocalAddr().(*net.UDPAddr).Port != port {
					errs <- errors.New("the sockets do not hold port " + strconv.Itoa(port))
					return
				}
				// Held means exclusive on both protocols.
				if l, err := lc.Listen(t.Context(), "tcp4", address(port)); err == nil {
					_ = l.Close()
					errs <- errors.New("TCP port " + strconv.Itoa(port) + " was free again")
					return
				}
				if p, err := lc.ListenPacket(t.Context(), "udp4", address(port)); err == nil {
					_ = p.Close()
					errs <- errors.New("UDP port " + strconv.Itoa(port) + " was free again")
					return
				}
				mu.Lock()
				dup := ports[port]
				ports[port] = true
				mu.Unlock()
				if dup {
					errs <- errors.New("port " + strconv.Itoa(port) + " was handed out twice")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// faultyListener binds real sockets but refuses the second protocol on a
// port picked for the first, and counts what stays open. With
// excludeTCPPicks, only UDP on a port the system picked for TCP is refused,
// as if every such port sat in a UDP exclusion.
type faultyListener struct {
	net.ListenConfig
	refuseUDPOnPort, refuseTCPOnPort error
	excludeTCPPicks                  error
	tcpPicks                         sync.Map // port string → true
	open                             atomic.Int32
}

type counted struct {
	io.Closer
	once  sync.Once
	count *atomic.Int32
}

func (c *counted) Close() error {
	c.once.Do(func() { c.count.Add(-1) })
	return c.Closer.Close()
}

type countedListener struct {
	net.Listener
	c *counted
}

func (l countedListener) Close() error { return l.c.Close() }

type countedPacket struct {
	net.PacketConn
	c *counted
}

func (p countedPacket) Close() error { return p.c.Close() }

func (f *faultyListener) Listen(ctx context.Context, network, addr string) (net.Listener, error) {
	if _, port, _ := net.SplitHostPort(addr); port != "0" && f.refuseTCPOnPort != nil {
		return nil, f.refuseTCPOnPort
	}
	l, err := f.ListenConfig.Listen(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if _, port, _ := net.SplitHostPort(addr); port == "0" {
		f.tcpPicks.Store(strconv.Itoa(l.Addr().(*net.TCPAddr).Port), true)
	}
	f.open.Add(1)
	return countedListener{l, &counted{Closer: l, count: &f.open}}, nil
}

func (f *faultyListener) ListenPacket(ctx context.Context, network, addr string) (net.PacketConn, error) {
	if _, port, _ := net.SplitHostPort(addr); port != "0" && f.refuseUDPOnPort != nil {
		return nil, f.refuseUDPOnPort
	} else if _, picked := f.tcpPicks.Load(port); picked && f.excludeTCPPicks != nil {
		return nil, f.excludeTCPPicks
	}
	p, err := f.ListenConfig.ListenPacket(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	f.open.Add(1)
	return countedPacket{p, &counted{Closer: p, count: &f.open}}, nil
}

// Windows excludes UDP ranges apart from TCP ones: a TCP-first pair never
// works, so another order has to.
func TestReservePortBindsUDPFirstWhenTCPFirstKeepsFailing(t *testing.T) {
	f := &faultyListener{excludeTCPPicks: errors.New("udp port excluded")}
	port, held, err := reservePort(t.Context(), f, true)
	if err != nil || port == 0 {
		t.Fatalf("reservePort = %d, %v", port, err)
	}
	if f.open.Load() != 2 {
		t.Fatalf("%d sockets open, want only the 2 held", f.open.Load())
	}
	for _, c := range held {
		_ = c.Close()
	}
}

var errExcluded = errors.New("An attempt was made to access a socket in a way forbidden by its access permissions")

func TestReservePortKeepsTheSystemErrorAndClosesWhatItHeld(t *testing.T) {
	f := &faultyListener{refuseUDPOnPort: errExcluded, refuseTCPOnPort: errExcluded}
	_, held, err := reservePort(t.Context(), f, true)
	if !errors.Is(err, errExcluded) || held != nil {
		t.Fatalf("reservePort = %v, held %v; want the system error", err, held)
	}
	if n := f.open.Load(); n != 0 {
		t.Fatalf("%d sockets left open", n)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = reservePort(ctx, f, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reservePort = %v", err)
	}
	if n := f.open.Load(); n != 0 {
		t.Fatalf("%d sockets left open after cancel", n)
	}
}

// fakeNet hands out ports for ":0" in order from one block per protocol,
// as Windows does from its dynamic range, and refuses each protocol in the
// block the other protocol's picks come from: TCP picks sit in a UDP
// exclusion and UDP picks in a TCP one. No real socket is opened.
type fakeNet struct {
	mu       sync.Mutex
	next     map[string]int  // network → next ":0" port
	excluded map[string]int  // network → first port of its excluded block
	bound    map[string]bool // network/port
	open     int
}

func newFakeNet() *fakeNet {
	return &fakeNet{
		next:     map[string]int{"tcp4": 50700, "udp4": 49700},
		excluded: map[string]int{"tcp4": 49700, "udp4": 50700},
		bound:    map[string]bool{},
	}
}

func (f *fakeNet) bind(network, addr string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, p, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(p)
	if port == 0 {
		port = f.next[network]
		f.next[network]++
	}
	if low := f.excluded[network]; port >= low && port < low+100 {
		return 0, errExcluded
	}
	key := network + "/" + strconv.Itoa(port)
	if f.bound[key] {
		return 0, errors.New("address in use")
	}
	f.bound[key] = true
	f.open++
	return port, nil
}

func (f *fakeNet) release(network string, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := network + "/" + strconv.Itoa(port)
	if !f.bound[key] {
		return errors.New("closed twice")
	}
	delete(f.bound, key)
	f.open--
	return nil
}

type fakeTCP struct {
	f    *fakeNet
	port int
}

func (l fakeTCP) Accept() (net.Conn, error) { return nil, errors.New("fake") }
func (l fakeTCP) Close() error              { return l.f.release("tcp4", l.port) }
func (l fakeTCP) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: l.port} }

type fakeUDP struct {
	net.PacketConn // nil: only LocalAddr and Close are used
	f              *fakeNet
	port           int
}

func (p fakeUDP) Close() error        { return p.f.release("udp4", p.port) }
func (p fakeUDP) LocalAddr() net.Addr { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.port} }

func (f *fakeNet) Listen(_ context.Context, network, addr string) (net.Listener, error) {
	port, err := f.bind(network, addr)
	if err != nil {
		return nil, err
	}
	return fakeTCP{f, port}, nil
}

func (f *fakeNet) ListenPacket(_ context.Context, network, addr string) (net.PacketConn, error) {
	port, err := f.bind(network, addr)
	if err != nil {
		return nil, err
	}
	return fakeUDP{f: f, port: port}, nil
}

// When every port the system picks sits in the other protocol's excluded
// block, the attempts that take the system's pick all fail, and a random
// port below the dynamic range gets out of the block.
func TestReservePortEscapesContiguousExcludedBlock(t *testing.T) {
	f := newFakeNet()
	port, held, err := reservePort(t.Context(), f, true)
	if err != nil {
		t.Fatalf("reservePort = %v", err)
	}
	if port < randomPortLow || port >= randomPortHigh || len(held) != 2 {
		t.Fatalf("reservePort = %d with %d sockets, want a random port held twice", port, len(held))
	}
	if f.open != 2 {
		t.Fatalf("%d sockets open, want only the 2 held", f.open)
	}
	for _, c := range held {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if f.open != 0 {
		t.Fatalf("%d sockets left open", f.open)
	}
}
