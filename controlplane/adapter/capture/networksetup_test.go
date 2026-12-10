package capture

import (
	"context"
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
	_, err := store.Read()
	if err == nil || !strings.Contains(err.Error(), "did not finish") || time.Since(start) > 2*time.Second {
		t.Fatalf("read of a hung networksetup = %v after %s", err, time.Since(start))
	}
	if err := store.Write(macField("Wi-Fi", "web"), Text("on 127.0.0.1:17890")); err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("write of a hung networksetup = %v", err)
	}
	if _, err := DiscoverNetworkServices(hung); err == nil {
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
