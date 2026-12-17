//go:build chaindnse2e && linux

// Chain DNS end to end with stock mihomo (docs/architecture/chain-dns-design.md
// 7.2, cases E1-E5). The client configuration comes from the real catalog
// and compiler: a subscription with a SOCKS front and three landings, the
// landings chained to the front by the user's node patch, so the
// proxy-server-nameserver-policy under test is the one MimoX generates.
//
// The test owns two network namespaces. It runs in A (the caller starts it
// with `unshare --net`), where the client mihomo runs; it creates B, where
// the front mihomo (SOCKS in, DIRECT out), the DoH servers, the polluted
// DNS, the landings and their UDP echo servers live. A reaches B only over
// a veth pair (10.99.0.1 - 10.99.0.2): the front's SOCKS port and the
// polluted DNS. A has no route to the DoH addresses, so a lookup through
// them works only when the policy's #Front takes it through the front.
//
//	ss        mihomo shadowsocks inbound on 127.0.0.2:8388 (land.mimox.test)
//	hysteria2 mihomo hysteria2 inbound on 127.0.0.5:8443 (hy2.mimox.test)
//	wireguard kernel WireGuard wga on :51820 (peer-a.mimox.test = 127.0.0.3)
//	          and wgb on :51821 (peer-b.mimox.test = 127.0.0.4); mihomo has
//	          no WireGuard inbound
//
// The DoH servers answer those names with the right addresses; the polluted
// DNS answers every A query with 127.0.0.9, which B cannot reach.
//
// Everything is required: without root, the namespaces, kernel WireGuard
// or the stock binary the test fails, it never skips.
//
//	sudo env MIMOX_MIHOMO_BIN=<stock mihomo> unshare --net -- \
//	  ./stockengine.test -test.run '^TestChainDNSE2E$' -test.v
package stockengine

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/seweratian/mimox/controlplane/adapter/scriptjs"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	cdnsVethA     = "10.99.0.1"
	cdnsVethB     = "10.99.0.2"
	cdnsFrontPort = 1080
	cdnsClientWG  = "10.10.0.2"
)

// cdnsAnswers is what the DoH servers answer; the polluted DNS answers
// 127.0.0.9 for every A query.
var cdnsAnswers = map[string]netip.Addr{
	"land.mimox.test":   netip.MustParseAddr("127.0.0.2"),
	"peer-a.mimox.test": netip.MustParseAddr("127.0.0.3"),
	"peer-b.mimox.test": netip.MustParseAddr("127.0.0.4"),
	"hy2.mimox.test":    netip.MustParseAddr("127.0.0.5"),
}

// cdnsProbe is one UDP round trip through a landing: the client's rule
// for target sends it to the landing whose server is domain, and only that
// landing reaches the echo at target.
type cdnsProbe struct {
	label, domain string
	target        netip.AddrPort
}

var (
	cdnsSS    = cdnsProbe{"ss", "land.mimox.test", netip.MustParseAddrPort("10.77.0.1:9000")}
	cdnsHY2   = cdnsProbe{"hy2", "hy2.mimox.test", netip.MustParseAddrPort("10.77.0.2:9000")}
	cdnsPeerA = cdnsProbe{"peer-a", "peer-a.mimox.test", netip.MustParseAddrPort("10.10.1.1:9000")}
	cdnsPeerB = cdnsProbe{"peer-b", "peer-b.mimox.test", netip.MustParseAddrPort("10.10.2.1:9000")}
	cdnsAll   = []cdnsProbe{cdnsSS, cdnsPeerA, cdnsPeerB, cdnsHY2}
)

var cdnsDefaultUpstreams = []string{"https://1.1.1.1/dns-query#Front", "https://8.8.8.8/dns-query#Front"}

type cdnsEnv struct {
	ns, mihomo   string
	subscription string
	frontSock    string
	polluted     *cdnsLog
	doh          map[string]*cdnsDoH
}

func TestChainDNSE2E(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Fatal("needs root: run it as `sudo unshare --net -- <test binary>`")
	}
	self, err1 := os.Readlink("/proc/self/ns/net")
	host, err2 := os.Readlink("/proc/1/ns/net")
	if err1 != nil || err2 != nil || self == host {
		t.Fatalf("must run in its own network namespace (unshare --net): self %q %v, init %q %v", self, err1, host, err2)
	}
	if strings.TrimSpace(os.Getenv("MIMOX_MIHOMO_BIN")) == "" {
		t.Fatal("MIMOX_MIHOMO_BIN is not set")
	}
	for _, tool := range []string{"ip", "wg", "sysctl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
	}
	e := &cdnsEnv{mihomo: resolveStockMihomo(t), polluted: &cdnsLog{}, doh: map[string]*cdnsDoH{}}
	pki := newCDNSPKI(t)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, pki.caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	// The client mihomo trusts the test CA through the system pool.
	t.Setenv("SSL_CERT_FILE", caFile)

	clientKey, wgaKey, wgbKey := cdnsWGKey(t), cdnsWGKey(t), cdnsWGKey(t)
	e.network(t, clientKey, wgaKey, wgbKey)

	e.listenPolluted(t)
	for _, addr := range []string{"1.1.1.1", "8.8.8.8", "198.51.100.7"} {
		var cert tls.Certificate
		if addr == "198.51.100.7" {
			cert, _, _ = pki.leaf(t, []string{"doh.test"}, nil)
		} else {
			cert, _, _ = pki.leaf(t, nil, []net.IP{net.ParseIP(addr)})
		}
		d := &cdnsDoH{ns: e.ns, addr: addr, cert: cert}
		d.start(t)
		t.Cleanup(d.stop)
		e.doh[addr] = d
	}
	for _, p := range cdnsAll {
		e.listenEcho(t, p)
	}

	_, hyCert, hyKey := pki.leaf(t, []string{"hy2.mimox.test"}, nil)
	e.frontSock = e.mihomoInB(t, "front", fmt.Sprintf(`socks-port: %d
allow-lan: true
bind-address: "*"
mode: rule
log-level: debug
ipv6: false
dns:
  enable: false
rules:
  - MATCH,DIRECT
`, cdnsFrontPort), nil)
	e.mihomoInB(t, "landing", `mode: rule
log-level: debug
ipv6: false
dns:
  enable: false
listeners:
  - {name: ss-in, type: shadowsocks, listen: 127.0.0.2, port: 8388, cipher: aes-128-gcm, password: chaindns, udp: true}
  - name: hy2-in
    type: hysteria2
    listen: 127.0.0.5
    port: 8443
    users: {e2e: chaindns}
    certificate: hy2.crt
    private-key: hy2.key
    alpn: [h3]
rules:
  - MATCH,DIRECT
`, map[string][]byte{"hy2.crt": hyCert, "hy2.key": hyKey})

	// A reaches the front's SOCKS port and nothing behind it.
	if c, err := net.DialTimeout("tcp", net.JoinHostPort(cdnsVethB, strconv.Itoa(cdnsFrontPort)), 3*time.Second); err != nil {
		t.Fatalf("namespace A cannot reach the front: %v", err)
	} else {
		_ = c.Close()
	}
	for _, addr := range []string{"1.1.1.1:443", "8.8.8.8:443", "198.51.100.7:443"} {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
			t.Fatalf("namespace A reaches DoH %s directly", addr)
		}
	}

	e.subscription = cdnsSubscription(clientKey, wgaKey, wgbKey)

	t.Run("E1_on_all_landings_through_front", func(t *testing.T) {
		e.reset()
		compiled := e.compile(t, nil)
		e.wantPolicy(t, compiled, cdnsAll, cdnsDefaultUpstreams)
		dep := e.start(t, compiled)
		watch := e.watchFront()
		for _, p := range cdnsAll {
			if err := cdnsRoundTrip(dep.MixedPort, p, 25*time.Second); err != nil {
				t.Errorf("%s through %s: %v", p.label, p.domain, err)
			}
		}
		conns := watch()
		asked := slices.Concat(e.doh["1.1.1.1"].seen().names, e.doh["8.8.8.8"].seen().names)
		for _, p := range cdnsAll {
			if !slices.Contains(asked, p.domain) {
				t.Errorf("DoH was not asked for %s; it saw %v", p.domain, asked)
			}
		}
		e.wantNotPolluted(t, cdnsAll)
		through := false
		for _, c := range conns {
			if c == cdnsVethA+" -> 1.1.1.1:443" || c == cdnsVethA+" -> 8.8.8.8:443" {
				through = true
			}
		}
		if !through {
			t.Errorf("the front's /connections never showed the DoH connection from %s; it showed %v", cdnsVethA, conns)
		}
		for _, addr := range []string{"1.1.1.1", "8.8.8.8"} {
			for _, from := range e.doh[addr].seen().remotes {
				if !cdnsInB(from) {
					t.Errorf("DoH %s saw a request from %s, not from namespace B", addr, from)
				}
			}
		}
	})

	t.Run("E2_off_resolves_through_polluted_DNS", func(t *testing.T) {
		e.reset()
		compiled := e.compile(t, catalog.Config{"enabled": false})
		policy := cdnsPolicy(compiled)
		for _, p := range cdnsAll {
			if _, ok := policy[p.domain]; ok {
				t.Errorf("policy for %s generated with the setting off: %v", p.domain, policy[p.domain])
			}
		}
		dep := e.start(t, compiled)
		for _, p := range cdnsAll {
			if err := cdnsRoundTrip(dep.MixedPort, p, 6*time.Second); err == nil {
				t.Errorf("%s answered although %s resolves to 127.0.0.9", p.label, p.domain)
			}
		}
		seen := e.polluted.list()
		for _, p := range cdnsAll {
			if !slices.Contains(seen, p.domain) {
				t.Errorf("the polluted DNS was not asked for %s; it saw %v", p.domain, seen)
			}
		}
		for addr, d := range e.doh {
			if n := d.seen().names; len(n) > 0 {
				t.Errorf("DoH %s was asked %v with the setting off", addr, n)
			}
		}
	})

	t.Run("E4_tls_name_verifies_the_certificate_only", func(t *testing.T) {
		probes := []cdnsProbe{cdnsSS, cdnsPeerA}
		t.Run("with_tls_name", func(t *testing.T) {
			e.reset()
			compiled := e.compile(t, catalog.Config{"enabled": true, "nameservers": []any{
				catalog.Config{"url": "https://198.51.100.7/dns-query", "tls-name": "doh.test"}}})
			e.wantPolicy(t, compiled, probes, []string{"https://198.51.100.7/dns-query#Front&name-cert-verify=doh.test"})
			dep := e.start(t, compiled)
			for _, p := range probes {
				if err := cdnsRoundTrip(dep.MixedPort, p, 25*time.Second); err != nil {
					t.Errorf("%s through %s: %v", p.label, p.domain, err)
				}
			}
			seen := e.doh["198.51.100.7"].seen()
			for _, p := range probes {
				if !slices.Contains(seen.names, p.domain) {
					t.Errorf("DoH 198.51.100.7 was not asked for %s; it saw %v", p.domain, seen.names)
				}
			}
			if len(seen.sni) == 0 || slices.ContainsFunc(seen.sni, func(s string) bool { return s != "" }) {
				t.Errorf("ClientHello SNI = %q, want every one empty", seen.sni)
			}
			// Mihomo writes the port into Host; what matters is the IP
			// from the URL, not the tls-name.
			if len(seen.hosts) == 0 || slices.ContainsFunc(seen.hosts, func(h string) bool {
				host, _, err := net.SplitHostPort(h)
				if err != nil {
					host = h
				}
				return host != "198.51.100.7"
			}) {
				t.Errorf("HTTP Host = %q, want every one 198.51.100.7", seen.hosts)
			}
			e.wantNotPolluted(t, probes)
		})
		t.Run("without_tls_name", func(t *testing.T) {
			e.reset()
			compiled := e.compile(t, catalog.Config{"enabled": true, "nameservers": []any{
				catalog.Config{"url": "https://198.51.100.7/dns-query"}}})
			e.wantPolicy(t, compiled, probes, []string{"https://198.51.100.7/dns-query#Front"})
			dep := e.start(t, compiled)
			for _, p := range probes {
				if err := cdnsRoundTrip(dep.MixedPort, p, 6*time.Second); err == nil {
					t.Errorf("%s answered although the DoH certificate names only doh.test", p.label)
				}
			}
			seen := e.doh["198.51.100.7"].seen()
			if len(seen.sni) == 0 {
				t.Error("no TLS handshake reached DoH 198.51.100.7")
			}
			if len(seen.names) > 0 {
				t.Errorf("DoH 198.51.100.7 answered %v although its certificate does not verify", seen.names)
			}
			e.wantNotPolluted(t, probes)
		})
	})

	t.Run("E5_default_upstreams_verify_by_IP_SAN", func(t *testing.T) {
		// Both defaults are asked at once; each runs alone so that each
		// certificate is shown to verify.
		for _, only := range []string{"1.1.1.1", "8.8.8.8"} {
			t.Run("only_"+only, func(t *testing.T) {
				other := map[string]string{"1.1.1.1": "8.8.8.8", "8.8.8.8": "1.1.1.1"}[only]
				e.doh[other].stop()
				defer e.doh[other].start(t)
				e.reset()
				compiled := e.compile(t, nil)
				e.wantPolicy(t, compiled, []cdnsProbe{cdnsSS}, cdnsDefaultUpstreams)
				dep := e.start(t, compiled)
				if err := cdnsRoundTrip(dep.MixedPort, cdnsSS, 25*time.Second); err != nil {
					t.Errorf("ss through %s: %v", cdnsSS.domain, err)
				}
				if names := e.doh[only].seen().names; !slices.Contains(names, cdnsSS.domain) {
					t.Errorf("DoH %s was not asked for %s; it saw %v", only, cdnsSS.domain, names)
				}
				e.wantNotPolluted(t, []cdnsProbe{cdnsSS})
			})
		}
	})

	t.Run("E3_DoH_down_fails_closed", func(t *testing.T) {
		e.doh["1.1.1.1"].stop()
		e.doh["8.8.8.8"].stop()
		e.reset()
		compiled := e.compile(t, nil)
		e.wantPolicy(t, compiled, cdnsAll, cdnsDefaultUpstreams)
		dep := e.start(t, compiled)
		for _, p := range cdnsAll {
			if err := cdnsRoundTrip(dep.MixedPort, p, 6*time.Second); err == nil {
				t.Errorf("%s answered with every DoH upstream down", p.label)
			}
		}
		e.wantNotPolluted(t, cdnsAll)
	})
}

// cdnsSubscription is the client's subscription: the front, the three
// landings with UDP and rules that send each echo address to its landing.
func cdnsSubscription(client, wga, wgb *ecdh.PrivateKey) string {
	key := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	return fmt.Sprintf(`proxies:
  - {name: Front, type: socks5, server: %s, port: %d, udp: true}
  - {name: SS, type: ss, server: land.mimox.test, port: 8388, cipher: aes-128-gcm, password: chaindns, udp: true}
  - {name: HY2, type: hysteria2, server: hy2.mimox.test, port: 8443, password: chaindns, sni: hy2.mimox.test, alpn: [h3], udp: true}
  - name: WG
    type: wireguard
    server: 127.0.0.3
    port: 51820
    ip: %s
    private-key: %s
    udp: true
    peers:
      - {server: peer-a.mimox.test, port: 51820, public-key: %s, allowed-ips: [10.10.1.0/24]}
      - {server: peer-b.mimox.test, port: 51821, public-key: %s, allowed-ips: [10.10.2.0/24]}
dns:
  enable: true
  ipv6: false
  default-nameserver: [%s]
  nameserver: [%s]
  proxy-server-nameserver: [%s]
rules:
  - IP-CIDR,%s/32,SS,no-resolve
  - IP-CIDR,%s/32,HY2,no-resolve
  - IP-CIDR,10.10.0.0/16,WG,no-resolve
  - MATCH,REJECT
`, cdnsVethB, cdnsFrontPort, cdnsClientWG, key(client.Bytes()), key(wga.PublicKey().Bytes()), key(wgb.PublicKey().Bytes()),
		cdnsVethB, cdnsVethB, cdnsVethB, cdnsSS.target.Addr(), cdnsHY2.target.Addr())
}

// network builds namespace B and joins it to A (this process's namespace).
func (e *cdnsEnv) network(t *testing.T, client, wga, wgb *ecdh.PrivateKey) {
	e.ns = "mimox-cdns-" + strconv.Itoa(os.Getpid())
	cdnsCmd(t, "", "ip", "link", "set", "lo", "up")
	cdnsCmd(t, "", "ip", "netns", "add", e.ns)
	t.Cleanup(func() { _ = exec.Command("ip", "netns", "delete", e.ns).Run() })
	b := func(args ...string) { t.Helper(); cdnsCmd(t, "", "ip", append([]string{"-n", e.ns}, args...)...) }
	inB := func(stdin string, args ...string) {
		t.Helper()
		cdnsCmd(t, stdin, "ip", append([]string{"netns", "exec", e.ns}, args...)...)
	}
	cdnsCmd(t, "", "ip", "link", "add", "veth-a", "type", "veth", "peer", "name", "veth-b", "netns", e.ns)
	cdnsCmd(t, "", "ip", "addr", "add", cdnsVethA+"/30", "dev", "veth-a")
	cdnsCmd(t, "", "ip", "link", "set", "veth-a", "up")
	b("link", "set", "lo", "up")
	b("addr", "add", cdnsVethB+"/30", "dev", "veth-b")
	b("link", "set", "veth-b", "up")
	for _, addr := range []string{"1.1.1.1", "8.8.8.8", "198.51.100.7", cdnsSS.target.Addr().String(), cdnsHY2.target.Addr().String()} {
		b("addr", "add", addr+"/32", "dev", "lo")
	}
	// 127.0.0.0/8 is local on lo, and kernel WireGuard listens on every
	// address: make the polluted answer unreachable in B.
	b("route", "add", "unreachable", "127.0.0.9/32", "table", "local")
	inB("", "sysctl", "-qw", "net.ipv4.conf.all.rp_filter=0", "net.ipv4.conf.default.rp_filter=0")
	clientPub := base64.StdEncoding.EncodeToString(client.PublicKey().Bytes())
	for i, wg := range []struct {
		dev, port, addr string
		key             *ecdh.PrivateKey
	}{{"wga", "51820", "10.10.1.1", wga}, {"wgb", "51821", "10.10.2.1", wgb}} {
		b("link", "add", wg.dev, "type", "wireguard")
		inB(base64.StdEncoding.EncodeToString(wg.key.Bytes()), "wg", "set", wg.dev, "listen-port", wg.port,
			"private-key", "/dev/stdin", "peer", clientPub, "allowed-ips", cdnsClientWG+"/32")
		b("addr", "add", wg.addr+"/24", "dev", wg.dev)
		b("link", "set", wg.dev, "up")
		// Both tunnels reach the same client address: answer through the
		// tunnel the request came in on.
		table := strconv.Itoa(101 + i)
		b("route", "add", cdnsClientWG+"/32", "dev", wg.dev, "table", table)
		b("rule", "add", "from", wg.addr, "table", table)
	}
}

func cdnsCmd(t *testing.T, stdin, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

// cdnsInNS runs fn on a thread in namespace ns. Sockets fn opens stay in
// ns after the thread returns to this process's namespace.
func cdnsInNS(t *testing.T, ns string, fn func() error) {
	t.Helper()
	if err := cdnsEnter(ns, fn); err != nil {
		t.Fatal(err)
	}
}

func cdnsEnter(ns string, fn func() error) error {
	runtime.LockOSThread()
	self, err := os.Open("/proc/thread-self/ns/net")
	if err != nil {
		runtime.UnlockOSThread()
		return err
	}
	defer self.Close()
	target, err := os.Open(filepath.Join("/run/netns", ns))
	if err != nil {
		runtime.UnlockOSThread()
		return err
	}
	defer target.Close()
	if err := unix.Setns(int(target.Fd()), unix.CLONE_NEWNET); err != nil {
		runtime.UnlockOSThread()
		return fmt.Errorf("enter %s: %w", ns, err)
	}
	ferr := fn()
	if err := unix.Setns(int(self.Fd()), unix.CLONE_NEWNET); err != nil {
		// The thread stays locked and ends with its goroutine.
		return errors.Join(ferr, fmt.Errorf("leave %s: %w", ns, err))
	}
	runtime.UnlockOSThread()
	return ferr
}

// cdnsInB reports whether a DoH client address belongs to namespace B:
// its loopback, the addresses added to it, or B's end of the veth.
func cdnsInB(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	switch addr.String() {
	case cdnsVethA:
		return false
	case cdnsVethB, "1.1.1.1", "8.8.8.8", "198.51.100.7":
		return true
	}
	return addr.IsLoopback()
}

// cdnsLog keeps what a server saw, in order.
type cdnsLog struct {
	mu   sync.Mutex
	seen []string
}

func (l *cdnsLog) add(s string) { l.mu.Lock(); l.seen = append(l.seen, s); l.mu.Unlock() }
func (l *cdnsLog) reset()       { l.mu.Lock(); l.seen = nil; l.mu.Unlock() }
func (l *cdnsLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen)
}

func (e *cdnsEnv) reset() {
	e.polluted.reset()
	for _, d := range e.doh {
		d.reset()
	}
}

func (e *cdnsEnv) wantNotPolluted(t *testing.T, probes []cdnsProbe) {
	t.Helper()
	seen := e.polluted.list()
	for _, p := range probes {
		if slices.Contains(seen, p.domain) {
			t.Errorf("the polluted DNS was asked for %s (it saw %v)", p.domain, seen)
		}
	}
}

// listenPolluted is the client's local DNS: every A answer is 127.0.0.9.
func (e *cdnsEnv) listenPolluted(t *testing.T) {
	var pc net.PacketConn
	cdnsInNS(t, e.ns, func() (err error) {
		pc, err = net.ListenPacket("udp4", net.JoinHostPort(cdnsVethB, "53"))
		return err
	})
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			name, qtype, end, ok := cdnsQuestion(buf[:n])
			if !ok {
				continue
			}
			e.polluted.add(name)
			var ip netip.Addr
			if qtype == 1 {
				ip = netip.MustParseAddr("127.0.0.9")
			}
			_, _ = pc.WriteTo(cdnsAnswer(buf[:n], end, ip, 0), from)
		}
	}()
}

// listenEcho answers each datagram to p.target with "<label>|<payload>".
func (e *cdnsEnv) listenEcho(t *testing.T, p cdnsProbe) {
	var pc net.PacketConn
	cdnsInNS(t, e.ns, func() (err error) {
		pc, err = net.ListenPacket("udp4", p.target.String())
		return err
	})
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(append([]byte(p.label+"|"), buf[:n]...), from)
		}
	}()
}

// cdnsQuestion reads a query's first question: its name in lower case,
// its type and the offset where the question ends.
func cdnsQuestion(m []byte) (string, uint16, int, bool) {
	if len(m) < 12 || binary.BigEndian.Uint16(m[4:6]) == 0 {
		return "", 0, 0, false
	}
	var labels []string
	i := 12
	for {
		if i >= len(m) {
			return "", 0, 0, false
		}
		l := int(m[i])
		if l == 0 {
			i++
			break
		}
		if l > 63 || i+1+l > len(m) {
			return "", 0, 0, false
		}
		labels = append(labels, strings.ToLower(string(m[i+1:i+1+l])))
		i += 1 + l
	}
	if i+4 > len(m) {
		return "", 0, 0, false
	}
	return strings.Join(labels, "."), binary.BigEndian.Uint16(m[i : i+2]), i + 4, true
}

// cdnsAnswer answers query q (its question ends at end) with one A record
// for ip, or with no record when ip is invalid.
func cdnsAnswer(q []byte, end int, ip netip.Addr, rcode byte) []byte {
	out := make([]byte, 0, end+16)
	out = append(out, q[0], q[1], 0x80|q[2]&0x01, 0x80|rcode&0x0f, 0, 1, 0, 0, 0, 0, 0, 0)
	out = append(out, q[12:end]...)
	if ip.Is4() {
		out[7] = 1
		a := ip.As4()
		out = append(out, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
		out = append(out, a[:]...)
	}
	return out
}

// cdnsDoH is a DoH server on one of B's addresses. It has one certificate
// and records each ClientHello's SNI and each request's Host, client
// address and question.
type cdnsDoH struct {
	ns, addr string
	cert     tls.Certificate

	mu  sync.Mutex
	srv *http.Server
	got cdnsDoHSeen
}

type cdnsDoHSeen struct{ sni, hosts, remotes, names []string }

func (d *cdnsDoH) start(t *testing.T) {
	var l net.Listener
	cdnsInNS(t, d.ns, func() (err error) {
		l, err = net.Listen("tcp4", net.JoinHostPort(d.addr, "443"))
		return err
	})
	srv := &http.Server{
		Handler:  d,
		ErrorLog: log.New(io.Discard, "", 0),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{d.cert}, GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			d.mu.Lock()
			d.got.sni = append(d.got.sni, h.ServerName)
			d.mu.Unlock()
			return nil, nil
		}},
	}
	d.mu.Lock()
	d.srv = srv
	d.mu.Unlock()
	go func() { _ = srv.ServeTLS(l, "", "") }()
}

func (d *cdnsDoH) stop() {
	d.mu.Lock()
	srv := d.srv
	d.srv = nil
	d.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (d *cdnsDoH) reset() { d.mu.Lock(); d.got = cdnsDoHSeen{}; d.mu.Unlock() }

func (d *cdnsDoH) seen() cdnsDoHSeen {
	d.mu.Lock()
	defer d.mu.Unlock()
	return cdnsDoHSeen{slices.Clone(d.got.sni), slices.Clone(d.got.hosts), slices.Clone(d.got.remotes), slices.Clone(d.got.names)}
}

func (d *cdnsDoH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q []byte
	var err error
	switch r.Method {
	case http.MethodGet:
		q, err = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
	case http.MethodPost:
		q, err = io.ReadAll(io.LimitReader(r.Body, 4096))
	default:
		err = errors.New(r.Method)
	}
	name, qtype, end, ok := cdnsQuestion(q)
	if err != nil || !ok {
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	d.got.hosts = append(d.got.hosts, r.Host)
	d.got.remotes = append(d.got.remotes, r.RemoteAddr)
	d.got.names = append(d.got.names, name)
	d.mu.Unlock()
	ip, known := cdnsAnswers[name]
	var rcode byte
	switch {
	case !known:
		rcode = 3
	case qtype != 1:
		ip = netip.Addr{}
	}
	w.Header().Set("Content-Type", "application/dns-message")
	_, _ = w.Write(cdnsAnswer(q, end, ip, rcode))
}

// cdnsPKI is the test CA and the leaf certificates it signs.
type cdnsPKI struct {
	caPEM []byte
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
}

func newCDNSPKI(t *testing.T) *cdnsPKI {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "MimoX chain DNS test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &cdnsPKI{caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), ca: ca, key: key}
}

// leaf signs a server certificate for exactly the names and addresses
// given, and returns it with its PEM certificate and key.
func (p *cdnsPKI) leaf(t *testing.T, names []string, ips []net.IP) (tls.Certificate, []byte, []byte) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "chain DNS test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: names, IPAddresses: ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return pair, certPEM, keyPEM
}

func cdnsWGKey(t *testing.T) *ecdh.PrivateKey {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// mihomoInB runs a stock mihomo with config in namespace B and returns
// its controller's Unix socket once it answers. files are written to its
// home directory, the only place mihomo reads certificates from.
func (e *cdnsEnv) mihomoInB(t *testing.T, name, config string, files map[string][]byte) string {
	dir := t.TempDir()
	for file, data := range files {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sock := filepath.Join(dir, "controller.sock")
	file := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(file, []byte(config+"external-controller-unix: "+sock+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var outMu sync.Mutex
	cmd := exec.Command("ip", "netns", "exec", e.ns, e.mihomo, "-d", dir, "-f", file)
	w := cdnsWriter{&outMu, &out}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s mihomo: %v", name, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			outMu.Lock()
			t.Logf("%s mihomo output:\n%s", name, cdnsTail(out.String(), 200))
			outMu.Unlock()
		}
	})
	client := cdnsUnixClient(sock)
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := client.Get("http://mihomo/version")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return sock
			}
		}
		if time.Now().After(deadline) {
			outMu.Lock()
			defer outMu.Unlock()
			t.Fatalf("%s mihomo did not start: %v\n%s", name, err, cdnsTail(out.String(), 100))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type cdnsWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w cdnsWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func cdnsTail(s string, lines int) string {
	all := strings.Split(s, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func cdnsUnixClient(sock string) *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
}

// watchFront polls the front's /connections until the returned function
// is called, which returns every "source -> destination:port" it saw.
func (e *cdnsEnv) watchFront() func() []string {
	ctx, cancel := context.WithCancel(context.Background())
	client := cdnsUnixClient(e.frontSock)
	var mu sync.Mutex
	seen := map[string]bool{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if resp, err := client.Get("http://mihomo/connections"); err == nil {
				var body struct {
					Connections []struct {
						Metadata struct {
							SourceIP        string `json:"sourceIP"`
							DestinationIP   string `json:"destinationIP"`
							DestinationPort string `json:"destinationPort"`
						} `json:"metadata"`
					} `json:"connections"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&body)
				_ = resp.Body.Close()
				mu.Lock()
				for _, c := range body.Connections {
					m := c.Metadata
					seen[m.SourceIP+" -> "+net.JoinHostPort(m.DestinationIP, m.DestinationPort)] = true
				}
				mu.Unlock()
			}
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	return func() []string {
		cancel()
		<-done
		mu.Lock()
		defer mu.Unlock()
		return slices.Sorted(maps.Keys(seen))
	}
}

// compile imports the subscription into a new catalog, chains each
// landing to Front with the user's node patch carrying setting (none: the
// default a new chain gets) and compiles it as api.Settings does.
func (e *cdnsEnv) compile(t *testing.T, setting catalog.Config) compiler.Result {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	profile, _, err := store.CreateLocalYAML(ctx, "chain-dns", []byte(e.subscription), catalog.RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	landings := []string{"SS", "HY2", "WG"}
	for _, n := range snap.Nodes {
		if !slices.Contains(landings, n.UpstreamName) {
			continue
		}
		patch := catalog.Config{"dialer-proxy": "Front"}
		if setting != nil {
			patch[catalog.ChainDNSKey] = setting
		}
		if err := store.SetNodePatch(ctx, n.ID, patch); err != nil {
			t.Fatal(err)
		}
	}
	if snap, err = store.Snapshot(ctx, profile); err != nil {
		t.Fatal(err)
	}
	want := setting
	if want == nil {
		want = catalog.Config{"enabled": true}
	}
	wantJSON, _ := json.Marshal(want)
	chained := 0
	for _, n := range snap.Nodes {
		if !slices.Contains(landings, n.UpstreamName) {
			continue
		}
		chained++
		if got, _ := json.Marshal(n.UserPatch[catalog.ChainDNSKey]); !bytes.Equal(got, wantJSON) {
			t.Fatalf("%s stored chain DNS %s, want %s", n.UpstreamName, got, wantJSON)
		}
	}
	if chained != len(landings) {
		t.Fatalf("chained %d landings, want %d", chained, len(landings))
	}
	managed := compiler.DefaultManagedSettings()
	managed.MixedPort = 0
	compiled, err := compiler.Compile(ctx, snap, compiler.Options{Managed: &managed, Script: scriptjs.Run})
	if err != nil {
		t.Fatal(err)
	}
	if compiled.Error != nil {
		t.Fatalf("compile: %s", *compiled.Error)
	}
	return compiled
}

// cdnsPolicy is the compiled proxy-server-nameserver-policy.
func cdnsPolicy(r compiler.Result) map[string][]string {
	dns, _ := r.Config["dns"].(catalog.Config)
	raw, _ := dns["proxy-server-nameserver-policy"].(catalog.Config)
	out := map[string][]string{}
	for k, v := range raw {
		switch v := v.(type) {
		case []string:
			out[k] = v
		case []any:
			for _, s := range v {
				out[k] = append(out[k], fmt.Sprint(s))
			}
		case string:
			out[k] = []string{v}
		}
	}
	return out
}

// wantPolicy checks that each probe's domain was generated with exactly
// upstreams, in order.
func (e *cdnsEnv) wantPolicy(t *testing.T, r compiler.Result, probes []cdnsProbe, upstreams []string) {
	t.Helper()
	policy := cdnsPolicy(r)
	for _, p := range probes {
		if !slices.Equal(policy[p.domain], upstreams) {
			t.Fatalf("policy[%s] = %q, want %q (chain DNS: %+v)", p.domain, policy[p.domain], upstreams, r.ChainDNS)
		}
		generated := false
		for _, entry := range r.ChainDNS {
			if entry.Domain == p.domain && entry.Status == compiler.ChainDNSGenerated {
				generated = true
			}
		}
		if !generated {
			t.Fatalf("no generated chain DNS entry for %s: %+v", p.domain, r.ChainDNS)
		}
	}
}

// start runs the compiled configuration on stock mihomo in namespace A,
// through the adapter, as the daemon does; it stops when t ends.
func (e *cdnsEnv) start(t *testing.T, compiled compiler.Result) session.Deployment {
	t.Helper()
	ctx := t.Context()
	adapter, err := New(t.TempDir(), e.mihomo, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	geo := filepath.Join("..", "..", "cmd", "mimoxd", "geo")
	adapter.SetGeoSeeder(func(dir string) error {
		for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
			b, err := os.ReadFile(filepath.Join(geo, name))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				return err
			}
		}
		return nil
	})
	groups, providers := compiled.Providers()
	identity := session.DeploymentIdentity{NodeIDByName: maps.Clone(compiled.NodeIDByName), GroupProviders: groups, Providers: map[string]session.ProviderMeta{}}
	for _, p := range providers {
		identity.Providers[session.ProviderKey(p.Kind, p.Name)] = session.ProviderMeta{Kind: p.Kind, Name: p.Name, VehicleType: p.VehicleType, Interval: p.Interval}
	}
	cand := session.Candidate{PlanID: *compiled.PlanID, Plan: compiled.Plan, Bindings: compiled.Bindings,
		Unbound: compiled.Unbound, GroupOrder: compiled.Groups, Selections: map[string]session.SelectionIntent{}, Identity: identity}
	dep, err := adapter.Prepare(ctx, cand)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	dep.GroupOrder, dep.Selections, dep.Identity = cand.GroupOrder, cand.Selections, cand.Identity
	if _, err := adapter.Activate(ctx, dep); err != nil {
		t.Fatalf("activate: %v", err)
	}
	logCtx, stopLogs := context.WithCancel(context.Background())
	var logMu sync.Mutex
	var logs []string
	go func() {
		_ = adapter.StreamLogs(logCtx, dep.ID, func(level, msg string) {
			logMu.Lock()
			logs = append(logs, level+": "+msg)
			logMu.Unlock()
		})
	}()
	t.Cleanup(func() {
		stopLogs()
		if t.Failed() {
			logMu.Lock()
			t.Logf("client mihomo logs:\n%s", cdnsTail(strings.Join(logs, "\n"), 200))
			logMu.Unlock()
		}
	})
	return dep
}

// cdnsRoundTrip sends datagrams to p.target through the client's mixed
// port (SOCKS5 UDP ASSOCIATE) until the echo behind p's landing answers
// or within passes.
func cdnsRoundTrip(mixed int, p cdnsProbe, within time.Duration) error {
	deadline := time.Now().Add(within)
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(mixed)), 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(deadline.Add(time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
		return err
	}
	if _, err := c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(c, head); err != nil {
		return err
	}
	if head[1] != 0 {
		return fmt.Errorf("UDP ASSOCIATE refused: %d", head[1])
	}
	if head[3] != 1 {
		return fmt.Errorf("UDP ASSOCIATE bound address type %d", head[3])
	}
	bound := make([]byte, 6)
	if _, err := io.ReadFull(c, bound); err != nil {
		return err
	}
	relay := netip.AddrPortFrom(netip.AddrFrom4([4]byte(bound[:4])), binary.BigEndian.Uint16(bound[4:]))
	if relay.Addr().IsUnspecified() {
		relay = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), relay.Port())
	}
	u, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(relay))
	if err != nil {
		return err
	}
	defer u.Close()
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	a := p.target.Addr().As4()
	packet := append([]byte{0, 0, 0, 1}, a[:]...)
	packet = binary.BigEndian.AppendUint16(packet, p.target.Port())
	packet = append(packet, nonce...)
	want := p.label + "|" + nonce
	buf := make([]byte, 1500)
	var last error = errors.New("no answer")
	for time.Now().Before(deadline) {
		if _, err := u.Write(packet); err != nil {
			last = err
		}
		_ = u.SetReadDeadline(time.Now().Add(time.Second))
		for {
			n, err := u.Read(buf)
			if err != nil {
				break
			}
			if n > 10 && buf[3] == 1 && string(buf[10:n]) == want {
				return nil
			}
			last = fmt.Errorf("unexpected answer %q", buf[:n])
		}
	}
	return fmt.Errorf("no echo within %s: %w", within, last)
}
