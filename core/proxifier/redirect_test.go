package proxifier

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

// packet builds a minimal IPv4 / IPv6 TCP or UDP packet with valid checksums.
func packet(proto uint8, src, dst netip.AddrPort, flags uint8, payload string) []byte {
	v6 := src.Addr().Is6() && !src.Addr().Is4In6()
	th := 20
	if proto == ProtoUDP {
		th = 8
	}
	var b []byte
	if v6 {
		b = make([]byte, 40+th+len(payload))
		b[0] = 0x60
		binary.BigEndian.PutUint16(b[4:6], uint16(th+len(payload)))
		b[6] = proto
		b[7] = 64
	} else {
		b = make([]byte, 20+th+len(payload))
		b[0] = 0x45
		binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
		b[8] = 64
		b[9] = proto
	}
	hl := 20
	if v6 {
		hl = 40
	}
	t := b[hl:]
	if proto == ProtoTCP {
		t[12] = 5 << 4
		t[13] = flags
	} else {
		binary.BigEndian.PutUint16(t[4:6], uint16(th+len(payload)))
	}
	copy(t[th:], payload)
	p, err := Parse(b)
	if err != nil {
		panic(err)
	}
	p.Rewrite(src.Addr(), src.Port(), dst.Addr(), dst.Port())
	return b
}

var (
	app    = netip.MustParseAddrPort("192.168.1.5:50001")
	remote = netip.MustParseAddrPort("203.0.113.7:443")
	app6   = netip.MustParseAddrPort("[2001:db8::5]:50002")
	rem6   = netip.MustParseAddrPort("[2001:db8:1::7]:443")
)

func TestParseRewriteChecksum(t *testing.T) {
	for _, c := range []struct {
		proto    uint8
		src, dst netip.AddrPort
	}{{ProtoTCP, app, remote}, {ProtoUDP, app, remote}, {ProtoTCP, app6, rem6}, {ProtoUDP, app6, rem6}} {
		b := packet(c.proto, c.src, c.dst, FlagSYN, "hello")
		p, err := Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		if p.Src != c.src.Addr() || p.SrcPort != c.src.Port() || p.Dst != c.dst.Addr() || p.DstPort != c.dst.Port() || !checksumOK(p) {
			t.Fatalf("parse %+v", p)
		}
		p.Rewrite(c.dst.Addr(), 61000, c.src.Addr(), 40000)
		q, _ := Parse(b)
		if q.Src != c.dst.Addr() || q.SrcPort != 61000 || q.DstPort != 40000 || !checksumOK(q) {
			t.Fatalf("rewrite %+v", q)
		}
	}
	// Fragments are not touched.
	b := packet(ProtoTCP, app, remote, FlagSYN, "x")
	binary.BigEndian.PutUint16(b[6:8], 0x2000)
	if _, err := Parse(b); err == nil {
		t.Fatal("fragment parsed")
	}
}

func TestMatch(t *testing.T) {
	rules := []Rule{
		{Kind: "name", Pattern: "Game.exe", Action: "core"},
		{Kind: "path-wildcard", Pattern: `C:\Games\*\launcher.exe`, Action: "direct"},
		{Kind: "name-wildcard", Pattern: "spy?.exe", Action: "reject"},
	}
	cases := map[string]string{
		`D:\x\game.EXE`:                 "core",
		`C:\Games\Foo\Launcher.exe`:     "direct",
		`C:\Games\Foo\Bar\launcher.exe`: "direct",
		`C:\t\spy1.exe`:                 "reject",
		`C:\t\spy12.exe`:                "",
		`C:\Program Files\other.exe`:    "",
	}
	for path, want := range cases {
		got := ""
		if r := Match(rules, path); r != nil {
			got = r.Action
		}
		if got != want {
			t.Errorf("%s: %q want %q", path, got, want)
		}
	}
}

func TestMatchExcludesV3SelfProgramsEvenUnderWildcard(t *testing.T) {
	rules := []Rule{
		{Kind: "name-wildcard", Pattern: "*.exe", Action: "core"},
	}
	for _, p := range []string{
		`C:\MimoX\mihomo.exe`,
		`C:\MimoX\MIHOMO.EXE`,
		`C:\MimoX\mimoxd.exe`,
		`D:\bin\MiMoXd.exe`,
		`C:\MimoX\xray.exe`,
		`C:\MimoX\mimox.exe`,
		`C:\MimoX\mimox-svc.exe`,
	} {
		if got := Match(rules, p); got != nil {
			t.Errorf("self program %s matched rule %+v", p, got)
		}
	}
	if got := Match(rules, `C:\Apps\curl.exe`); got == nil || got.Action != "core" {
		t.Fatalf("normal program should still match wildcard: %+v", got)
	}
}

// newRedirector finds owners by local port in [owners].
func newRedirector(rules []Rule, owners map[uint16]Owner) *Redirector {
	return &Redirector{
		NAT:     NewNAT(61000, 61010),
		OwnerOf: func(k FlowKey) (Owner, bool) { o, ok := owners[k.Local.Port()]; return o, ok },
		Rules:   func() []Rule { return rules }, TCPPort: 40000, UDPPort: 40001,
	}
}

// A chosen program's TCP flow goes to the listener and back.
func TestReflectTCP(t *testing.T) {
	owners := map[uint16]Owner{}
	r := newRedirector([]Rule{{Kind: "name", Pattern: "game.exe", Action: "core"}}, owners)
	k := FlowKey{ProtoTCP, app, remote}
	owner := Owner{PID: 42, Created: 1, Path: `C:\g\Game.exe`}

	syn, _ := Parse(packet(ProtoTCP, app, remote, FlagSYN, ""))
	// Owner unknown yet: hold.
	if a := r.Decide(syn, false); a != Hold {
		t.Fatalf("unknown owner: %v", a)
	}
	owners[app.Port()] = owner
	if a := r.Decide(syn, false); a != Reflect {
		t.Fatalf("syn: %v", a)
	}
	// To the listener: remote IP as source with the flow's NAT port.
	if syn.Src != remote.Addr() || syn.Dst != app.Addr() || syn.DstPort != 40000 || syn.SrcPort != 61000 || !checksumOK(syn) {
		t.Fatalf("reflected %+v", syn)
	}
	if e := r.Original(ProtoTCP, netip.AddrPortFrom(remote.Addr(), 61000)); e == nil || e.Key != k || e.Owner.PID != 42 {
		t.Fatalf("original %v", e)
	}
	// The listener's reply goes back as if from the remote.
	rep, _ := Parse(packet(ProtoTCP, netip.AddrPortFrom(app.Addr(), 40000), netip.AddrPortFrom(remote.Addr(), 61000), FlagSYN|FlagACK, ""))
	if a := r.Decide(rep, false); a != Reflect || rep.Src != remote.Addr() || rep.SrcPort != 443 || rep.Dst != app.Addr() || rep.DstPort != 50001 || !checksumOK(rep) {
		t.Fatalf("reply %v %+v", a, rep)
	}
	// Later packets of the flow follow the NAT entry.
	ack, _ := Parse(packet(ProtoTCP, app, remote, FlagACK, "data"))
	if a := r.Decide(ack, false); a != Reflect || ack.SrcPort != 61000 {
		t.Fatalf("ack %v", a)
	}
	// A reply for a port nobody holds is dropped.
	stray, _ := Parse(packet(ProtoTCP, netip.AddrPortFrom(app.Addr(), 40000), netip.AddrPortFrom(remote.Addr(), 61005), FlagACK, ""))
	if r.Decide(stray, false) != Drop {
		t.Fatal("stray reply not dropped")
	}
}

// One UDP socket, two remotes on the same IP: two NAT ports, replies apart.
func TestReflectUDPManyRemotes(t *testing.T) {
	r := newRedirector([]Rule{{Kind: "name", Pattern: "game.exe", Action: "core"}},
		map[uint16]Owner{app.Port(): {PID: 7, Path: `C:\g\game.exe`}})
	r2 := netip.MustParseAddrPort("203.0.113.7:3478")
	a1, _ := Parse(packet(ProtoUDP, app, remote, 0, "to-443"))
	a2, _ := Parse(packet(ProtoUDP, app, r2, 0, "to-3478"))
	if r.Decide(a1, false) != Reflect || r.Decide(a2, false) != Reflect {
		t.Fatal("udp not reflected")
	}
	if a1.SrcPort == a2.SrcPort || a1.DstPort != 40001 {
		t.Fatalf("same NAT port for two remotes: %d %d", a1.SrcPort, a2.SrcPort)
	}
	back, _ := Parse(packet(ProtoUDP, netip.AddrPortFrom(app.Addr(), 40001), netip.AddrPortFrom(remote.Addr(), a2.SrcPort), 0, "from-3478"))
	if r.Decide(back, false) != Reflect || back.SrcPort != 3478 || back.DstPort != app.Port() {
		t.Fatalf("reply went to the wrong flow: %+v", back)
	}
}

// A program forced through a policy group keeps that group's listener for
// the flow, whatever the rules become.
func TestForcedGroupPort(t *testing.T) {
	app, remote := netip.MustParseAddrPort("192.168.1.10:50001"), netip.MustParseAddrPort("93.184.216.34:443")
	r := newRedirector([]Rule{{Kind: "name", Pattern: "game.exe", Action: "group", Port: 17900}},
		map[uint16]Owner{app.Port(): {PID: 42, Path: `C:\G\game.exe`}})
	p, _ := Parse(packet(ProtoUDP, app, remote, 0, "x"))
	if a := r.Decide(p, true); a != Reflect {
		t.Fatalf("decided %v", a)
	}
	if e := r.Original(ProtoUDP, netip.AddrPortFrom(remote.Addr(), p.SrcPort)); e == nil || e.CorePort != 17900 {
		t.Fatalf("flow %+v", e)
	}
}

func TestNATFullAndExpire(t *testing.T) {
	n := NewNAT(100, 101)
	for i := 0; i < 2; i++ {
		if _, err := n.Alloc(FlowKey{ProtoUDP, app, netip.AddrPortFrom(remote.Addr(), uint16(1000+i))}, Owner{}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := n.Alloc(FlowKey{ProtoUDP, app, netip.AddrPortFrom(remote.Addr(), 2000)}, Owner{}, 0); err != ErrNATFull {
		t.Fatalf("want full, got %v", err)
	}
	if d := n.Expire(-1); d != 2 || n.Len() != 0 {
		t.Fatalf("expire %d", d)
	}
}

func TestTCPTranslationFollowsStreamLifetime(t *testing.T) {
	n := NewNAT(50000, 50001)
	k := FlowKey{Proto: ProtoTCP, Local: netip.MustParseAddrPort("192.0.2.1:2048"), Remote: netip.MustParseAddrPort("192.0.2.2:443")}
	e, err := n.Alloc(k, Owner{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.tcpState.Store(tcpActive)
	e.seen.Store(time.Now().Add(-time.Hour).UnixNano())
	if n.Expire(time.Minute) != 0 {
		t.Fatal("removed an idle but connected TCP stream")
	}
	if live := n.Snapshot(); len(live) != 1 || live[0].Started != e.started {
		t.Fatal("wrong live stream or start time")
	}
	e.tcpState.Store(tcpFinished)
	if len(n.Snapshot()) != 0 {
		t.Fatal("closed stream is still listed as live")
	}
	if n.forPacket(k, false) != e {
		t.Fatal("lost translation for final TCP packets")
	}
	if n.forPacket(k, true) != nil || n.ByPort(ProtoTCP, e.Port) != nil {
		t.Fatal("new connection inherited closed stream's routing")
	}
}

func TestSelfAndNonRoutableExcluded(t *testing.T) {
	rules := []Rule{{Kind: "name-wildcard", Pattern: "*.exe", Action: "core"}}
	for _, self := range []string{`C:\MimoX\mimox.exe`, `C:\MimoX\xray.exe`, `C:\Program Files\MimoX\mimox-svc.exe`} {
		if Match(rules, self) != nil {
			t.Fatalf("self program %s should never match", self)
		}
	}
	r := newRedirector(rules, map[uint16]Owner{app.Port(): {PID: 5, Path: `C:\app\game.exe`}})
	for _, dst := range []string{"127.0.0.1:443", "224.0.0.251:5353", "255.255.255.255:9999"} {
		p, _ := Parse(packet(ProtoUDP, app, netip.MustParseAddrPort(dst), 0, "x"))
		if a := r.Decide(p, true); a != Pass {
			t.Fatalf("non-routable dst %s got action %v, want Pass", dst, a)
		}
	}
	// The local network only when asked to.
	for dst, lan := range map[string]bool{"192.168.1.9:443": true, "[fd00::9]:443": true, "[::ffff:10.0.0.9]:443": true, "172.32.0.1:443": false} {
		k := netip.MustParseAddrPort(dst)
		src := app
		if k.Addr().Is6() {
			src = netip.AddrPortFrom(netip.MustParseAddr("fd00::2"), app.Port())
		}
		for _, skip := range []bool{false, true} {
			r.SkipLAN = skip
			p, _ := Parse(packet(ProtoTCP, src, k, 0x02, ""))
			if a := r.Decide(p, true); (a == Pass) != (lan && skip) {
				t.Errorf("%s with SkipLAN=%v got action %v", dst, skip, a)
			}
		}
	}
	r.SkipLAN = false
	// ClearSeen allows rule updates to take effect on active UDP 5-tuples.
	p, _ := Parse(packet(ProtoUDP, app, remote, 0, "u"))
	r.Rules = func() []Rule { return nil }
	if r.Decide(p, true) != Pass {
		t.Fatal("expected initial Pass")
	}
	r.Rules = func() []Rule { return rules }
	r.ClearSeen()
	p2, _ := Parse(packet(ProtoUDP, app, remote, 0, "u2"))
	if r.Decide(p2, true) != Reflect {
		t.Fatal("expected Reflect after ClearSeen")
	}
}

// checksumOK verifies the IPv4 header and transport checksums.
func checksumOK(p *Packet) bool {
	b := p.Raw
	t := b[p.IPHdr:]
	if !p.V6 {
		t = b[p.IPHdr:int(binary.BigEndian.Uint16(b[2:4]))]
		if fold(sum(b[:p.IPHdr], 0)) != 0 {
			return false
		}
	}
	var acc uint32
	if p.V6 {
		acc = sum(b[8:40], 0)
	} else {
		acc = sum(b[12:20], 0)
	}
	acc += uint32(p.Proto) + uint32(len(t))
	return fold(sum(t, acc)) == 0
}
