package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seweratian/mimox/core/engine"
	"github.com/seweratian/mimox/core/svc"
)

const (
	tunRole = "MIMOX_TUN_TEST_ROLE"

	echo4, echo6         = "198.51.100.10", "2001:db8:2::10"
	directPort, hy2Port  = "7001", "7002"
	endlessPort          = "7003"
	coreUser, corePass   = "tun-test-user", "tun-test-pass"
	corePort, serverPort = 17891, 8443
)

// TestTunCarriesTheCore runs the service's TUN before a stock mihomo on a
// network of its own: TCP and UDP over IPv4 and IPv6, which the core sends
// out itself or through a hysteria2 server. What the core sends must not
// come back into the TUN. It needs root and MIMOX_MIHOMO_BIN.
func TestTunCarriesTheCore(t *testing.T) {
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
	case "client":
		tunClient(t, mihomo)
	case "server":
		tunServer(t, mihomo)
	}
}

// onOwnNetwork is this test again, in a new network namespace.
func onOwnNetwork(t *testing.T, role string) *exec.Cmd {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), tunRole+"="+role)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET, Pdeathsig: syscall.SIGKILL}
	return cmd
}

func ip(t *testing.T, args string) {
	t.Helper()
	if out, err := exec.Command("ip", strings.Fields(args)...).CombinedOutput(); err != nil {
		t.Fatalf("ip %s: %v %s", args, err, out)
	}
}

// startMihomo runs a stock mihomo and returns its log.
func startMihomo(t *testing.T, bin string, config map[string]any) string {
	t.Helper()
	home := t.TempDir()
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(home, "log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-d", home)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := errors.Join(cmd.Start(), log.Close()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return log.Name()
}

// startOutside runs the server role and connects this network to it.
func startOutside(t *testing.T) {
	server := onOwnNetwork(t, "server")
	stdin, err := server.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := server.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = server.Wait() })

	ip(t, "link set lo up")
	ip(t, "link add c0 type veth peer name s0")
	ip(t, fmt.Sprintf("link set s0 netns %d", server.Process.Pid))
	ip(t, "addr add 192.0.2.2/24 dev c0")
	ip(t, "addr add 2001:db8:1::2/64 dev c0 nodad")
	ip(t, "link set c0 up")
	ip(t, "route add default via 192.0.2.1")
	ip(t, "-6 route add default via 2001:db8:1::1")
	if _, err := stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stdout)
	for lines.Scan() && lines.Text() != "ready" {
		t.Log("server:", lines.Text())
	}
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
}

func tunClient(t *testing.T, mihomo string) {
	startOutside(t)
	log := startMihomo(t, mihomo, map[string]any{
		"socks-port": corePort, "bind-address": "127.0.0.1", "ipv6": true, "log-level": "info",
		"authentication": []string{coreUser + ":" + corePass}, "skip-auth-prefixes": []string{},
		"proxies": []any{map[string]any{
			"name": "hy2", "type": "hysteria2", "server": echo4, "port": serverPort,
			"password": "p", "sni": "tun.test", "skip-cert-verify": true,
		}},
		"rules": []string{"DST-PORT," + hy2Port + ",hy2", "MATCH,DIRECT"},
	})
	waitFor(t, "the core", func() error {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", corePort))
		if err == nil {
			err = c.Close()
		}
		return err
	})
	checkEchoes(t, "without the TUN")
	for _, stack := range []string{"mixed", "system"} {
		cfg, err := svc.BuildTunConfig(svc.TunRequest{CorePort: corePort, User: coreUser, Pass: corePass, IPv6: true, Stack: stack})
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.Start(engine.Options{HomeDir: t.TempDir(), AllowConfigTun: true}, cfg); err != nil {
			t.Fatal(err)
		}
		checkEchoes(t, "TUN, "+stack+" stack")
		engine.Stop()
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, via := range []string{"[UDP]", "[TCP]"} {
		for _, route := range []string{directPort + " match Match using DIRECT", hy2Port + " match DstPort(" + hy2Port + ") using hy2"} {
			if !logged(string(data), via, route) {
				t.Errorf("the core did not carry %s %q", via, route)
			}
		}
	}
	if t.Failed() {
		t.Logf("core log:\n%s", data)
	}
}

func logged(log string, parts ...string) bool {
	for line := range strings.Lines(log) {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, check func() error) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(end) {
			t.Errorf("%s: %v", what, err)
			return
		}
	}
}

func checkEchoes(t *testing.T, when string) {
	for _, network := range []string{"tcp", "udp"} {
		for _, host := range []string{echo4, echo6} {
			for _, port := range []string{directPort, hy2Port} {
				what := fmt.Sprintf("%s: %s %s port %s", when, network, host, port)
				waitFor(t, what, func() error { return echoed(network, net.JoinHostPort(host, port), what) })
			}
		}
	}
}

func echoed(network, address, text string) error {
	c, err := net.DialTimeout(network, address, 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if _, err := io.WriteString(c, text); err != nil {
		return err
	}
	got := make([]byte, len(text))
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if string(got) != text {
		return fmt.Errorf("answered %q", got)
	}
	return nil
}

// tunServer is the outside: echoes on two ports and a hysteria2 server. It
// starts when a line comes in and ends with its input.
func tunServer(t *testing.T, mihomo string) {
	in := bufio.NewReader(os.Stdin)
	if _, err := in.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	ip(t, "link set lo up")
	ip(t, "addr add 192.0.2.1/24 dev s0")
	ip(t, "addr add 2001:db8:1::1/64 dev s0 nodad")
	ip(t, "addr add "+echo4+"/32 dev lo")
	ip(t, "addr add "+echo6+"/128 dev lo nodad")
	ip(t, "link set s0 up")
	for _, port := range []string{directPort, hy2Port} {
		for _, host := range []string{echo4, echo6} {
			address := net.JoinHostPort(host, port)
			tcp, err := net.Listen("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			udp, err := net.ListenPacket("udp", address)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					c, err := tcp.Accept()
					if err != nil {
						return
					}
					go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
				}
			}()
			go func() {
				buf := make([]byte, 2048)
				for {
					n, from, err := udp.ReadFrom(buf)
					if err != nil {
						return
					}
					_, _ = udp.WriteTo(buf[:n], from)
				}
			}()
		}
	}
	endless, err := net.Listen("tcp", net.JoinHostPort(echo4, endlessPort))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := endless.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for buf := make([]byte, 256<<10); err == nil; {
					_, err = c.Write(buf)
				}
			}()
		}
	}()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"tun.test"}, NotAfter: time.Now().Add(time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	startMihomo(t, mihomo, map[string]any{
		"ipv6": true,
		"listeners": []any{map[string]any{
			"name": "hy2", "type": "hysteria2", "listen": "0.0.0.0", "port": serverPort,
			"users":       map[string]string{"u": "p"},
			"certificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})),
			"private-key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		}},
		"rules": []string{"MATCH,DIRECT"},
	})
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, in)
}
