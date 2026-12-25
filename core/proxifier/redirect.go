package proxifier

import (
	"errors"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seweratian/mimox/core/procmatch"
)

// FlowKey is one flow as the application sees it (the full
// 5-tuple plus the address family, never just the local port).
type FlowKey struct {
	Proto  uint8
	Local  netip.AddrPort
	Remote netip.AddrPort
}

// Owner is a process instance: (PID, creation time) guards against PID reuse.
type Owner struct {
	PID     uint32
	Created int64
	Path    string
}

// Rule matches a program (same kinds as the TUN rules).
type Rule struct {
	Kind    string // name, path, name-wildcard, path-wildcard
	Pattern string
	// Action: "core" → handed to the user core; "direct" → left alone;
	// "group" → handed to the user core's listener on Port, which leads to
	// one policy group; "reject" → dropped.
	Action string
	Port   int
}

// selfPrograms are never captured by the process proxy,
// even if a user adds a broad wildcard rule like "*.exe".
func isSelfProgram(path string) bool {
	switch strings.ToLower(filepath.Base(path)) {
	case "mimox.exe", "mihomo.exe", "mimoxd.exe", "xray.exe", "mimox-svc.exe":
		return true
	}
	return false
}

func isNonRoutableDst(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return ip.Is4() && ip == netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// Match returns the first rule matching the program at [path], or nil.
func Match(rules []Rule, path string) *Rule {
	if path == "" || isSelfProgram(path) {
		return nil
	}
	name := filepath.Base(path)
	for i := range rules {
		r := &rules[i]
		switch r.Kind {
		case "name":
			if strings.EqualFold(r.Pattern, name) {
				return r
			}
		case "path":
			if strings.EqualFold(filepath.Clean(r.Pattern), filepath.Clean(path)) {
				return r
			}
		case "name-wildcard":
			if wildcard(strings.ToLower(r.Pattern), strings.ToLower(name)) {
				return r
			}
		case "path-wildcard":
			if wildcard(strings.ToLower(filepath.Clean(r.Pattern)), strings.ToLower(filepath.Clean(path))) {
				return r
			}
		}
	}
	return nil
}

// wildcard: the matcher shared with the child-process tracking ('?' is one
// character, so Chinese names match the same in both).
func wildcard(pat, s string) bool { return procmatch.Wildcard(pat, s) }

// ---------------------------------------------------------------- NAT

// natEntry is one reflected flow: the app's flow, the NAT port standing in
// for it towards the listener.
type natEntry struct {
	Key      FlowKey
	Port     uint16
	Owner    Owner
	CorePort int // the user core's listener; 0 is its main one
	started  time.Time
	seen     atomic.Int64
	tcpState atomic.Int32
	// Bytes the application sent and received through the proxy.
	up, down atomic.Int64
}

// Finished streams retain their translation briefly for final TCP packets.
const (
	tcpPending int32 = iota
	tcpActive
	tcpFinished
)

// FlowInfo is one flow taken over, for the connections page.
type FlowInfo struct {
	Key           FlowKey
	Owner         Owner
	Up, Down      int64
	Seen, Started time.Time
}

// Snapshot lists the flows taken over, most recently active first.
func (n *NAT) Snapshot() []FlowInfo {
	n.mu.Lock()
	out := make([]FlowInfo, 0, len(n.byKey))
	for _, e := range n.byKey {
		if e.tcpState.Load() == tcpFinished {
			continue
		}
		out = append(out, FlowInfo{Started: e.started, Key: e.Key, Owner: e.Owner, Up: e.up.Load(), Down: e.down.Load(), Seen: time.Unix(0, e.seen.Load())})
	}
	n.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Seen.After(out[j].Seen) })
	return out
}

// NAT maps reflected flows to ports. Each flow gets its own port, so one
// UDP socket talking to many remotes (even on the same remote IP) keeps its
// replies apart.
type NAT struct {
	mu     sync.Mutex
	lo, hi uint16
	next   uint16
	byKey  map[FlowKey]*natEntry
	byPort map[uint8]map[uint16]*natEntry
}

func NewNAT(lo, hi uint16) *NAT {
	return &NAT{lo: lo, hi: hi, next: lo, byKey: map[FlowKey]*natEntry{}, byPort: map[uint8]map[uint16]*natEntry{ProtoTCP: {}, ProtoUDP: {}}}
}

var ErrNATFull = errors.New("nat: no free port")

func (n *NAT) Alloc(k FlowKey, o Owner, corePort int) (*natEntry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if e := n.byKey[k]; e != nil {
		return e, nil
	}
	ports := n.byPort[k.Proto]
	span := int(n.hi-n.lo) + 1
	for i := 0; i < span; i++ {
		p := n.next
		n.next++
		if n.next > n.hi || n.next < n.lo {
			n.next = n.lo
		}
		if ports[p] == nil {
			e := &natEntry{Key: k, Port: p, Owner: o, CorePort: corePort, started: time.Now()}
			e.seen.Store(e.started.UnixNano())
			ports[p] = e
			n.byKey[k] = e
			return e, nil
		}
	}
	return nil, ErrNATFull
}

// A new SYN can reuse the tuple of a closed stream. Re-evaluate its owner
// and rules; later packets of the old stream still need its translation.
func (n *NAT) forPacket(k FlowKey, opening bool) *natEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	e := n.byKey[k]
	if opening && e != nil && e.tcpState.Load() == tcpFinished {
		delete(n.byKey, k)
		delete(n.byPort[k.Proto], e.Port)
		return nil
	}
	return e
}

func (n *NAT) ByPort(proto uint8, p uint16) *natEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.byPort[proto][p]
}

// Expire drops flows idle longer than [idle].
func (n *NAT) Expire(idle time.Duration) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	cut := time.Now().Add(-idle).UnixNano()
	dropped := 0
	for k, e := range n.byKey {
		if e.tcpState.Load() != tcpActive && e.seen.Load() < cut {
			delete(n.byKey, k)
			delete(n.byPort[k.Proto], e.Port)
			dropped++
		}
	}
	return dropped
}

func (n *NAT) Len() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.byKey)
}

// ---------------------------------------------------------------- decision

// Action for one packet.
type Action int

const (
	Pass    Action = iota // reinject unchanged
	Reflect               // rewritten; reinject as inbound
	Hold                  // owner not known yet: retry shortly
	Drop
)

// Stats are the counters.
type Stats struct {
	ReflectedTCP, ReflectedUDP atomic.Int64
	Passed, Dropped            atomic.Int64
	Misses                     atomic.Int64 // owner never found: passed
	NATFull                    atomic.Int64
}

// Redirector decides what happens to each outbound packet.
type Redirector struct {
	NAT *NAT
	// OwnerOf looks a local endpoint up in the system tables
	// (GetExtendedTcpTable / GetExtendedUdpTable).
	OwnerOf func(k FlowKey) (Owner, bool)
	Rules   func() []Rule
	// SkipLAN passes packets to private addresses.
	SkipLAN bool
	// Listener ports in the service (the reflection targets).
	TCPPort, UDPPort uint16
	Stats            Stats

	seenMu sync.Mutex
	seen   map[FlowKey]*seenFlow
}

// seenFlow is a decided UDP flow.
type seenFlow struct {
	act  Action
	last int64
}

func (r *Redirector) seenGet(k FlowKey) (Action, bool) {
	r.seenMu.Lock()
	defer r.seenMu.Unlock()
	f := r.seen[k]
	if f == nil {
		return 0, false
	}
	f.last = time.Now().UnixNano()
	return f.act, true
}

func (r *Redirector) seenPut(k FlowKey, a Action) {
	r.seenMu.Lock()
	defer r.seenMu.Unlock()
	if r.seen == nil {
		r.seen = map[FlowKey]*seenFlow{}
	}
	r.seen[k] = &seenFlow{act: a, last: time.Now().UnixNano()}
}

// expireSeen forgets UDP flows idle longer than [idle]: a later packet on
// the same 5-tuple is looked up again (the port may belong to someone else
// by then).
func (r *Redirector) expireSeen(idle time.Duration) {
	cut := time.Now().Add(-idle).UnixNano()
	r.seenMu.Lock()
	defer r.seenMu.Unlock()
	for k, f := range r.seen {
		if f.last < cut {
			delete(r.seen, k)
		}
	}
}

// ClearSeen drops all cached UDP decisions (called when rules change).
func (r *Redirector) ClearSeen() {
	r.seenMu.Lock()
	r.seen = nil
	r.seenMu.Unlock()
}

// SeenLen: UDP flows remembered.
func (r *Redirector) SeenLen() int {
	r.seenMu.Lock()
	defer r.seenMu.Unlock()
	return len(r.seen)
}

// Decide handles one outbound packet. [final] is set on the last try after
// holding (then a flow of an unknown owner passes).
//
// TCP: only a SYN is looked up (the connection is in the table, SYN_SENT,
// before its SYN leaves); anything else not in the NAT is an established
// flow and passes without a lookup. UDP: the decision is kept per 5-tuple
// while the flow is active, so a busy socket costs one lookup.
func (r *Redirector) Decide(p *Packet, final bool) Action {
	// Replies from our listeners: back to the application.
	if (p.Proto == ProtoTCP && p.SrcPort == r.TCPPort) || (p.Proto == ProtoUDP && p.SrcPort == r.UDPPort) {
		e := r.NAT.ByPort(p.Proto, p.DstPort)
		if e == nil {
			r.Stats.Dropped.Add(1)
			return Drop
		}
		e.seen.Store(time.Now().UnixNano())
		p.Rewrite(e.Key.Remote.Addr(), e.Key.Remote.Port(), e.Key.Local.Addr(), e.Key.Local.Port())
		return Reflect
	}
	if isNonRoutableDst(p.Dst) || r.SkipLAN && p.Dst.Unmap().IsPrivate() {
		r.Stats.Passed.Add(1)
		return Pass
	}
	k := FlowKey{Proto: p.Proto, Local: netip.AddrPortFrom(p.Src, p.SrcPort), Remote: netip.AddrPortFrom(p.Dst, p.DstPort)}
	if e := r.NAT.forPacket(k, p.IsSYN()); e != nil {
		e.seen.Store(time.Now().UnixNano())
		r.toListener(p, e)
		return Reflect
	}
	udp := p.Proto == ProtoUDP
	if !udp && !p.IsSYN() {
		r.Stats.Passed.Add(1)
		return Pass
	}
	if udp {
		if a, ok := r.seenGet(k); ok {
			if a == Drop {
				r.Stats.Dropped.Add(1)
			} else {
				r.Stats.Passed.Add(1)
			}
			return a
		}
	}
	owner, known := r.OwnerOf(k)
	if !known {
		if !final {
			return Hold
		}
		r.Stats.Misses.Add(1)
		r.Stats.Passed.Add(1)
		if udp {
			r.seenPut(k, Pass)
		}
		return Pass
	}
	rule := Match(r.Rules(), owner.Path)
	if rule == nil || rule.Action == "direct" {
		r.Stats.Passed.Add(1)
		if udp {
			r.seenPut(k, Pass)
		}
		return Pass
	}
	if rule.Action == "reject" {
		r.Stats.Dropped.Add(1)
		if udp {
			r.seenPut(k, Drop)
		}
		return Drop
	}
	e, err := r.NAT.Alloc(k, owner, rule.Port)
	if err != nil {
		// The flow must go through the proxy: with no NAT port left it is
		// dropped (the app retries), never sent out directly.
		r.Stats.NATFull.Add(1)
		r.Stats.Dropped.Add(1)
		return Drop
	}
	r.toListener(p, e)
	return Reflect
}

// toListener reflects the application's packet to the service's listener:
// the remote address becomes the source (with the flow's NAT port), the
// application's own address the destination.
func (r *Redirector) toListener(p *Packet, e *natEntry) {
	port := r.TCPPort
	if p.Proto == ProtoUDP {
		port = r.UDPPort
		r.Stats.ReflectedUDP.Add(1)
	} else {
		r.Stats.ReflectedTCP.Add(1)
	}
	p.Rewrite(e.Key.Remote.Addr(), e.Port, e.Key.Local.Addr(), port)
}

// Original returns the flow behind a connection the listener accepted from
// (remote IP, NAT port), or nil.
func (r *Redirector) Original(proto uint8, peer netip.AddrPort) *natEntry {
	e := r.NAT.ByPort(proto, peer.Port())
	if e == nil || e.Key.Remote.Addr() != peer.Addr() {
		return nil
	}
	e.seen.Store(time.Now().UnixNano())
	return e
}
