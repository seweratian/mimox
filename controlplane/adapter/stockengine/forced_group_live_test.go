package stockengine

import (
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

// The listener of a forced policy group on real mihomo carries TCP and UDP
// through that group while the profile's rules refuse everything, and the
// group's own choice still decides.
func TestStockEngineForcedGroup(t *testing.T) {
	bin := resolveStockMihomo(t)
	store, profile := liveProfile(t, `
proxies:
  - {name: Dead, type: ss, server: 127.0.0.1, port: 9, cipher: aes-128-gcm, password: p}
proxy-groups:
  - {name: 游戏 Game, type: select, proxies: [DIRECT, Dead]}
  - {name: Closed, type: select, proxies: [REJECT, Dead]}
rules:
  - MATCH,REJECT
`)
	a, err := New(t.TempDir(), bin, "", Options{PrivilegedUpstream: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(t.Context()) })
	cand, _ := liveCompile(t, store, profile)
	cand.ForcedGroups = []string{"游戏 Game", "Closed"}
	d, err := a.Prepare(t.Context(), cand)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.GroupPorts) != 2 {
		t.Fatalf("group ports %v", d.GroupPorts)
	}
	if _, err := a.Activate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	tcp, udp := echoServers(t)
	for _, c := range []struct {
		name string
		port int
		pass bool
	}{{"the rules", d.PrivilegedSocksPort, false}, {"Game", d.GroupPorts["游戏 Game"], true}, {"Closed", d.GroupPorts["Closed"], false}} {
		if got := socksEcho(t, d, c.port, 1, tcp); got != c.pass {
			t.Errorf("TCP through %s: passed %v", c.name, got)
		}
		if got := socksEcho(t, d, c.port, 3, udp); got != c.pass {
			t.Errorf("UDP through %s: passed %v", c.name, got)
		}
	}
	bad := d
	bad.PrivilegedSocksPass = "wrong-password-0000"
	if socksEcho(t, bad, d.GroupPorts["游戏 Game"], 1, tcp) {
		t.Error("a group's listener took the wrong password")
	}
}

func echoServers(t *testing.T) (tcp, udp netip.AddrPort) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close(); u.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := u.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			u.WriteToUDPAddrPort(buf[:n], from)
		}
	}()
	return l.Addr().(*net.TCPAddr).AddrPort(), u.LocalAddr().(*net.UDPAddr).AddrPort()
}

// socksEcho reports whether target answers through the SOCKS5 listener on
// port, with CONNECT (1) or UDP ASSOCIATE (3).
func socksEcho(t *testing.T, d session.Deployment, port int, cmd byte, target netip.AddrPort) bool {
	t.Helper()
	c, err := net.Dial("tcp", shared.Address(port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	ip := target.Addr().As4()
	addr := []byte{1, ip[0], ip[1], ip[2], ip[3], byte(target.Port() >> 8), byte(target.Port())}
	user, pass := d.PrivilegedSocksUser, d.PrivilegedSocksPass
	auth := append(append([]byte{1, byte(len(user))}, user...), append([]byte{byte(len(pass))}, pass...)...)
	c.Write([]byte{5, 1, 2})
	reply := make([]byte, 10)
	if _, err := io.ReadFull(c, reply[:2]); err != nil {
		t.Fatal(err)
	}
	c.Write(auth)
	if _, err := io.ReadFull(c, reply[:2]); err != nil || reply[1] != 0 {
		return false
	}
	c.Write(append([]byte{5, cmd, 0}, addr...))
	if _, err := io.ReadFull(c, reply); err != nil || reply[1] != 0 {
		return false
	}
	if cmd == 1 {
		c.Write([]byte("ping"))
		_, err := io.ReadFull(c, reply[:4])
		return err == nil && string(reply[:4]) == "ping"
	}
	u, err := net.Dial("udp", shared.Address(int(reply[8])<<8|int(reply[9])))
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	u.SetDeadline(time.Now().Add(3 * time.Second))
	u.Write(append(append([]byte{0, 0, 0}, addr...), "ping"...))
	buf := make([]byte, 64)
	n, err := u.Read(buf)
	return err == nil && n == 14 && string(buf[10:n]) == "ping"
}
