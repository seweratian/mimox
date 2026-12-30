package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/metacubex/mihomo/log"
	tun "github.com/metacubex/sing-tun"
	"github.com/seweratian/mimox/core/engine"
	"github.com/seweratian/mimox/core/svc"
)

const (
	nobody         = 65534
	controllerPort = 19090
)

// TestTunHandedToTheCore is the prototype of docs/architecture/desktop-tun.md:
// root makes the TUN and its routes and reads nothing from it, and a stock
// mihomo without any right carries the traffic, from the descriptor it
// inherits. What the core sends must not come back into the TUN.
func TestTunHandedToTheCore(t *testing.T) {
	mihomo := os.Getenv("MIMOX_MIHOMO_BIN")
	if mihomo == "" || os.Getuid() != 0 {
		t.Skip("needs root and MIMOX_MIHOMO_BIN")
	}
	switch os.Getenv(tunRole) {
	case "":
		out, err := onOwnNetwork(t, "client").CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
	case "server":
		tunServer(t, mihomo)
	case "client":
		startOutside(t)
		config := userCore()
		if os.Getenv("MIMOX_TUN_MEASURE") != "" {
			measureLayers(t, mihomo, config)
			return
		}
		device, file := openTun(t)
		config["tun"] = handedTun()
		core, logFile := startUnprivileged(t, mihomo, config, file)
		checkEchoes(t, "one layer")

		// A new profile keeps the TUN.
		config["log-level"] = "debug"
		reload(t, config)
		checkEchoes(t, "one layer, reloaded")

		// The device outlives the core, so the next one can have it.
		stopProcess(core)
		_, second := startUnprivileged(t, mihomo, config, file)
		checkEchoes(t, "one layer, next core")

		if err := device.Close(); err != nil {
			t.Error(err)
		}
		checkEchoes(t, "after the TUN")
		for _, name := range []string{logFile, second} {
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, via := range []string{"[UDP]", "[TCP]"} {
				if !logged(string(data), via, "using hy2") || !logged(string(data), via, "using DIRECT") {
					t.Errorf("%s not carried by the core:\n%s", via, data)
				}
			}
		}
	}
}

func userCore() map[string]any {
	return map[string]any{
		"socks-port": corePort, "bind-address": "127.0.0.1", "ipv6": true, "log-level": "info",
		"external-controller": fmt.Sprintf("127.0.0.1:%d", controllerPort),
		"authentication":      []string{coreUser + ":" + corePass}, "skip-auth-prefixes": []string{},
		"proxies": []any{map[string]any{
			"name": "hy2", "type": "hysteria2", "server": echo4, "port": serverPort,
			"password": "p", "sni": "tun.test", "skip-cert-verify": true,
		}},
		"rules": []string{"DST-PORT," + hy2Port + ",hy2", "MATCH,DIRECT"},
	}
}

// handedTun has the core read the TUN it inherits as descriptor 3. It
// leaves addresses and routes alone, and binds what it sends to the default
// interface, which keeps that out of the TUN. The core MimoX ships is built
// without gVisor, so the stack is the system's.
func handedTun() map[string]any {
	return map[string]any{
		"enable": true, "stack": "system", "file-descriptor": 3, "mtu": 1500,
		"inet4-address": []string{"198.18.0.1/30"}, "inet6-address": []string{"fdfe:dcba:9876::1/126"},
		"auto-route": false, "auto-detect-interface": true, "dns-hijack": []string{"any:53"},
	}
}

// openTun is the root side: the device, its addresses and its routes.
func openTun(t *testing.T) (io.Closer, *os.File) {
	t.Helper()
	const name = "mimox0"
	device, err := tun.New(tun.Options{
		Name: name, MTU: 1500, AutoRoute: true, DNSMode: tun.DNSModeDisabled,
		Inet4Address:       []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")},
		Inet6Address:       []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")},
		IPRoute2TableIndex: tun.DefaultIPRoute2TableIndex, IPRoute2RuleIndex: tun.DefaultIPRoute2RuleIndex,
		Logger: log.SingLogger,
	})
	if err != nil {
		t.Fatal(err)
	}
	file, err := descriptorOf(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = device.Close(); _ = file.Close() })
	return device, file
}

// descriptorOf finds the descriptor of a TUN this process has open;
// sing-tun keeps it to itself.
func descriptorOf(name string) (*os.File, error) {
	entries, err := os.ReadDir("/proc/self/fdinfo")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		info, err := os.ReadFile("/proc/self/fdinfo/" + e.Name())
		if err != nil || !strings.Contains(string(info), "iff:\t"+name+"\n") {
			continue
		}
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			return nil, err
		}
		if fd, err = syscall.Dup(fd); err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(fd), name), nil
	}
	return nil, errors.New("no descriptor of " + name)
}

func startUnprivileged(t *testing.T, bin string, config map[string]any, files ...*os.File) (*exec.Cmd, string) {
	t.Helper()
	home, err := os.MkdirTemp("", "core-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(home, "config.yaml"), data, 0o644), os.Chown(home, nobody, nobody)); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(home, "log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-d", home)
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = out, out, files
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Credential: &syscall.Credential{Uid: nobody, Gid: nobody}}
	if err := errors.Join(cmd.Start(), out.Close()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopProcess(cmd) })
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid))
	if err != nil || !strings.Contains(string(status), "CapEff:\t0000000000000000") {
		t.Errorf("the core has rights: %v\n%s", err, status)
	}
	waitFor(t, "the core", func() error {
		r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/version", controllerPort))
		if err == nil {
			err = r.Body.Close()
		}
		return err
	})
	return cmd, out.Name()
}

func stopProcess(cmd *exec.Cmd) { _ = cmd.Process.Kill(); _ = cmd.Wait() }

func reload(t *testing.T, config map[string]any) {
	t.Helper()
	inner, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"payload": string(inner)})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("http://127.0.0.1:%d/configs?force=true", controllerPort), strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		text, _ := io.ReadAll(r.Body)
		t.Fatalf("reload: %s %s", r.Status, text)
	}
}

// measureLayers compares today's two layers with one. CPU is that of the
// whole machine, so client and server are in every row alike.
func measureLayers(t *testing.T, mihomo string, config map[string]any) {
	report := func(what string) {
		waitFor(t, what, func() error { return echoed("tcp", net.JoinHostPort(echo4, directPort), "x") })
		busy, start := busyTime(t), time.Now()
		n := download(t, 4*time.Second)
		gb := float64(n) / 1e9
		t.Logf("%-22s %6.0f Mbps  %.2f CPU s/GB  connect+echo %v", what,
			gb*8000/time.Since(start).Seconds(), (busyTime(t)-busy).Seconds()/gb, connectTime(t))
	}
	report("no TUN")
	for range 3 {
		for _, stack := range []string{"gvisor", "system"} { // gvisor is the app's default
			delete(config, "tun")
			core, _ := startUnprivileged(t, mihomo, config)
			cfg, err := svc.BuildTunConfig(svc.TunRequest{CorePort: corePort, User: coreUser, Pass: corePass, IPv6: true, Stack: stack, MTU: 1500})
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.Start(engine.Options{HomeDir: t.TempDir(), AllowConfigTun: true}, cfg); err != nil {
				t.Fatal(err)
			}
			report("two layers, " + stack)
			engine.Stop()
			stopProcess(core)
		}
		device, file := openTun(t)
		config["tun"] = handedTun()
		core, _ := startUnprivileged(t, mihomo, config, file)
		report("one layer, system")
		stopProcess(core)
		_, _ = device.Close(), file.Close()
	}
}

// download reads from the outside's endless port for a while.
func download(t *testing.T, d time.Duration) int64 {
	c, err := net.Dial("tcp", net.JoinHostPort(echo4, endlessPort))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(d))
	n, _ := io.CopyBuffer(struct{ io.Writer }{io.Discard}, struct{ io.Reader }{c}, make([]byte, 256<<10))
	return n
}

func connectTime(t *testing.T) time.Duration {
	start := time.Now()
	const n = 100
	for range n {
		if err := echoed("tcp", net.JoinHostPort(echo4, directPort), "x"); err != nil {
			t.Fatal(err)
		}
	}
	return time.Since(start) / n
}

func busyTime(t *testing.T) time.Duration {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		t.Fatal(err)
	}
	var ticks int64
	for i, f := range strings.Fields(strings.SplitN(string(data), "\n", 2)[0])[1:9] {
		if i == 3 || i == 4 { // idle, iowait
			continue
		}
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		ticks += n
	}
	return time.Duration(ticks) * 10 * time.Millisecond
}
