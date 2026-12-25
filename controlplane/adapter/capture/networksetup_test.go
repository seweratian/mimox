package capture

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// A switched-off proxy keeps its server; MimoX's takeover overwrites it, so
// the release must write the user's own server back, still switched off.
func TestMacReleaseRestoresSwitchedOffServersAndPAC(t *testing.T) {
	n := newFakeNetworkSetup()
	saved := macProxy{Server: "10.0.0.2", Port: 8080}
	for _, name := range []string{"Wi-Fi", "Ethernet"} {
		n.edit(name, func(s *macService) {
			s.Web, s.Secure, s.Socks = saved, saved, saved
			s.PAC = macProxy{Server: "http://pac.example/off.pac"}
		})
	}
	original := n.state()
	a, _ := macAdapter(t, t.TempDir(), n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	if s := n.state()["Wi-Fi"]; s.Web != (macProxy{Enabled: true, Server: "127.0.0.1", Port: 17890}) {
		t.Fatalf("takeover = %+v", s.Web)
	}
	fact, err := a.Release(t.Context())
	if err != nil || fact.Observed != session.ResourceOff || fact.Owner != session.OwnerNone {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	for _, name := range []string{"Wi-Fi", "Ethernet"} {
		got, want := n.state()[name], original[name]
		if got.Web != want.Web || got.Secure != want.Secure || got.Socks != want.Socks || got.PAC != want.PAC {
			t.Fatalf("%s restored to %+v, want %+v", name, got, want)
		}
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("receipt kept")
	}
}

// With no server to keep, a release switches everything off and settles;
// the disabled loopback server networksetup cannot clear is no conflict.
func TestMacReleaseOfSwitchedOffProxiesWithoutServers(t *testing.T) {
	n := newFakeNetworkSetup()
	for _, name := range []string{"Wi-Fi", "Ethernet"} {
		n.edit(name, func(s *macService) { *s = macService{} })
	}
	a, _ := macAdapter(t, t.TempDir(), n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	fact, err := a.Release(t.Context())
	if err != nil || fact.Observed != session.ResourceOff || fact.Owner != session.OwnerNone || receiptExists(a.receiptPath) {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	for name, s := range n.state() {
		if s.Web.Enabled || s.Secure.Enabled || s.Socks.Enabled || s.PAC.Enabled {
			t.Fatalf("%s left a proxy on: %+v", name, s)
		}
	}
	if observed, err := a.Observe(t.Context(), nil, false); err != nil || observed.Owner != session.OwnerNone {
		t.Fatalf("after release = %+v, %v", observed, err)
	}
}

// A hung networksetup fails the call within the bound instead of blocking
// the session coordinator.
func TestMacHungNetworkSetupTimesOut(t *testing.T) {
	saved := networksetupTimeout
	networksetupTimeout = 50 * time.Millisecond
	t.Cleanup(func() { networksetupTimeout = saved })
	hung := hangingRunner{}
	store := NetworkSetupStore{Runner: hung, Services: []string{"Wi-Fi"}}
	start := time.Now()
	_, err := store.Read(t.Context())
	if err == nil || !strings.Contains(err.Error(), "did not finish") || time.Since(start) > 2*time.Second {
		t.Fatalf("read of a hung networksetup = %v after %s", err, time.Since(start))
	}
	if err := store.Write(t.Context(), macField("Wi-Fi", "web"), Text("on 127.0.0.1:17890")); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("write of a hung networksetup = %v", err)
	}
	if _, err := DiscoverNetworkServices(t.Context(), hung); err == nil {
		t.Fatal("discovery of a hung networksetup succeeded")
	}
}

// hangingRunner never returns until its context ends, like a stuck tool.
type hangingRunner struct{}

func (hangingRunner) LookPath(name string) (string, error) { return name, nil }

func (hangingRunner) Run(ctx context.Context, _ string, _ []string, _ []byte) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The user's own switched-off loopback server (127.0.0.1:12345) survives a
// takeover and release exactly.
func TestMacReleaseKeepsASwitchedOffLoopbackServer(t *testing.T) {
	n := newFakeNetworkSetup()
	own := macProxy{Server: "127.0.0.1", Port: 12345}
	n.edit("Wi-Fi", func(s *macService) { s.Web, s.Secure, s.Socks, s.PAC = own, own, own, macProxy{} })
	original := n.state()["Wi-Fi"]
	a, _ := macAdapter(t, t.TempDir(), n)
	if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
		t.Fatal(err)
	}
	if s := n.state()["Wi-Fi"]; s.Web != (macProxy{Enabled: true, Server: "127.0.0.1", Port: 17890}) {
		t.Fatalf("takeover = %+v", s.Web)
	}
	if fact, err := a.Release(t.Context()); err != nil || fact.Owner != session.OwnerNone {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	got := n.state()["Wi-Fi"]
	if got.Web != original.Web || got.Secure != original.Secure || got.Socks != original.Socks {
		t.Fatalf("restored %+v, want %+v", got, original)
	}
	if got.Web != (macProxy{Enabled: false, Server: "127.0.0.1", Port: 12345}) {
		t.Fatalf("web proxy = %+v", got.Web)
	}
}

// Servers of every form read as JoinHostPort and come back exactly, on or off.
func TestMacServersRoundTripIPv4NamesAndIPv6(t *testing.T) {
	for _, c := range []struct {
		server string
		read   string
	}{
		{"10.0.0.2", "10.0.0.2:8080"},
		{"proxy.example", "proxy.example:8080"},
		{"2001:db8::1", "[2001:db8::1]:8080"},
	} {
		for _, enabled := range []bool{true, false} {
			t.Run(c.server+"/"+yesNo(enabled), func(t *testing.T) {
				n := newFakeNetworkSetup()
				saved := macProxy{Enabled: enabled, Server: c.server, Port: 8080}
				n.edit("Wi-Fi", func(s *macService) { s.Web, s.Secure, s.Socks = saved, saved, saved })
				store := NetworkSetupStore{Runner: &fakeRunner{tools: map[string]bool{NetworkSetup: true}, handle: n.handle}, Services: []string{"Wi-Fi"}}
				snap, err := store.Read(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				want := "off " + c.read
				if enabled {
					want = "on " + c.read
				}
				if got := snap[macField("Wi-Fi", "web")].text(); got != want {
					t.Fatalf("read %q, want %q", got, want)
				}
				original := n.state()["Wi-Fi"]
				a, _ := macAdapter(t, t.TempDir(), n)
				if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
					t.Fatal(err)
				}
				if _, err := a.Release(t.Context()); err != nil {
					t.Fatal(err)
				}
				if got := n.state()["Wi-Fi"]; got.Web != original.Web || got.Socks != original.Socks {
					t.Fatalf("restored %+v, want %+v", got.Web, original.Web)
				}
				// A bracketed value writes the bare address networksetup takes.
				if err := store.Write(t.Context(), macField("Wi-Fi", "web"), Text("on "+c.read)); err != nil {
					t.Fatal(err)
				}
				if got := n.state()["Wi-Fi"].Web; got != (macProxy{Enabled: true, Server: c.server, Port: 8080}) {
					t.Fatalf("written %+v", got)
				}
			})
		}
	}
	store := NetworkSetupStore{Runner: &fakeRunner{tools: map[string]bool{NetworkSetup: true}, handle: newFakeNetworkSetup().handle}, Services: []string{"Wi-Fi"}}
	for _, bad := range []string{"on 2001:db8::1:8080", "on host", "on host:0", "on :8080", "off host:70000"} {
		if err := store.Write(t.Context(), macField("Wi-Fi", "web"), Text(bad)); err == nil {
			t.Errorf("%q was written", bad)
		}
	}
}

// The caller's context ends networksetup work at once, and a read of many
// slow services stops at the overall budget instead of adding up.
func TestMacNetworkSetupFollowsTheCallersContext(t *testing.T) {
	savedTimeout, savedBudget := networksetupTimeout, networksetupBudget
	t.Cleanup(func() { networksetupTimeout, networksetupBudget = savedTimeout, savedBudget })
	networksetupTimeout = 10 * time.Second
	services := []string{"Wi-Fi", "Ethernet", "Thunderbolt Bridge"}
	store := NetworkSetupStore{Runner: hangingRunner{}, Services: services}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	if _, err := store.Read(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("read with a canceled context = %v", err)
	}
	if err := store.Write(canceled, macField("Wi-Fi", "web"), Text("on 127.0.0.1:17890")); !errors.Is(err, context.Canceled) {
		t.Fatalf("write with a canceled context = %v", err)
	}
	if took := time.Since(start); took > 100*time.Millisecond {
		t.Fatalf("canceled calls took %s", took)
	}

	networksetupBudget = 150 * time.Millisecond
	start = time.Now()
	if _, err := store.Read(t.Context()); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("read of %d hung services = %v after %s", len(services), err, time.Since(start))
	}

	// Through the adapter: Observe's own deadline ends the read.
	networksetupBudget = savedBudget
	a, err := NewWithStore(t.TempDir(), store, NetworkSetupSchema(services))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancelObserve := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelObserve()
	start = time.Now()
	if _, err := a.Observe(ctx, nil, false); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("observe = %v after %s", err, time.Since(start))
	}
}
