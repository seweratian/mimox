package svc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metacubex/mihomo/common/yaml"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
)

// exe is the file name of one of MimoX's own programs on this system.
func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func okReq() TunRequest {
	return TunRequest{
		CorePort: 7891, User: "u-abcdefgh", Pass: "p-0123456789abcdef",
		Rules: []Rule{
			{Kind: "name", Pattern: "Game.exe", Action: "core"},
			{Kind: "path-wildcard", Pattern: `C:\Games\*\launcher.exe`, Action: "core"},
			{Kind: "name", Pattern: "updater.exe", Action: "direct"},
			{Kind: "name-wildcard", Pattern: "spy*.exe", Action: "reject"},
			{Kind: "path", Pattern: `C:\Tools\curl.exe`, Action: "core"},
		},
	}
}

func TestBuildTunConfig(t *testing.T) {
	b, err := BuildTunConfig(okReq())
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Tun     map[string]any   `yaml:"tun"`
		Proxies []map[string]any `yaml:"proxies"`
		Rules   []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Tun["enable"] != true || cfg.Tun["auto-route"] != true || cfg.Tun["dns-mode"] != "hijack" {
		t.Fatalf("tun %v", cfg.Tun)
	}
	if len(cfg.Proxies) != 1 || cfg.Proxies[0]["name"] != "core" {
		t.Fatalf("proxies %v", cfg.Proxies)
	}
	if p := cfg.Proxies[0]; p["server"] != "127.0.0.1" {
		t.Fatalf("proxy not on loopback: %v", p)
	}
	want := []string{
		"PROCESS-NAME," + exe("xray") + ",DIRECT", "PROCESS-NAME," + exe("mimox") + ",DIRECT", "PROCESS-NAME," + exe("mimox-svc") + ",DIRECT",
		"PROCESS-NAME," + exe("mihomo") + ",DIRECT", "PROCESS-NAME," + exe("mimoxd") + ",DIRECT",
		"PROCESS-NAME,Game.exe,core",
		`PROCESS-PATH-WILDCARD,C:\Games\*\launcher.exe,core`,
		"PROCESS-NAME,updater.exe,DIRECT",
		"PROCESS-NAME-WILDCARD,spy*.exe,REJECT",
		`PROCESS-PATH,C:\Tools\curl.exe,core`,
		"MATCH,core",
	}
	if strings.Join(cfg.Rules, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rules\n%s\nwant\n%s", strings.Join(cfg.Rules, "\n"), strings.Join(want, "\n"))
	}
	// mihomo accepts it (parse only: no TUN is opened).
	if _, err := executor.ParseWithBytes(b); err != nil {
		t.Fatalf("mihomo rejects the TUN config: %v", err)
	}
}

// A comma in a program's name or folder does not split the rule: mihomo
// sends the program, and only it, where the rule says.
func TestBuildTunConfigCommaInPath(t *testing.T) {
	r := okReq()
	r.Rules = []Rule{
		{Kind: "path", Pattern: `C:\Acme, Inc\it's (1)+.exe`, Action: "direct", Kids: []string{`D:\Tools, old\kid.exe`}},
		{Kind: "path-wildcard", Pattern: `D:\Kid's Games, Inc\*\run?.exe`, Action: "reject"},
		{Kind: "name", Pattern: "a,b.exe", Action: "direct"},
		{Kind: "name", Pattern: "q.exe,DIRECT", Action: "direct"},
	}
	b, err := BuildTunConfig(r)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(b)
	if err != nil {
		t.Fatalf("mihomo rejects the TUN config: %v", err)
	}
	for path, want := range map[string]string{
		`c:\acme, inc\IT'S (1)+.exe`:          "DIRECT",
		`C:\Acme; Inc\it's (1)+.exe`:          "core",
		`C:\Acme, Inc\it's (1)+.exe.bak`:      "core",
		`D:\Tools, old\kid.exe`:               "DIRECT",
		`D:\Kid's Games, Inc\x\y\run1.exe`:    "REJECT",
		`D:\Kid's Games, Inc\x\y\run12.exe`:   "core",
		`E:\D:\Kid's Games, Inc\x\y\run1.exe`: "core",
		`E:\any\A,B.exe`:                      "DIRECT",
		`E:\q.exe`:                            "core",
	} {
		meta := &C.Metadata{Process: path[strings.LastIndex(path, `\`)+1:], ProcessPath: path}
		for _, rule := range cfg.Rules {
			if ok, target := rule.Match(meta, C.RuleMatchHelper{}); ok {
				if target != want {
					t.Errorf("%s goes to %s by %s, want %s", path, target, rule.Payload(), want)
				}
				break
			}
		}
	}
}

// A program forced through a policy group goes to that group's listener, and
// so do its children.
func TestBuildTunConfigForcedGroup(t *testing.T) {
	r := okReq()
	r.Rules = []Rule{
		{Kind: "name", Pattern: "game.exe", Action: "group", Port: 17900, Kids: []string{`C:\G\child.exe`}},
		{Kind: "name", Pattern: "other.exe", Action: "group", Port: 17900},
	}
	b, err := BuildTunConfig(r)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
		Rules   []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Proxies) != 2 || cfg.Proxies[1]["name"] != "group-17900" || cfg.Proxies[1]["port"] != 17900 ||
		cfg.Proxies[1]["username"] != r.User || cfg.Proxies[1]["udp"] != true {
		t.Fatalf("proxies %v", cfg.Proxies)
	}
	want := []string{"PROCESS-NAME,game.exe,group-17900", `PROCESS-PATH,C:\G\child.exe,group-17900`, "PROCESS-NAME,other.exe,group-17900", "MATCH,core"}
	if got := cfg.Rules[len(selfPrograms):]; !slices.Equal(got, want) {
		t.Fatalf("rules %v", got)
	}
	if _, err := executor.ParseWithBytes(b); err != nil {
		t.Fatalf("mihomo rejects the TUN config: %v", err)
	}
	if kids := WithKids(r.Rules[:1], map[int][]string{0: {"k"}}); len(kids) != 2 || kids[1].Action != "group" || kids[1].Port != 17900 {
		t.Fatalf("children %v", kids)
	}
}

func TestBuildTunConfigAlwaysExemptsV3SelfPrograms(t *testing.T) {
	req := okReq()
	req.Rules = []Rule{
		{Kind: "name-wildcard", Pattern: "*.exe", Action: "core"},
	}
	b, err := BuildTunConfig(req)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	wildcardIdx := -1
	for i, r := range cfg.Rules {
		if r == "PROCESS-NAME-WILDCARD,*.exe,core" {
			wildcardIdx = i
			break
		}
	}
	if wildcardIdx < 0 {
		t.Fatalf("missing wildcard rule: %v", cfg.Rules)
	}
	for _, name := range []string{"mihomo", "mimoxd", "xray", "mimox", "mimox-svc"} {
		wantRule := "PROCESS-NAME," + exe(name) + ",DIRECT"
		idx := -1
		for i, r := range cfg.Rules {
			if r == wantRule {
				idx = i
				break
			}
		}
		if idx < 0 || idx > wildcardIdx {
			t.Fatalf("%s rule missing or after wildcard: %v", wantRule, cfg.Rules)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	bad := []func(*TunRequest){
		func(r *TunRequest) { r.CorePort = 0 },
		func(r *TunRequest) { r.User = "short" },
		func(r *TunRequest) { r.Pass = "has space here" },
		func(r *TunRequest) { r.Stack = "kernel" },
		func(r *TunRequest) { r.MTU = 100 },
		func(r *TunRequest) {
			r.Rules = []Rule{{Kind: "name", Pattern: "a.exe,DIRECT\nMATCH", Action: "direct"}}
		},
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "name", Pattern: "a.exe\x7f", Action: "direct"}} },
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "geoip", Pattern: "cn", Action: "direct"}} },
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "name", Pattern: "a.exe", Action: "listener"}} },
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "name", Pattern: "a.exe", Action: "proxy"}} },
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "name", Pattern: "a.exe", Action: "group"}} },
		func(r *TunRequest) { r.Rules = []Rule{{Kind: "name", Pattern: "  ", Action: "direct"}} },
	}
	for i, f := range bad {
		r := okReq()
		f(&r)
		if _, err := BuildTunConfig(r); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

type fakeEngine struct {
	mu                    sync.Mutex
	starts, reloads, stop int
	fail                  error
	last                  string
}

func (e *fakeEngine) Start([]byte) error { e.mu.Lock(); defer e.mu.Unlock(); e.starts++; return e.fail }
func (e *fakeEngine) Reload(b []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reloads++
	e.last = string(b)
	return e.fail
}
func (e *fakeEngine) Stop() { e.mu.Lock(); defer e.mu.Unlock(); e.stop++ }

func TestHandlerCommands(t *testing.T) {
	e := &fakeEngine{}
	h := &Handler{Engine: e, Probe: func(TunRequest) error { return nil }}
	if r := h.Handle(Request{Cmd: "status"}); !r.OK || r.Running {
		t.Fatalf("status %+v", r)
	}
	if r := do(h, Request{Cmd: "rules"}); r.OK {
		t.Fatal("rules before start must fail")
	}
	req := okReq()
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK || !r.Running || r.Rules != 5 {
		t.Fatalf("start %+v", r)
	}
	// A second start reloads instead of starting twice.
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK || e.starts != 1 || e.reloads != 1 {
		t.Fatalf("restart %+v %+v", r, e)
	}
	if r := do(h, Request{Cmd: "rules", Rules: req.Rules[:1]}); !r.OK || r.Rules != 1 {
		t.Fatalf("rules %+v", r)
	}
	if r := do(h, Request{Cmd: "rules", Rules: []Rule{{Kind: "name", Pattern: "x\ny", Action: "direct"}}}); r.OK || r.Rules != 1 {
		t.Fatalf("bad rules must keep the old ones: %+v", r)
	}
	if r := h.Handle(Request{Cmd: "rm -rf"}); r.OK {
		t.Fatal("unknown command accepted")
	}
	if r := do(h, Request{Cmd: "stop"}); !r.OK || r.Running || e.stop != 1 {
		t.Fatalf("stop %+v", r)
	}
	e.fail = errors.New("no wintun")
	if r := do(h, Request{Cmd: "start", Tun: &req}); r.OK || r.Running {
		t.Fatalf("failed start reported as running: %+v", r)
	}
}

// Without the user core the TUN would cut every program off: the watchdog
// stops it (fail open).
func TestWatchdogStopsWhenCoreGone(t *testing.T) {
	e := &fakeEngine{}
	var mu sync.Mutex
	alive := true
	h := &Handler{Engine: e, WatchEvery: 5 * time.Millisecond, Probe: func(TunRequest) error {
		mu.Lock()
		defer mu.Unlock()
		if alive {
			return nil
		}
		return errors.New("refused")
	}}
	req := okReq()
	do(h, Request{Cmd: "start", Tun: &req})
	mu.Lock()
	alive = false
	mu.Unlock()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if r := h.Handle(Request{Cmd: "status"}); !r.Running {
			if !strings.Contains(r.Stopped, "7891") {
				t.Fatalf("stopped without a reason: %+v", r)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("TUN still running with the core gone")
}

// The line protocol end to end over a real connection.
func TestServe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	h := &Handler{Engine: &fakeEngine{}, Probe: func(TunRequest) error { return nil }}
	go h.Serve(l)
	c, _ := net.Dial("tcp", l.Addr().String())
	if err := json.NewEncoder(c).Encode(Request{Cmd: "status"}); err != nil {
		t.Fatal(err)
	}
	var r Response
	if err := json.NewDecoder(c).Decode(&r); err != nil || !r.OK || r.Version != Version {
		t.Fatalf("%+v %v", r, err)
	}
	c, _ = net.Dial("tcp", l.Addr().String())
	c.Write([]byte("not json\n"))
	buf := make([]byte, 256)
	n, _ := c.Read(buf)
	if !strings.Contains(string(buf[:n]), "bad request") {
		t.Fatalf("got %q", buf[:n])
	}
}

type fakeProxy struct {
	starts, stops, sets int
	rules               []Rule
}

func (p *fakeProxy) Start(r TunRequest) error { p.starts++; p.rules = r.Rules; return nil }
func (p *fakeProxy) SetRules(r []Rule)        { p.sets++; p.rules = r }
func (p *fakeProxy) Stop()                    { p.stops++ }
func (p *fakeProxy) Stats() map[string]int64  { return map[string]int64{"misses": 0} }

// The process proxy and the TUN never run together; rules update in
// place; a new account or port restarts it.
func TestHandlerProxify(t *testing.T) {
	px := &fakeProxy{}
	h := &Handler{Engine: &fakeEngine{}, Proxy: px, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	if r := do(h, Request{Cmd: "proxify", Tun: &req}); !r.OK || !r.Proxify || r.Stats == nil || px.starts != 1 {
		t.Fatalf("proxify %+v", r)
	}
	if r := do(h, Request{Cmd: "start", Tun: &req}); r.OK {
		t.Fatal("TUN started while the process proxy runs")
	}
	req2 := req
	req2.Rules = req.Rules[:1]
	if r := do(h, Request{Cmd: "proxify", Tun: &req2}); !r.OK || px.sets != 1 || px.starts != 1 || r.Rules != 1 {
		t.Fatalf("rules update %+v %+v", r, px)
	}
	req3 := req2
	req3.Pass = "another-0123456789"
	if r := do(h, Request{Cmd: "proxify", Tun: &req3}); !r.OK || px.stops != 1 || px.starts != 2 {
		t.Fatalf("restart %+v %+v", r, px)
	}
	req4 := req3
	req4.SkipLAN = true
	if r := do(h, Request{Cmd: "proxify", Tun: &req4}); !r.OK || !r.SkipLAN || px.starts != 3 {
		t.Fatalf("leaving the local network out needs a restart: %+v %+v", r, px)
	}
	bad := req
	bad.Rules = []Rule{{Kind: "name", Pattern: "a\nb", Action: "direct"}}
	if r := do(h, Request{Cmd: "proxify", Tun: &bad}); r.OK {
		t.Fatal("bad rules accepted")
	}
	if r := do(h, Request{Cmd: "proxify_stop"}); !r.OK || r.Proxify || px.stops != 3 {
		t.Fatalf("stop %+v", r)
	}
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
		t.Fatal("TUN after the process proxy stopped")
	}
	if r := do(h, Request{Cmd: "proxify", Tun: &req}); r.OK {
		t.Fatal("process proxy started while the TUN runs")
	}
	if r := do(&Handler{Engine: &fakeEngine{}}, Request{Cmd: "proxify", Tun: &req}); r.OK {
		t.Fatal("proxify without a Proxifier")
	}
}

// The process proxy on the TUN: programs without a rule go DIRECT.
func TestBuildTunConfigOnly(t *testing.T) {
	r := TunRequest{CorePort: 40000, User: "user12345", Pass: "pass12345", Only: true,
		Rules: []Rule{{Kind: "path-wildcard", Pattern: `C:\Games\X\*`, Action: "core"}}}
	b, err := BuildTunConfig(r)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if n := len(cfg.Rules); cfg.Rules[n-1] != "MATCH,DIRECT" || cfg.Rules[n-2] != `PROCESS-PATH-WILDCARD,C:\Games\X\*,core` {
		t.Fatalf("rules %v", cfg.Rules)
	}
	if _, err := executor.ParseWithBytes(b); err != nil {
		t.Fatal(err)
	}
}

// The local network is left out before any program's rule.
func TestBuildTunConfigSkipsTheLocalNetwork(t *testing.T) {
	r := TunRequest{CorePort: 40000, User: "user12345", Pass: "pass12345", Only: true, SkipLAN: true,
		Rules: []Rule{{Kind: "name", Pattern: "game.exe", Action: "core"}}}
	b, err := BuildTunConfig(r)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := executor.ParseWithBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	n := len(cfg.Rules)
	if lan := cfg.Rules[n-3]; lan.RuleType().String() != "GeoIP" || lan.Payload() != "lan" || lan.Adapter() != "DIRECT" || cfg.Rules[n-2].Payload() != "game.exe" {
		t.Fatalf("rules end with %v", cfg.Rules[n-3:])
	}
}

// The status says whether the NDIS driver answers.
func TestStatusReportsTheNdisDriver(t *testing.T) {
	ndis := false
	h := &Handler{Engine: &fakeEngine{}, NdisReady: func() bool { return ndis }}
	if r := h.Handle(Request{Cmd: "status"}); r.Ndis || r.Version != Version {
		t.Fatalf("status %+v", r)
	}
	ndis = true
	if r := h.Handle(Request{Cmd: "status"}); !r.Ndis {
		t.Fatal("ndis not reported")
	}
}

type connProxy struct{ fakeProxy }

func (connProxy) Conns() []Conn {
	return []Conn{{Process: "game.exe", Target: "core-7001", Network: "udp"}}
}

// While the process proxy runs, "conns" lists its flows.
func TestConnsFromProcessProxy(t *testing.T) {
	px := &connProxy{}
	h := &Handler{Engine: &fakeEngine{}, Proxy: px, Probe: func(TunRequest) error { return nil }}
	if r := h.Handle(Request{Cmd: "conns"}); len(r.Conns) != 0 {
		t.Fatalf("conns while stopped: %+v", r.Conns)
	}
	req := okReq()
	if r := do(h, Request{Cmd: "proxify", Tun: &req}); !r.OK {
		t.Fatal(r.Error)
	}
	defer do(h, Request{Cmd: "proxify_stop"})
	if r := h.Handle(Request{Cmd: "conns"}); len(r.Conns) != 1 || r.Conns[0].Process != "game.exe" {
		t.Fatalf("conns: %+v", r.Conns)
	}
}

func TestStatusReportsBuildVersion(t *testing.T) {
	prev := BuildVersion
	BuildVersion = "0.7.8"
	t.Cleanup(func() { BuildVersion = prev })
	h := &Handler{Engine: &fakeEngine{}}
	r := h.Handle(Request{Cmd: "status"})
	if !r.OK || r.Version != Version || r.Build != "0.7.8" {
		t.Fatalf("unexpected status response: %+v", r)
	}
}

// Every start or proxify names a new run, so a client can tell its own run
// from one another client started in the same mode; the reply never carries
// the upstream account.
func TestRunIDNamesEachRunAndIsClearedOnStop(t *testing.T) {
	e := &fakeEngine{}
	h := &Handler{Engine: e, Proxy: &fakeProxy{}, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	first := do(h, Request{Cmd: "start", Tun: &req})
	if !first.OK || len(first.RunID) != 32 || first.CorePort != req.CorePort {
		t.Fatalf("start = %+v", first)
	}
	if st := h.Handle(Request{Cmd: "status"}); st.RunID != first.RunID || st.CorePort != req.CorePort {
		t.Fatalf("status = %+v, want run %s", st, first.RunID)
	}
	if r := do(h, Request{Cmd: "rules", Rules: req.Rules[:1]}); r.RunID != first.RunID {
		t.Fatalf("rules changed the run: %+v", r)
	}
	again := do(h, Request{Cmd: "start", Tun: &req})
	if !again.OK || again.RunID == "" || again.RunID == first.RunID {
		t.Fatalf("same-mode restart kept run %s: %+v", first.RunID, again)
	}
	e.fail = errors.New("reload refused")
	if r := do(h, Request{Cmd: "start", Tun: &req}); r.OK || r.RunID != again.RunID {
		t.Fatalf("failed reload replaced the run: %+v", r)
	}
	e.fail = nil
	if r := do(h, Request{Cmd: "stop"}); r.RunID != "" || r.CorePort != 0 {
		t.Fatalf("stopped service still names a run: %+v", r)
	}
	px := do(h, Request{Cmd: "proxify", Tun: &req})
	if !px.OK || px.RunID == "" || px.RunID == again.RunID || px.CorePort != req.CorePort {
		t.Fatalf("proxify = %+v", px)
	}
	b, _ := json.Marshal(px)
	if strings.Contains(string(b), req.User) || strings.Contains(string(b), req.Pass) {
		t.Fatalf("reply leaks the upstream account: %s", b)
	}
}

// A conditional command is checked and run under one lock: if another
// client restarted the service after this one last looked, the command is
// refused and the other run keeps going untouched.
func TestExpectedRunIDRefusesCommandsForAnotherRun(t *testing.T) {
	e := &fakeEngine{}
	px := &fakeProxy{}
	h := &Handler{Engine: e, Proxy: px, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	idle, a, b := "", "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	if r := do(h, Request{Cmd: "start", Tun: &req, ExpectedRunID: &idle, RunID: a}); !r.OK || r.RunID != a {
		t.Fatalf("start A = %+v", r)
	}
	// Observed A; another client restarts the TUN as B before our stop.
	if r := do(h, Request{Cmd: "start", Tun: &req, RunID: b}); !r.OK || r.RunID != b {
		t.Fatalf("external restart = %+v", r)
	}
	starts, reloads := e.starts, e.reloads
	for _, c := range []Request{
		{Cmd: "stop", ExpectedRunID: &a},
		{Cmd: "proxify_stop", ExpectedRunID: &a},
		{Cmd: "rules", Rules: req.Rules[:1], ExpectedRunID: &a},
		{Cmd: "start", Tun: &req, ExpectedRunID: &a, RunID: "cccccccccccccccc"},
		{Cmd: "start", Tun: &req, ExpectedRunID: &idle, RunID: "cccccccccccccccc"},
		{Cmd: "proxify", Tun: &req, ExpectedRunID: &idle, RunID: "cccccccccccccccc"},
	} {
		r := h.Handle(c)
		if r.OK || r.Code != CodeOwnershipConflict || r.RunID != b || !r.Running {
			t.Fatalf("%s expecting %q = %+v, want OwnershipConflict with B running", c.Cmd, *c.ExpectedRunID, r)
		}
	}
	if e.stop != 0 || e.starts != starts || e.reloads != reloads || px.starts != 0 || len(h.req.Rules) != len(req.Rules) {
		t.Fatalf("a refused command reached the engine: %+v %+v", e, px)
	}
	if r := do(h, Request{Cmd: "stop", ExpectedRunID: &b}); !r.OK || r.Running || r.RunID != "" {
		t.Fatalf("owner's stop = %+v", r)
	}
	if r := do(h, Request{Cmd: "proxify", Tun: &req, ExpectedRunID: &idle, RunID: a}); !r.OK || r.RunID != a || !r.Proxify {
		t.Fatalf("proxify from idle = %+v", r)
	}
	if r := do(h, Request{Cmd: "proxify_stop", ExpectedRunID: &b}); r.Code != CodeOwnershipConflict || !r.Proxify {
		t.Fatalf("stale proxify_stop = %+v", r)
	}
}

func TestClientRunIDsMustBeWellFormedAndNew(t *testing.T) {
	h := &Handler{Engine: &fakeEngine{}, Proxy: &fakeProxy{}, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	for _, bad := range []string{"short", strings.Repeat("x", 65), "has space in it!!", "ünïcødé-run-id-000"} {
		if r := do(h, Request{Cmd: "start", Tun: &req, RunID: bad}); r.OK || r.Running {
			t.Fatalf("run_id %q accepted: %+v", bad, r)
		}
	}
	id := "Run_ID-0123456789"
	if r := do(h, Request{Cmd: "start", Tun: &req, RunID: id}); !r.OK || r.RunID != id {
		t.Fatalf("start = %+v", r)
	}
	if r := do(h, Request{Cmd: "start", Tun: &req, ExpectedRunID: &id, RunID: id}); r.OK || r.RunID != id {
		t.Fatalf("reused run_id accepted: %+v", r)
	}
	if r := h.Handle(Request{Cmd: "status"}); r.Version != "6" {
		t.Fatalf("version = %q", r.Version)
	}
}

// do sends r the way an owning client does: naming the current run, or ""
// when nothing runs, unless r names one itself.
func do(h *Handler, r Request) Response {
	if r.ExpectedRunID == nil {
		current := h.Handle(Request{Cmd: "status"}).RunID
		r.ExpectedRunID = &current
	}
	return h.Handle(r)
}

// Every state-changing command must name the run it expects; without it
// nothing changes, whether the service is idle or running.
func TestCommandsWithoutExpectedRunIDAreRefused(t *testing.T) {
	e := &fakeEngine{}
	px := &fakeProxy{}
	h := &Handler{Engine: e, Proxy: px, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	unnamed := []Request{
		{Cmd: "start", Tun: &req},
		{Cmd: "proxify", Tun: &req},
		{Cmd: "rules", Rules: req.Rules[:1]},
		{Cmd: "stop"},
		{Cmd: "proxify_stop"},
	}
	for _, c := range unnamed {
		if r := h.Handle(c); r.OK || r.Code != CodeOwnershipConflict || r.Running || r.Proxify ||
			!strings.Contains(r.Error, "expected_run_id is required") {
			t.Fatalf("idle %s without expected_run_id = %+v", c.Cmd, r)
		}
	}
	run := do(h, Request{Cmd: "start", Tun: &req})
	for _, c := range unnamed {
		if r := h.Handle(c); r.OK || r.Code != CodeOwnershipConflict || !r.Running || r.RunID != run.RunID {
			t.Fatalf("running %s without expected_run_id = %+v", c.Cmd, r)
		}
	}
	if e.starts != 1 || e.reloads != 0 || e.stop != 0 || px.starts != 0 || px.stops != 0 || len(h.req.Rules) != len(req.Rules) {
		t.Fatalf("a refused command reached the engine: %+v %+v", e, px)
	}
	h.Shutdown()
	if r := h.Handle(Request{Cmd: "status"}); r.Running || r.RunID != "" || e.stop != 1 {
		t.Fatalf("shutdown left %+v", r)
	}
}

// After Shutdown nothing starts or changes a run again, even a command a
// client sends correctly for an idle service; status still answers.
func TestShutdownRejectsCommandsAfterShutdown(t *testing.T) {
	e := &fakeEngine{}
	px := &fakeProxy{}
	h := &Handler{Engine: e, Proxy: px, Probe: func(TunRequest) error { return nil }}
	h.Shutdown()
	req := okReq()
	idle := ""
	for _, c := range []Request{
		{Cmd: "start", Tun: &req, ExpectedRunID: &idle},
		{Cmd: "proxify", Tun: &req, ExpectedRunID: &idle},
		{Cmd: "rules", Rules: req.Rules[:1], ExpectedRunID: &idle},
		{Cmd: "stop", ExpectedRunID: &idle},
		{Cmd: "proxify_stop", ExpectedRunID: &idle},
	} {
		if r := h.Handle(c); r.OK || r.Running || r.Proxify || !strings.Contains(r.Error, "shutting down") {
			t.Fatalf("%s after shutdown = %+v", c.Cmd, r)
		}
	}
	if e.starts != 0 || e.reloads != 0 || px.starts != 0 || px.sets != 0 {
		t.Fatalf("a command after shutdown reached the engine: %+v %+v", e, px)
	}
	if r := h.Handle(Request{Cmd: "status"}); !r.OK || r.Running || r.Version != Version {
		t.Fatalf("status after shutdown = %+v", r)
	}
}

// A refused reload keeps the run; one that cost the engine its TUN ends it.
func TestStartOverARunThatLosesItsTun(t *testing.T) {
	e := &fakeEngine{}
	h := &Handler{Engine: e, Probe: func(TunRequest) error { return nil }}
	req := okReq()
	do(h, Request{Cmd: "start", Tun: &req})
	e.fail = errors.New("bad config")
	if r := do(h, Request{Cmd: "start", Tun: &req}); r.OK || !r.Running {
		t.Fatalf("a refused reload ended the run: %+v", r)
	}
	e.fail = fmt.Errorf("%w: no wintun", ErrEngineStopped)
	if r := do(h, Request{Cmd: "start", Tun: &req}); r.OK || r.Running || !strings.Contains(r.Stopped, "no wintun") {
		t.Fatalf("still running without a TUN: %+v", r)
	}
}
