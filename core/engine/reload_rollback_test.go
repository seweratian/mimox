package engine

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/component/auth"
	"github.com/metacubex/mihomo/listener"
	T "github.com/metacubex/mihomo/tunnel"
)

// wgMixedConfig is a desktop config with a mixed-port and one WireGuard
// proxy named name (never dialed: WireGuard starts its device lazily).
func wgMixedConfig(port int, name string) []byte {
	return []byte(fmt.Sprintf(`mixed-port: %d
mode: rule
log-level: silent
proxies:
  - name: %s
    type: wireguard
    server: wg.example.com
    port: 51820
    ip: 10.14.0.2/16
    private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
    public-key: BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
    udp: true
rules:
  - MATCH,DIRECT
`, port, name))
}

// failListener makes the mixed-port proof fail for the ports in fail and
// hands each proof the proxies mihomo runs at that moment.
func failListener(t *testing.T, fail map[int]error, seen func(port int)) {
	t.Helper()
	prevVerify, prevSupported := verifyListener, mixedPortOwnerSupported
	mixedPortOwnerSupported = true
	verifyListener = func(port int, _ []auth.AuthUser) error {
		if seen != nil {
			seen(port)
		}
		return fail[port]
	}
	t.Cleanup(func() { verifyListener, mixedPortOwnerSupported = prevVerify, prevSupported })
}

func runningWG(name string) *dualStackWG {
	if p, ok := T.Proxies()[name].(*adapter.Proxy); ok {
		w, _ := p.ProxyAdapter.(*dualStackWG)
		return w
	}
	return nil
}

func activeWGNames() []string {
	mu.Lock()
	defer mu.Unlock()
	var names []string
	for _, w := range activeWGs {
		names = append(names, w.name)
	}
	return names
}

func TestReloadRollsBackWhenTheNewListenerIsNotOurs(t *testing.T) {
	defer Stop()
	portA, portB := freePort(t), freePort(t)
	notOurs := errors.New("mixed-port answered by another process")
	var replaced *dualStackWG
	failListener(t, map[int]error{portB: notOurs}, func(port int) {
		if port == portB {
			replaced = runningWG("wg-b")
		}
	})
	configA := wgMixedConfig(portA, "wg-a")
	if err := Start(Options{HomeDir: mixedTempHome(t)}, configA); err != nil {
		t.Fatal(err)
	}

	err := Reload(wgMixedConfig(portB, "wg-b"))
	if !errors.Is(err, notOurs) || errors.Is(err, ErrEngineStopped) {
		t.Fatalf("Reload = %v, want the listener failure without a stop", err)
	}
	if !Running() || !MixedPortOwnershipVerified() {
		t.Fatal("the engine is not running its previous config")
	}
	if got := listener.GetPorts().MixedPort; got != portA {
		t.Fatalf("mixed-port %d after the rollback, want %d", got, portA)
	}
	if got := connectStatus(t, portA, ""); got != 200 {
		t.Fatalf("CONNECT through the restored mixed-port = %d", got)
	}
	if names := activeWGNames(); strings.Join(names, ",") != "wg-a" {
		t.Fatalf("active WireGuard wrappers %v, want [wg-a]", names)
	}
	if runningWG("wg-a") == nil || runningWG("wg-b") != nil {
		t.Fatal("mihomo does not run the previous proxies")
	}
	if replaced == nil || !replaced.closed {
		t.Fatal("the rejected config's WireGuard wrapper was not closed")
	}
	mu.Lock()
	last := string(lastConfigYAML)
	mu.Unlock()
	if last != string(configA) {
		t.Fatal("the config to roll back to is no longer the one running")
	}
	// Still a working engine: the next reload goes through.
	if err := Reload(wgMixedConfig(portA, "wg-c")); err != nil || runningWG("wg-c") == nil {
		t.Fatalf("Reload after the rollback = %v", err)
	}
}

func TestReloadStopsTheEngineWhenTheRollbackFailsToo(t *testing.T) {
	defer Stop()
	portA, portB := freePort(t), freePort(t)
	newErr := errors.New("new listener not ours")
	oldErr := errors.New("old listener not ours either")
	fail := map[int]error{portB: newErr}
	failListener(t, fail, func(port int) {
		if port == portB {
			fail[portA] = oldErr // from now on the old port fails too
		}
	})
	if err := Start(Options{HomeDir: mixedTempHome(t)}, wgMixedConfig(portA, "wg-a")); err != nil {
		t.Fatal(err)
	}

	err := Reload(wgMixedConfig(portB, "wg-b"))
	if !errors.Is(err, ErrEngineStopped) || !errors.Is(err, newErr) || !errors.Is(err, oldErr) {
		t.Fatalf("Reload = %v, want both failures and ErrEngineStopped", err)
	}
	if Running() || MixedPortOwnershipVerified() {
		t.Fatal("an engine that could not roll back still reports running")
	}
	mu.Lock()
	wgs, last := activeWGs, lastConfigYAML
	mu.Unlock()
	if wgs != nil || last != nil {
		t.Fatalf("stopped engine kept %d WireGuard wrappers / a config to roll back to", len(wgs))
	}
	if got := listener.GetPorts().MixedPort; got != 0 {
		t.Fatalf("mixed-port %d still listening after the stop", got)
	}
	if !errors.Is(Reload(wgMixedConfig(portA, "wg-a")), ErrNotRunning) {
		t.Fatal("a stopped engine took a reload")
	}
}
