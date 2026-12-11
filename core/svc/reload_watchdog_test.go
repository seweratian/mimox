package svc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (e *fakeEngine) failWith(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fail = err
}

var errStoppedEngine = fmt.Errorf("%w: rollback failed: old mixed-port taken", ErrEngineStopped)

// waitStatus polls status until ok accepts it.
func waitStatus(t *testing.T, h *Handler, what string, ok func(Response) bool) Response {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		r := h.Handle(Request{Cmd: "status"})
		if ok(r) {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: status %+v", what, r)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReloadFailuresForChildProgramsAreReported(t *testing.T) {
	e := &fakeEngine{}
	var game atomic.Bool
	snap := func() ([]Proc, error) {
		ps := []Proc{{PID: 10, PPID: 1, Created: 1, Path: `C:\L\Launcher.exe`}}
		if game.Load() {
			ps = append(ps, Proc{PID: 11, PPID: 10, Created: 2, Path: `E:\Game\game.exe`})
		}
		return ps, nil
	}
	h := &Handler{Engine: e, Dial: func(int) error { return nil }, Snapshot: snap, ChildEvery: 5 * time.Millisecond}
	req := TunRequest{CorePort: 7000, User: "useruser", Pass: "passpass", Rules: []Rule{
		{Kind: "name", Pattern: "Launcher.exe", Action: "core", Children: true},
	}}
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
		t.Fatal(r.Error)
	}
	defer do(h, Request{Cmd: "stop"})
	runID := h.Handle(Request{Cmd: "status"}).RunID

	// The engine refuses the new config and keeps the old one: the run
	// goes on, and says why it did not take the child.
	e.failWith(errors.New("mixed-port answered by another process"))
	game.Store(true)
	r := waitStatus(t, h, "a failed child reload is reported", func(r Response) bool { return r.ChildReload != "" })
	if !r.Running || r.RunID != runID || !strings.Contains(r.ChildReload, "another process") {
		t.Fatalf("status after a failed child reload %+v", r)
	}
	e.failWith(nil)
	game.Store(false)
	waitStatus(t, h, "a reload that goes through clears it", func(r Response) bool { return r.ChildReload == "" && r.Running })

	// The engine could not go back and stopped: so does the run.
	e.failWith(errStoppedEngine)
	game.Store(true)
	r = waitStatus(t, h, "the run ends with the engine", func(r Response) bool { return !r.Running })
	if r.RunID != "" || r.ChildReload != "" || !strings.Contains(r.Stopped, "child programs changed") || !strings.Contains(r.Stopped, "old mixed-port taken") {
		t.Fatalf("status after the engine stopped %+v", r)
	}
}

// A process list that cannot be read is reported, not skipped, and the
// report goes once the list can be read and the rules follow it again.
func TestProcessListFailuresForChildProgramsAreReported(t *testing.T) {
	e := &fakeEngine{}
	var broken, game atomic.Bool
	snap := func() ([]Proc, error) {
		if broken.Load() {
			return nil, errors.New("snapshot: access denied")
		}
		ps := []Proc{{PID: 10, PPID: 1, Created: 1, Path: `C:\L\Launcher.exe`}}
		if game.Load() {
			ps = append(ps, Proc{PID: 11, PPID: 10, Created: 2, Path: `E:\Game\game.exe`})
		}
		return ps, nil
	}
	h := &Handler{Engine: e, Dial: func(int) error { return nil }, Snapshot: snap, ChildEvery: 5 * time.Millisecond}
	req := TunRequest{CorePort: 7000, User: "useruser", Pass: "passpass", Rules: []Rule{
		{Kind: "name", Pattern: "Launcher.exe", Action: "core", Children: true},
	}}
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
		t.Fatal(r.Error)
	}
	defer do(h, Request{Cmd: "stop"})

	broken.Store(true)
	r := waitStatus(t, h, "a failed process list is reported", func(r Response) bool { return r.ChildReload != "" })
	if !r.Running || !strings.Contains(r.ChildReload, "access denied") {
		t.Fatalf("status while the list fails %+v", r)
	}
	broken.Store(false) // the same programs as before it failed
	waitStatus(t, h, "a list that works again clears it", func(r Response) bool { return r.ChildReload == "" && r.Running })
	game.Store(true)
	waitStatus(t, h, "the rules follow the child again", func(Response) bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return strings.Contains(e.last, "game.exe")
	})
}

func TestReloadThatStopsTheEngineEndsTheRun(t *testing.T) {
	for _, cmd := range []string{"start", "rules"} {
		t.Run(cmd, func(t *testing.T) {
			e := &fakeEngine{}
			h := &Handler{Engine: e, Dial: func(int) error { return nil }}
			req := okReq()
			if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
				t.Fatal(r.Error)
			}
			runID := h.Handle(Request{Cmd: "status"}).RunID
			again := Request{Cmd: cmd, Tun: &req, Rules: req.Rules[:1]}

			// An ordinary failure: the engine went back, the run is unchanged.
			e.failWith(errors.New("refused before anything changed"))
			if r := do(h, again); r.OK || !r.Running || r.RunID != runID || r.Rules != 5 {
				t.Fatalf("%s after an ordinary failure %+v", cmd, r)
			}

			e.failWith(errStoppedEngine)
			r := do(h, again)
			if r.OK || r.Running || r.RunID != "" || !strings.Contains(r.Stopped, cmd+": the reload failed and the core stopped") {
				t.Fatalf("%s after the engine stopped %+v", cmd, r)
			}
			if h.req != nil || h.runID != "" {
				t.Fatal("the service kept the dead run")
			}
			// The run is gone for its owner too: a new start begins afresh.
			e.failWith(nil)
			if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK || r.RunID == runID {
				t.Fatalf("start after the stop %+v", r)
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.starts != 2 {
				t.Fatalf("%d cold starts, want 2 (the stopped engine is started, not reloaded)", e.starts)
			}
		})
	}
}

// socksCore listens like the user core's SOCKS5 inbound: it takes
// user/pass (or, with user "", no authentication).
func socksCore(t *testing.T, user, pass string) int {
	return serve(t, func(c net.Conn) {
		greet := make([]byte, 3)
		if _, err := io.ReadFull(c, greet); err != nil {
			return
		}
		if user == "" {
			c.Write([]byte{0x05, 0x00})
			return
		}
		c.Write([]byte{0x05, 0x02})
		head := make([]byte, 2)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		u := make([]byte, head[1])
		io.ReadFull(c, u)
		pl := make([]byte, 1)
		io.ReadFull(c, pl)
		p := make([]byte, pl[0])
		io.ReadFull(c, p)
		status := byte(0x01)
		if string(u) == user && string(p) == pass {
			status = 0x00
		}
		c.Write([]byte{0x01, status})
	})
}

// serve runs handle for every connection on a loopback port.
func serve(t *testing.T, handle func(net.Conn)) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func probedHandler(port int) (*Handler, TunRequest) {
	req := okReq()
	req.CorePort = port
	return &Handler{Engine: &fakeEngine{}, WatchEvery: 5 * time.Millisecond}, req
}

func TestWatchdogKeepsTheRunWhileItsCoreAnswers(t *testing.T) {
	req := okReq()
	req.CorePort = socksCore(t, req.User, req.Pass)
	if err := defaultProbe(req); err != nil {
		t.Fatalf("the core itself fails the probe: %v", err)
	}
	open := TunRequest{CorePort: socksCore(t, "", "")}
	if err := defaultProbe(open); err != nil {
		t.Fatalf("a core without an account fails the probe: %v", err)
	}

	h, _ := probedHandler(req.CorePort)
	if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
		t.Fatal(r.Error)
	}
	defer do(h, Request{Cmd: "stop"})
	time.Sleep(100 * time.Millisecond) // twenty probes
	if r := h.Handle(Request{Cmd: "status"}); !r.Running {
		t.Fatalf("the watchdog stopped a run whose core answers: %+v", r)
	}
}

func TestWatchdogStopsWhenAnotherProgramHoldsTheCorePort(t *testing.T) {
	cases := map[string]func(t *testing.T, req TunRequest) int{
		"http server": func(t *testing.T, _ TunRequest) int {
			return serve(t, func(c net.Conn) {
				c.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
			})
		},
		"socks5 with another account": func(t *testing.T, req TunRequest) int {
			return socksCore(t, "someone-else", "not-"+req.Pass)
		},
	}
	for name, occupant := range cases {
		t.Run(name, func(t *testing.T) {
			req := okReq()
			port := occupant(t, req)
			req.CorePort = port
			if err := defaultProbe(req); err == nil {
				t.Fatal("the probe took the other program for the core")
			}
			h, _ := probedHandler(port)
			if r := do(h, Request{Cmd: "start", Tun: &req}); !r.OK {
				t.Fatal(r.Error)
			}
			r := waitStatus(t, h, "the watchdog stops the TUN", func(r Response) bool { return !r.Running })
			if !strings.Contains(r.Stopped, fmt.Sprint(port)) || !strings.Contains(r.Stopped, "SOCKS5") {
				t.Fatalf("stopped without saying why: %q", r.Stopped)
			}
			if strings.Contains(r.Stopped, req.User) || strings.Contains(r.Stopped, req.Pass) {
				t.Fatalf("the reason shows the account: %q", r.Stopped)
			}
		})
	}
}

// The probe's bytes on the wire, for the record: greeting, then RFC 1929.
func TestWatchdogProbeSpeaksSOCKS5(t *testing.T) {
	got := make(chan []byte, 1)
	port := serve(t, func(c net.Conn) {
		buf := make([]byte, 64)
		n, _ := io.ReadFull(c, buf[:3])
		c.Write([]byte{0x05, 0x02})
		m, _ := c.Read(buf[n:])
		got <- buf[:n+m]
		c.Write([]byte{0x01, 0x00})
	})
	if err := defaultProbe(TunRequest{CorePort: port, User: "useruser", Pass: "pw"}); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0x05, 0x01, 0x02, 0x01, 8}, "useruser\x02pw"...)
	if b := <-got; !bytes.Equal(b, want) {
		t.Fatalf("probe sent %#v, want %#v", b, want)
	}
}
