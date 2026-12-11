package svc

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

// Request is one command on the pipe (one JSON line). The command set is a
// whitelist: status, conns, start, rules, stop (TUN, M5); proxify, proxify_stop
// (process proxy without TUN, M6a).
type Request struct {
	Cmd   string      `json:"cmd"`
	Tun   *TunRequest `json:"tun,omitempty"`
	Rules []Rule      `json:"rules,omitempty"`
	// ExpectedRunID (version 6) makes start, proxify, rules, stop and
	// proxify_stop conditional, checked under the same lock that runs them:
	// "" requires that nothing runs, any other value that the current run
	// has that ID. A mismatch, or leaving it out, changes nothing and
	// answers OwnershipConflict.
	ExpectedRunID *string `json:"expected_run_id,omitempty"`
	// RunID (version 6) is the ID a client chose for the run that start or
	// proxify creates, so it can recognize the run even if the answer is
	// lost. Left out, the service picks one.
	RunID string `json:"run_id,omitempty"`
}

// CodeOwnershipConflict answers a command whose ExpectedRunID is missing or
// does not name the current run.
const CodeOwnershipConflict = "OwnershipConflict"

// Response is one JSON line back.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Code classifies Error for clients (version 6): CodeOwnershipConflict.
	Code    string `json:"code,omitempty"`
	Running bool   `json:"running"`
	Rules   int    `json:"rules"`
	// Why the TUN stopped by itself, if it did (core gone).
	Stopped string `json:"stopped,omitempty"`
	Version string `json:"version,omitempty"`
	// Build is the app version this service binary was built from (set via ldflags).
	Build string `json:"build,omitempty"`
	// Process proxy (M6a): running, and its counters (§6.5.9).
	Proxify bool             `json:"proxify,omitempty"`
	Stats   map[string]int64 `json:"stats,omitempty"`
	// ChildReload is why the TUN could not take the latest change of
	// child programs, or could not list the processes to see one: it keeps
	// the rules it had. Cleared by the next reload that goes through.
	ChildReload string `json:"child_reload,omitempty"`
	// The TUN runs as the process proxy (TunRequest.Only).
	Only bool `json:"only,omitempty"`
	// Conns: the TUN's connections with their programs ("conns").
	Conns []Conn `json:"conns,omitempty"`
	// Engine of the running process proxy ("ndis").
	Engine string `json:"engine,omitempty"`
	// Ndis: the Windows Packet Filter driver answers (status; version 4).
	Ndis bool `json:"ndis,omitempty"`
	// RunID names the running TUN or process proxy: a fresh random value
	// on every successful start or proxify, empty when nothing runs. A
	// client proves it still owns the run by comparing it with the one its
	// own command got back. Older services leave it out.
	RunID string `json:"run_id,omitempty"`
	// CorePort is the upstream SOCKS port of the current run (never the
	// account or password).
	CorePort int `json:"core_port,omitempty"`
}

// Proxifier runs the process proxy without TUN (M6a, core/proxifier on
// Windows). Same parameters as the TUN: the user core's socks listeners and
// the per-program rules.
type Proxifier interface {
	Start(r TunRequest) error
	SetRules(rules []Rule)
	Stop()
	Stats() map[string]int64
}

// ConnLister: a Proxifier that can list the flows it took over.
type ConnLister interface{ Conns() []Conn }

// Engine runs a config. The real one is core/engine with TUN allowed.
// A Reload error that wraps ErrEngineStopped means the engine could not
// go back to the config it ran and stopped.
type Engine interface {
	Start(cfg []byte) error
	Reload(cfg []byte) error
	Stop()
}

// ErrEngineStopped marks a Reload failure after which the engine no
// longer runs.
var ErrEngineStopped = errors.New("engine stopped")

// Version of the pipe protocol.
const Version = "6"

// BuildVersion is the MimoX release version this service binary was built with
// (injected via -ldflags "-X github.com/seweratian/mimox/core/svc.BuildVersion=…").
var BuildVersion = ""

// Handler holds the service state.
type Handler struct {
	Engine Engine
	// Proxy is nil where the process proxy is not available.
	Proxy Proxifier
	// Probe checks that the user core still answers on the run's SOCKS5
	// port with the run's account (watchdog). Nil: a SOCKS5 handshake
	// (defaultProbe), or Dial when that is set. Tests replace them.
	Probe func(req TunRequest) error
	// Dial only connects to the port (older tests).
	Dial func(port int) error
	// WatchEvery: how often the watchdog probes (default 2 s).
	WatchEvery time.Duration
	// Snapshot lists running processes for rules with Children (nil: not
	// available, those rules match only the program itself).
	Snapshot func() ([]Proc, error)
	// ChildEvery: how often the process list is read (default 700 ms).
	ChildEvery time.Duration
	// Conns lists the TUN's connections (nil: none to show).
	Conns func() []Conn
	// NdisReady says whether the Windows Packet Filter driver is installed
	// and answers (nil: never).
	NdisReady func() bool

	kids    *childWatcher
	mu      sync.Mutex
	req     *TunRequest
	preq    *TunRequest // running process proxy
	stopped string
	// childReload: see Response.ChildReload.
	childReload string
	stopDog     chan struct{}
	runID       string
	// shuttingDown is final: once the service stops, no command starts or
	// changes a run again.
	shuttingDown bool
}

func newRunID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return hex.EncodeToString(b[:])
}

// defaultProbe proves that the run's core, not some other program that
// took its port, answers on 127.0.0.1:CorePort: a SOCKS5 greeting (RFC
// 1928) and, with an account, its username/password check (RFC 1929),
// all within 2 s, dial included. Its errors never carry the account.
func defaultProbe(req TunRequest) error {
	deadline := time.Now().Add(2 * time.Second)
	c, err := (&net.Dialer{Deadline: deadline}).Dial("tcp", fmt.Sprintf("127.0.0.1:%d", req.CorePort))
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(deadline)
	method := byte(0x00) // no authentication
	if req.User != "" {
		method = 0x02 // username/password
	}
	if err := exchange(c, []byte{0x05, 0x01, method}, []byte{0x05, method}); err != nil {
		return fmt.Errorf("socks5 greeting: %w", err)
	}
	if req.User == "" {
		return nil
	}
	if len(req.User) > 255 || len(req.Pass) > 255 {
		return errors.New("socks5 account too long")
	}
	auth := append([]byte{0x01, byte(len(req.User))}, req.User...)
	auth = append(append(auth, byte(len(req.Pass))), req.Pass...)
	if err := exchange(c, auth, []byte{0x01, 0x00}); err != nil {
		return fmt.Errorf("socks5 authentication: %w", err)
	}
	return nil
}

// exchange writes msg and requires the two-byte reply want.
func exchange(c net.Conn, msg, want []byte) error {
	if _, err := c.Write(msg); err != nil {
		return err
	}
	got := make([]byte, 2)
	if _, err := io.ReadFull(c, got); err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("answered %#x, want %#x", got, want)
	}
	return nil
}

// Handle runs one command.
func (h *Handler) Handle(r Request) Response {
	h.mu.Lock()
	defer h.mu.Unlock()
	resp := func(err error) Response {
		out := Response{OK: err == nil, Running: h.req != nil, Stopped: h.stopped, ChildReload: h.childReload, Version: Version, Build: BuildVersion, Proxify: h.preq != nil}
		if h.req != nil {
			out.Rules = len(h.req.Rules)
			out.Only = h.req.Only
			out.RunID, out.CorePort = h.runID, h.req.CorePort
		}
		if h.preq != nil {
			out.RunID, out.CorePort = h.runID, h.preq.CorePort
			out.Rules = len(h.preq.Rules)
			out.Stats = h.Proxy.Stats()
			out.Engine = h.preq.Engine
			if out.Engine == "" {
				out.Engine = "ndis"
			}
		}
		if r.Cmd == "status" && h.NdisReady != nil {
			out.Ndis = h.NdisReady()
		}
		if err != nil {
			out.Error = err.Error()
		}
		return out
	}
	switch r.Cmd {
	case "start", "proxify", "rules", "stop", "proxify_stop":
		if h.shuttingDown {
			return resp(fmt.Errorf("%s: the service is shutting down", r.Cmd))
		}
		if err := h.checkOwnerLocked(r); err != nil {
			out := resp(err)
			out.Code = CodeOwnershipConflict
			return out
		}
	}
	nextRunID := r.RunID
	if r.Cmd == "start" || r.Cmd == "proxify" {
		if nextRunID == "" {
			nextRunID = newRunID()
		} else if err := validRunID(nextRunID); err != nil {
			return resp(err)
		} else if nextRunID == h.runID {
			return resp(fmt.Errorf("%s: run_id must name a new run", r.Cmd))
		}
	}
	switch r.Cmd {
	case "status":
		return resp(nil)
	case "conns":
		out := resp(nil)
		if h.req != nil && h.Conns != nil {
			out.Conns = h.Conns()
		}
		// The process proxy's flows, with their programs (review 0.7.5 #10).
		if c, ok := h.Proxy.(ConnLister); ok && h.preq != nil {
			out.Conns = c.Conns()
		}
		return out
	case "start":
		if r.Tun == nil {
			return resp(errors.New("start: no tun"))
		}
		if h.preq != nil {
			return resp(errors.New("start: the process proxy is running (stop it first)"))
		}
		cfg, err := BuildTunConfig(*r.Tun)
		if err != nil {
			return resp(err)
		}
		if h.req != nil {
			err = h.reloadLocked(cfg, "start")
		} else {
			err = h.Engine.Start(cfg)
		}
		if err != nil {
			return resp(err)
		}
		t := *r.Tun
		h.req = &t
		h.runID = nextRunID
		h.stopped = ""
		h.childReload = ""
		h.watch(t)
		h.watchChildren()
		return resp(nil)
	case "rules":
		if h.req == nil {
			return resp(errors.New("rules: tun is not running"))
		}
		next := *h.req
		next.Rules = r.Rules
		cfg, err := BuildTunConfig(next)
		if err != nil {
			return resp(err)
		}
		if err := h.reloadLocked(cfg, "rules"); err != nil {
			return resp(err)
		}
		h.req = &next
		h.childReload = ""
		h.watchChildren()
		return resp(nil)
	case "stop":
		h.stopLocked("")
		return resp(nil)
	case "proxify":
		if h.Proxy == nil {
			return resp(errors.New("proxify: not available here"))
		}
		if h.req != nil {
			return resp(errors.New("proxify: the TUN is running (the process proxy is for when it is off)"))
		}
		if r.Tun == nil {
			return resp(errors.New("proxify: no parameters"))
		}
		if err := r.Tun.Validate(); err != nil {
			return resp(err)
		}
		t := *r.Tun
		same := h.preq != nil && h.preq.CorePort == t.CorePort && h.preq.User == t.User && h.preq.Pass == t.Pass && h.preq.Engine == t.Engine
		switch {
		case same:
			h.Proxy.SetRules(t.Rules)
		default:
			if h.preq != nil {
				h.stopLocked("")
			}
			if err := h.Proxy.Start(t); err != nil {
				return resp(err)
			}
		}
		h.preq = &t
		h.runID = nextRunID
		h.stopped = ""
		h.watch(t)
		h.watchChildren()
		return resp(nil)
	case "proxify_stop":
		h.stopLocked("")
		return resp(nil)
	}
	return resp(fmt.Errorf("unknown command %q", r.Cmd))
}

// Shutdown stops whatever runs, for the service's own shutdown; pipe
// clients stop only the run they name.
func (h *Handler) Shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shuttingDown = true
	h.stopLocked("")
}

// checkOwnerLocked enforces r.ExpectedRunID against the current run.
func (h *Handler) checkOwnerLocked(r Request) error {
	if r.ExpectedRunID == nil {
		return fmt.Errorf("%s: expected_run_id is required", r.Cmd)
	}
	want := *r.ExpectedRunID
	if want == "" {
		if h.runID != "" || h.req != nil || h.preq != nil {
			return fmt.Errorf("%s: another run is active", r.Cmd)
		}
		return nil
	}
	if h.runID != want {
		return fmt.Errorf("%s: run %q is not the current run", r.Cmd, want)
	}
	return nil
}

// validRunID accepts 16 to 64 characters of [A-Za-z0-9_-].
func validRunID(id string) error {
	if len(id) < 16 || len(id) > 64 {
		return errors.New("run_id must be 16 to 64 characters")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return errors.New("run_id may only use letters, digits, '_' and '-'")
		}
	}
	return nil
}

func (h *Handler) stopLocked(why string) {
	h.kids.Stop()
	h.kids = nil
	if h.stopDog != nil {
		close(h.stopDog)
		h.stopDog = nil
	}
	if h.req != nil {
		h.Engine.Stop()
	}
	if h.preq != nil {
		h.Proxy.Stop()
	}
	h.req = nil
	h.preq = nil
	h.runID = ""
	h.stopped = why
	h.childReload = ""
}

// reloadLocked hands the running TUN a new config. When the engine
// stopped instead of going back to its previous config, the run ends here
// too: nothing may go on reporting a TUN that no longer exists.
func (h *Handler) reloadLocked(cfg []byte, why string) error {
	err := h.Engine.Reload(cfg)
	if errors.Is(err, ErrEngineStopped) {
		h.stopLocked(fmt.Sprintf("%s: the reload failed and the core stopped: %v", why, err))
	}
	return err
}

// watchChildren follows the programs that rules with Children start
// (SPEC §6.5.4): when they change, the TUN config is rebuilt with their
// paths after the rule (a reload keeps the TUN and its connections).
func (h *Handler) watchChildren() {
	h.kids.Stop()
	h.kids = nil
	req, proxify := h.req, false
	if req == nil && h.preq != nil {
		// The process proxy: the children become path rules of their own.
		req, proxify = h.preq, true
	}
	if req == nil || h.Snapshot == nil || !slices.ContainsFunc(req.Rules, func(r Rule) bool { return r.Children }) {
		return
	}
	every := h.ChildEvery
	if every <= 0 {
		every = 700 * time.Millisecond
	}
	h.kids = startChildWatcher(h.Snapshot, slices.Clone(req.Rules), every, func(kids map[int][]string, err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if proxify && h.preq != req || !proxify && h.req != req {
			return // stopped or replaced meanwhile
		}
		if err != nil {
			// The rules stay as they were until the list can be read.
			h.childReload = "list processes: " + err.Error()
			return
		}
		if proxify {
			h.Proxy.SetRules(WithKids(req.Rules, kids))
			h.childReload = ""
			return
		}
		next := *req
		next.Rules = slices.Clone(req.Rules)
		for i := range next.Rules {
			next.Rules[i].Kids = kids[i]
		}
		cfg, err := BuildTunConfig(next)
		if err == nil {
			err = h.reloadLocked(cfg, "child programs changed")
		}
		switch {
		case err == nil:
			h.childReload = ""
		case h.req != nil: // still running: on the rules it had
			h.childReload = err.Error()
		}
	})
}

// WithKids lists the rules with each one's child programs right after it,
// as path rules going the same way (the process proxy has no config to
// reload).
func WithKids(rules []Rule, kids map[int][]string) []Rule {
	out := make([]Rule, 0, len(rules))
	for i, r := range rules {
		out = append(out, r)
		for _, k := range kids[i] {
			out = append(out, Rule{Kind: "path", Pattern: k, Action: r.Action, Port: r.Port})
		}
	}
	return out
}

// watch stops the TUN when the user core has not answered for a while:
// without the core every program would lose the network, so the machine
// falls back to its normal routing instead (fail open; SPEC §6.5.5 table).
// "Answered" means the core itself: a program that took its port after it
// died fails the SOCKS5 check like a closed port does.
func (h *Handler) watch(req TunRequest) {
	if h.stopDog != nil {
		close(h.stopDog)
	}
	done := make(chan struct{})
	h.stopDog = done
	probe := h.Probe
	switch {
	case probe != nil:
	case h.Dial != nil:
		dial := h.Dial
		probe = func(r TunRequest) error { return dial(r.CorePort) }
	default:
		probe = defaultProbe
	}
	every := h.WatchEvery
	if every <= 0 {
		every = 2 * time.Second
	}
	go func() {
		misses := 0
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			err := probe(req)
			if err == nil {
				misses = 0
				continue
			}
			misses++
			if misses >= 4 {
				h.mu.Lock()
				if h.stopDog == done {
					h.stopLocked(fmt.Sprintf("core on 127.0.0.1:%d stopped answering as the run's SOCKS5 proxy: %v", req.CorePort, err))
				}
				h.mu.Unlock()
				return
			}
		}
	}()
}

// Serve answers one command per connection on l until l is closed.
func (h *Handler) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go h.serveConn(c)
	}
}

func (h *Handler) serveConn(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(c, (1<<20)+1)).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var r Request
	var resp Response
	if len(line) > 1<<20 {
		resp = Response{Error: "request too large"}
	} else if err := json.Unmarshal(line, &r); err != nil {
		resp = Response{Error: "bad request: " + err.Error()}
	} else {
		resp = h.Handle(r)
	}
	b, _ := json.Marshal(resp)
	c.Write(append(b, '\n'))
}

// Call sends one command over conn and reads the reply (the client side).
func Call(conn net.Conn, r Request) (Response, error) {
	line, err := CallRaw(conn, r)
	if err != nil {
		return Response{}, err
	}
	var out Response
	if err := json.Unmarshal(line, &out); err != nil {
		return Response{}, err
	}
	return out, nil
}

// CallRaw is Call without decoding: the reply line as the service sent it,
// so a field it left out stays out (Response would make a missing "running"
// false). An error when the line is not JSON.
func CallRaw(conn net.Conn, r Request) (json.RawMessage, error) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	b, _ := json.Marshal(r)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	line = bytes.TrimSpace(line)
	if !json.Valid(line) {
		return nil, fmt.Errorf("reply is not JSON: %.80q", line)
	}
	return line, nil
}
