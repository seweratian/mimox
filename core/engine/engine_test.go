package engine

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/listener"
)

// freePort is a loopback port free for both TCP and UDP: mihomo's mixed
// listener binds both, and on Windows a port free for TCP may be held or
// reserved for UDP.
func freePort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		// Windows can allocate a consecutive block of TCP ports reserved
		// for UDP. Alternate which allocator picks the candidate.
		if i%2 == 1 {
			u, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			l, err := net.Listen("tcp", u.LocalAddr().String())
			u.Close()
			if err == nil {
				port := l.Addr().(*net.TCPAddr).Port
				l.Close()
				return port
			}
			continue
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		u, err := net.ListenPacket("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		l.Close()
		if err == nil {
			u.Close()
			return port
		}
	}
	t.Fatal("no loopback port free for both TCP and UDP")
	return 0
}

func get(url, secret string) (int, error) {
	req, _ := http.NewRequest("GET", url, nil)
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func TestValidate(t *testing.T) {
	home := t.TempDir()
	if err := Validate(home, []byte("mixed-port: 0\nmode: rule\nrules:\n  - MATCH,DIRECT\n")); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := "proxy-groups:\n  - {name: g, type: select, proxies: [missing-node]}\nrules:\n  - MATCH,g\n"
	if err := Validate(home, []byte(bad)); err == nil {
		t.Fatal("config referencing a missing proxy was accepted")
	}
	if err := Validate(home, nil); err == nil {
		t.Fatal("empty config was accepted")
	}
}

// A subscription that tries to open its own controller must not get it:
// only the app's controller and secret are honoured.
func TestManagedControllerOverridesConfig(t *testing.T) {
	hostilePort := freePort(t)
	ourPort := freePort(t)
	cfg := fmt.Sprintf(`mixed-port: 0
external-controller: 127.0.0.1:%d
secret: ""
tun:
  enable: true
rules:
  - MATCH,DIRECT
`, hostilePort)

	ourAddr := fmt.Sprintf("127.0.0.1:%d", ourPort)
	home := engineHome(t)
	err := Start(Options{HomeDir: home, ControllerAddr: ourAddr, Secret: "s3cret"}, []byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer Stop()
	time.Sleep(300 * time.Millisecond) // controller starts asynchronously

	if _, err := get(fmt.Sprintf("http://127.0.0.1:%d/version", hostilePort), ""); err == nil {
		t.Fatal("controller from the config is listening; managed layer did not override it")
	}
	if code, err := get("http://"+ourAddr+"/version", ""); err != nil || code != 401 {
		t.Fatalf("app controller without secret: code=%d err=%v, want 401", code, err)
	}
	if code, err := get("http://"+ourAddr+"/version", "s3cret"); err != nil || code != 200 {
		t.Fatalf("app controller with secret: code=%d err=%v, want 200", code, err)
	}

	for _, mode := range []string{"global", "direct", "rule"} {
		if err := SetMode(mode); err != nil {
			t.Fatalf("SetMode(%q): %v", mode, err)
		}
	}
	if SetMode("bad") == nil {
		t.Fatal("invalid mode accepted")
	}
	// Reload keeps the managed controller.
	if err := Reload([]byte(strings.Replace(cfg, "MATCH,DIRECT", "MATCH,REJECT", 1))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if code, err := get("http://"+ourAddr+"/version", "s3cret"); err != nil || code != 200 {
		t.Fatalf("after reload: code=%d err=%v, want 200", code, err)
	}

	Stop()
	time.Sleep(300 * time.Millisecond)
	if _, err := get("http://"+ourAddr+"/version", "s3cret"); err == nil {
		t.Fatal("controller still listening after Stop")
	}
	if err := Reload([]byte(cfg)); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Reload after Stop = %v, want ErrNotRunning", err)
	}
}

// Start is a cold start. It starts a stopped engine; while that
// runs a second Start is refused and the engine keeps running; after Stop,
// Start works again.
func TestStartIsAColdStartOnly(t *testing.T) {
	home := engineHome(t)
	cfg := func() []byte {
		return []byte(fmt.Sprintf("mixed-port: %d\nmode: rule\nrules:\n  - MATCH,DIRECT\n", freePort(t)))
	}
	if err := Start(Options{HomeDir: home}, cfg()); err != nil {
		t.Fatalf("cold Start: %v", err)
	}
	defer Stop()
	if err := Start(Options{HomeDir: t.TempDir()}, cfg()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Start while running = %v, want ErrAlreadyRunning", err)
	}
	if C.Path.HomeDir() != home {
		t.Fatalf("the refused Start changed the engine's home to %s", C.Path.HomeDir())
	}
	Stop()
	if err := Start(Options{HomeDir: home}, cfg()); err != nil {
		t.Fatalf("Start after Stop: %v", err)
	}
}

func TestReloadBeforeStart(t *testing.T) {
	if err := Reload([]byte("mode: rule\n")); err != ErrNotRunning {
		t.Fatalf("got %v, want ErrNotRunning", err)
	}
}

func TestApplyManagedOnAndroid(t *testing.T) {
	cfg, err := parse([]byte("mixed-port: 0\nipv6: true\nmode: rule\ntun:\n  stack: mixed\n  mtu: 9000\ntunnels:\n  - tcp,127.0.0.1:12345,127.0.0.1:80,DIRECT\nrules:\n  - MATCH,DIRECT\n"))
	if err != nil {
		t.Fatal(err)
	}
	applyManaged(cfg, Options{TunFd: 42})
	if len(cfg.Tunnels) != 0 {
		t.Fatalf("tunnels not stripped: %v", cfg.Tunnels)
	}
	tun := cfg.General.Tun
	if !tun.Enable || tun.FileDescriptor != 42 || tun.Stack != C.TunGvisor || tun.MTU != 1500 || len(tun.Inet6Address) != 1 {
		t.Fatalf("android TUN %+v", tun)
	}
	cfg.General.IPv6 = false
	applyManaged(cfg, Options{TunFd: 42})
	if len(cfg.General.Tun.Inet6Address) != 0 {
		t.Fatal("the TUN has an IPv6 address with IPv6 off")
	}
}

// A config that does not parse leaves the running one alone.
func TestReloadRefusesABrokenConfig(t *testing.T) {
	home := engineHome(t)
	port := freePort(t)
	good := []byte(fmt.Sprintf("mixed-port: %d\nmode: rule\nrules:\n  - MATCH,DIRECT\n", port))
	if err := Start(Options{HomeDir: home}, good); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	if err := Reload([]byte("rules:\n  - MATCH,NO-SUCH-TARGET\n")); err == nil {
		t.Fatal("Reload accepted a rule without a target")
	}
	if got := listener.GetPorts().MixedPort; got != port {
		t.Fatalf("mixed-port %d after a refused reload, want %d", got, port)
	}
}

// engineHome is left to the OS to clean up: mihomo keeps cache.db open for
// the life of the process, which makes t.TempDir's cleanup fail on Windows.
func engineHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "mimox-engine-test-")
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// noTun asks for a TUN that mihomo refuses before it creates any device: a
// range that is not one. No test makes a real TUN.
const noTun = "mode: rule\ntun:\n  enable: true\n  exclude-src-port-range: [nonsense]\nrules:\n  - MATCH,DIRECT\n"

func TestStartFailsWithoutItsTun(t *testing.T) {
	home := engineHome(t)
	opts := Options{HomeDir: home, AllowConfigTun: true}
	err := Start(opts, []byte(noTun))
	defer Stop()
	if !errors.Is(err, ErrTun) || !strings.Contains(err.Error(), "exclude_src_port_range") {
		t.Fatalf("got %v, want ErrTun with mihomo's reason", err)
	}
	if err := Reload([]byte("mode: rule\n")); err != ErrNotRunning {
		t.Fatalf("the engine still runs after a failed TUN: %v", err)
	}
	if err := Start(opts, []byte("mode: rule\n")); err != nil {
		t.Fatalf("Start after a failed TUN: %v", err)
	}
	if err := Reload([]byte(noTun)); !errors.Is(err, ErrTun) {
		t.Fatalf("got %v from Reload, want ErrTun", err)
	}
	if err := Reload([]byte("mode: rule\n")); err != ErrNotRunning {
		t.Fatalf("the engine still runs after a reload lost its TUN: %v", err)
	}
}
