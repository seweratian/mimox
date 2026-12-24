package winsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

type fakeService struct {
	mu       sync.Mutex
	dialErr  error
	version  string
	ndis     bool
	groups   bool
	skipLAN  bool
	running  bool
	only     bool
	proxify  bool
	stopped  string
	lastReq  *Request
	requests []Request
	failCmd  map[string]string
	// runs numbers the runs the service named itself (another client's).
	runs     int
	runID    string
	corePort int
	// before runs under the lock ahead of each command, to inject what
	// another client does between two commands of the adapter.
	before func(f *fakeService, req Request)
	// loseReply executes these commands but drops their answer.
	loseReply map[string]bool
}

// newRun records a fresh run the way mimox-svc does on start or proxify.
func (f *fakeService) newRun(port int, id string) {
	if id == "" {
		f.runs++
		id = fmt.Sprintf("external-run-%d", f.runs)
	}
	f.runID = id
	f.corePort = port
}

// restartExternally is another client starting the same mode again.
func (f *fakeService) restartExternally(port int) {
	f.newRun(port, "")
}

func newFakeService() *fakeService {
	return &fakeService{version: ProtocolVersion, ndis: true, groups: true, skipLAN: true}
}

func (f *fakeService) handle(req Request) Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := req
	f.lastReq = &copied
	f.requests = append(f.requests, copied)
	if f.before != nil {
		f.before(f, req)
	}
	resp := func(ok bool, errMsg string) Response {
		out := Response{
			OK:      ok,
			Error:   errMsg,
			Running: f.running,
			Only:    f.only,
			Proxify: f.proxify,
			Stopped: f.stopped,
			Version: f.version,
			Ndis:    f.ndis,
			Groups:  f.groups,
			SkipLAN: f.skipLAN,
		}
		if f.running || f.proxify {
			out.RunID, out.CorePort = f.runID, f.corePort
		}
		return out
	}
	// The same atomic check mimox-svc makes for protocol v6.
	if want := req.ExpectedRunID; want != nil && req.Cmd != "status" {
		busy := f.running || f.proxify
		if (*want == "" && busy) || (*want != "" && (!busy || f.runID != *want)) {
			out := resp(false, "run "+*want+" is not the current run")
			out.Code = CodeOwnershipConflict
			return out
		}
	}
	if msg, bad := f.failCmd[req.Cmd]; bad {
		return resp(false, msg)
	}
	switch req.Cmd {
	case "status":
		return resp(true, "")
	case "start":
		if f.proxify {
			return resp(false, "process proxy is running")
		}
		f.running = true
		f.only = req.Tun != nil && req.Tun.Only
		f.newRun(req.Tun.CorePort, req.RunID)
		f.stopped = ""
		return resp(true, "")
	case "stop":
		f.running = false
		f.only = false
		f.proxify = false
		f.stopped = ""
		return resp(true, "")
	case "proxify":
		if f.running {
			return resp(false, "TUN is running")
		}
		f.proxify = true
		f.newRun(req.Tun.CorePort, req.RunID)
		f.stopped = ""
		return resp(true, "")
	case "proxify_stop":
		f.running = false
		f.only = false
		f.proxify = false
		f.stopped = ""
		return resp(true, "")
	default:
		return resp(false, "unknown command")
	}
}

// pipeTransport exercises LineClient JSON-line framing over net.Pipe.
type pipeTransport struct {
	svc *fakeService
}

func (p pipeTransport) Dial(context.Context) (io.ReadWriteCloser, error) {
	p.svc.mu.Lock()
	err := p.svc.dialErr
	p.svc.mu.Unlock()
	if err != nil {
		return nil, err
	}
	clientConn, serverConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		line, err := bufio.NewReader(serverConn).ReadBytes('\n')
		if err != nil {
			return
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			b, _ := json.Marshal(Response{OK: false, Error: err.Error()})
			_, _ = serverConn.Write(append(b, '\n'))
			return
		}
		resp := p.svc.handle(req)
		p.svc.mu.Lock()
		lost := p.svc.loseReply[req.Cmd]
		p.svc.mu.Unlock()
		if lost {
			return
		}
		b, _ := json.Marshal(resp)
		_, _ = serverConn.Write(append(b, '\n'))
	}()
	return clientConn, nil
}

func testDeployment(id string) session.Deployment {
	return session.Deployment{
		ID:                  id,
		PlanID:              "plan-1",
		MixedPort:           17890,
		PrivilegedSocksPort: 17891,
		PrivilegedSocksUser: "user_0123456789abcdef",
		PrivilegedSocksPass: "pass_0123456789abcdef0123",
	}
}

func newTestAdapter(t *testing.T, svc *fakeService) *Adapter {
	t.Helper()
	a, err := NewWithClient(t.TempDir(), LineClient{Transport: pipeTransport{svc: svc}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Each forced policy group goes to its own listener; one the deployment does
// not have refuses the program, and never sends it another way.
func TestForcedPolicyGroups(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	d := testDeployment("d1")
	d.ProfileID, d.GroupPorts = 1, map[string]int{"Game": 17900}
	rule := func(profile int64, group string) session.PrivilegedRule {
		return session.PrivilegedRule{Kind: "name", Pattern: "g.exe", Action: "group", ProfileID: profile, Group: group}
	}
	plain := session.PrivilegedRule{Kind: "name", Pattern: "p.exe", Action: "core"}
	intent := func(rules ...session.PrivilegedRule) session.PrivilegedIntent {
		return session.PrivilegedIntent{Mode: session.PrivilegedProxify, Rules: rules}
	}
	if fact, err := a.Apply(t.Context(), d, intent(rule(1, "Game"), rule(1, "Gone"), rule(2, "Game"), plain)); err != nil {
		t.Fatal(fact, err)
	}
	var sent []Rule
	for _, r := range svc.requests {
		if r.Cmd == "proxify" {
			sent = r.Tun.Rules
		}
	}
	reject := Rule{Kind: "name", Pattern: "g.exe", Action: "reject"}
	want := []Rule{{Kind: "name", Pattern: "g.exe", Action: "group", Port: 17900}, reject, reject, {Kind: "name", Pattern: "p.exe", Action: "core"}}
	if !slices.Equal(sent, want) {
		t.Fatalf("rules %+v, want %+v", sent, want)
	}

	// A 3.0.x service cannot: what it runs stops, and the user is told.
	svc.groups = false
	fact, err := a.Apply(t.Context(), d, intent(rule(1, "Game")))
	if err == nil || fact.Reason == nil || fact.Reason.Code != "ServiceOutdated" || svc.proxify {
		t.Fatalf("outdated service: %+v, %v, still running %v", fact, err, svc.proxify)
	}
	// It still takes the rules it knows.
	if fact, err := a.Apply(t.Context(), d, intent(rule(1, "Gone"), plain)); err != nil {
		t.Fatal(fact, err)
	}
}

func TestTheLocalNetworkIsLeftOut(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	intent := session.PrivilegedIntent{Mode: session.PrivilegedProxify, SkipLAN: true}
	if fact, err := a.Apply(t.Context(), testDeployment("d1"), intent); err != nil {
		t.Fatal(fact, err)
	}
	if !slices.ContainsFunc(svc.requests, func(r Request) bool { return r.Cmd == "proxify" && r.Tun.SkipLAN }) {
		t.Fatalf("the service was not told: %+v", svc.requests)
	}
	// An older service would silently capture it.
	svc.skipLAN = false
	fact, err := a.Apply(t.Context(), testDeployment("d1"), intent)
	if err == nil || fact.Reason == nil || fact.Reason.Code != "ServiceOutdated" || svc.proxify {
		t.Fatalf("outdated service: %+v, %v, still running %v", fact, err, svc.proxify)
	}
}

func TestCapabilitiesAndErrorClassification(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)

	caps := a.Capabilities(t.Context())
	if !caps.ServiceAvailable || caps.ServiceVersion != "6" || !caps.TunSupported || !caps.ProxifierSupported || !caps.NdisAvailable || caps.Reason != "" {
		t.Fatalf("healthy capabilities = %+v", caps)
	}

	svc.dialErr = ErrServiceNotInstalled
	if caps := a.Capabilities(t.Context()); caps.ServiceAvailable || caps.Reason != "ServiceNotInstalled" {
		t.Fatalf("not installed = %+v", caps)
	}
	fact, err := a.Observe(t.Context(), nil, nil)
	if err != nil || fact.Observed != session.ResourceUnavailable || fact.Reason == nil || fact.Reason.Code != "ServiceNotInstalled" {
		t.Fatalf("observe uninstalled = %+v, %v", fact, err)
	}
	// Release on uninstalled service is non-fatal so stop/shutdown never stall.
	rel, err := a.Release(t.Context())
	if err != nil || rel.Observed != session.ResourceUnavailable || rel.Owner != session.OwnerNone {
		t.Fatalf("release uninstalled = %+v, %v", rel, err)
	}

	svc.dialErr = ErrAccessDenied
	if caps := a.Capabilities(t.Context()); caps.ServiceAvailable || caps.Reason != "AccessDenied" {
		t.Fatalf("access denied = %+v", caps)
	}

	svc.dialErr = nil
	svc.version = "5"
	if caps := a.Capabilities(t.Context()); !caps.ServiceAvailable || caps.ServiceVersion != "5" || caps.TunSupported || caps.Reason != "ProtocolMismatch" {
		t.Fatalf("protocol mismatch = %+v", caps)
	}
	if fact, err := a.Apply(t.Context(), testDeployment("d1"), session.PrivilegedIntent{Mode: session.PrivilegedTun}); err == nil || fact.Reason == nil || fact.Reason.Code != "ProtocolMismatch" {
		t.Fatalf("apply version mismatch = %+v, %v", fact, err)
	}

	svc.version = ProtocolVersion
	svc.ndis = false
	if fact, err := a.Apply(t.Context(), testDeployment("d1"), session.PrivilegedIntent{Mode: session.PrivilegedProxify}); err == nil || fact.Observed != session.ResourceUnavailable || fact.Reason == nil || fact.Reason.Code != "DriverUnavailable" {
		t.Fatalf("apply proxify without ndis = %+v, %v", fact, err)
	}
}

func TestTunTunOnlyProxifyLifecycleAndAntiLoopRules(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")

	// Start full TUN with user rule.
	tunIntent := session.PrivilegedIntent{
		Mode:  session.PrivilegedTun,
		Stack: "gvisor",
		MTU:   1400,
		IPv6:  true,
		Rules: []session.PrivilegedRule{
			{Kind: "name", Pattern: "Game.exe", Action: "core", Children: true},
		},
	}
	fact, err := a.Apply(t.Context(), dep, tunIntent)
	if err != nil || fact.Observed != session.ResourceOn || fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-1" {
		t.Fatalf("apply tun = %+v, %v", fact, err)
	}
	var startReq *Request
	for i := range svc.requests {
		if svc.requests[i].Cmd == "start" {
			startReq = &svc.requests[i]
		}
	}
	if startReq == nil || startReq.Tun == nil || startReq.Tun.CorePort != dep.PrivilegedSocksPort ||
		startReq.Tun.User != dep.PrivilegedSocksUser || startReq.Tun.Pass != dep.PrivilegedSocksPass ||
		startReq.Tun.Only || startReq.Tun.Stack != "gvisor" || startReq.Tun.MTU != 1400 || !startReq.Tun.IPv6 {
		t.Fatalf("start request = %+v", startReq)
	}
	if r := startReq.Tun.Rules; len(r) != 1 || r[0].Pattern != "Game.exe" || r[0].Action != "core" || !r[0].Children {
		t.Fatalf("rules = %+v", r)
	}

	// Switch online to tun_only.
	tunOnlyIntent := session.PrivilegedIntent{Mode: session.PrivilegedTunOnly, Rules: tunIntent.Rules}
	fact, err = a.Apply(t.Context(), dep, tunOnlyIntent)
	if err != nil || fact.Target != "tun_only:dep-1" || !svc.only {
		t.Fatalf("apply tun_only = %+v, %v (only=%v)", fact, err, svc.only)
	}

	// Switch online from TUN family to Proxify (must stop TUN first, then proxify).
	proxIntent := session.PrivilegedIntent{Mode: session.PrivilegedProxify, Rules: tunIntent.Rules}
	fact, err = a.Apply(t.Context(), dep, proxIntent)
	if err != nil || fact.Target != "proxify:dep-1" || !svc.proxify || svc.running {
		t.Fatalf("apply proxify = %+v, %v (running=%v proxify=%v)", fact, err, svc.running, svc.proxify)
	}
	if svc.lastReq == nil {
		t.Fatal("missing requests")
	}

	// Switch to off releases cleanly.
	fact, err = a.Apply(t.Context(), dep, session.PrivilegedIntent{Mode: session.PrivilegedOff})
	if err != nil || fact.Observed != session.ResourceOff || fact.Owner != session.OwnerNone || svc.proxify || svc.running {
		t.Fatalf("apply off = %+v, %v", fact, err)
	}
}

func TestExternalOwnershipConflictIsNeverSilentlyOverwritten(t *testing.T) {
	svc := newFakeService()
	svc.running = true // externally started (no receipt in our dataDir)
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")

	fact, err := a.Apply(t.Context(), dep, session.PrivilegedIntent{Mode: session.PrivilegedTun})
	if err == nil || fact.Owner != session.OwnerExternal || fact.Reason == nil || fact.Reason.Code != "ExternalConflict" {
		t.Fatalf("apply over external = %+v, %v", fact, err)
	}
	// Release must leave the externally owned service running.
	rel, err := a.Release(t.Context())
	if err != nil || rel.Owner != session.OwnerExternal || !svc.running {
		t.Fatalf("release external = %+v, %v (running=%v)", rel, err, svc.running)
	}
}

func TestUnexpectedServiceStopReportedAsDegradedDrift(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}

	if _, err := a.Apply(t.Context(), dep, intent); err != nil {
		t.Fatal(err)
	}
	// Simulate watchdog stopping mimox-svc because the core stopped answering.
	svc.mu.Lock()
	svc.running = false
	svc.stopped = "core on 127.0.0.1:17891 stopped answering"
	svc.mu.Unlock()

	fact, err := a.Observe(t.Context(), &dep, &intent)
	if err != nil || fact.Observed != session.ResourceOff || fact.Reason == nil ||
		fact.Reason.Code != "ServiceStopped" || !strings.Contains(fact.Reason.Message, "stopped answering") {
		t.Fatalf("observe stopped = %+v, %v", fact, err)
	}
}

func TestValidateIntentRejectsUnsafeInputs(t *testing.T) {
	cases := []session.PrivilegedIntent{
		{Mode: "shell"},
		{Mode: session.PrivilegedTun, Stack: "bad"},
		{Mode: session.PrivilegedTun, MTU: 500},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "geoip", Pattern: "cn", Action: "direct"}}},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "name", Pattern: "a\nexe", Action: "direct"}}},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "name", Pattern: "a.exe", Action: "listener"}}},
	}
	for i, tc := range cases {
		if err := ValidateIntent(tc); err == nil {
			t.Errorf("case %d accepted: %+v", i, tc)
		}
	}
	tooMany := make([]session.PrivilegedRule, maxRules+1)
	for i := range tooMany {
		tooMany[i] = session.PrivilegedRule{Kind: "name", Pattern: "app.exe", Action: "core"}
	}
	if err := ValidateIntent(session.PrivilegedIntent{Mode: session.PrivilegedTun, Rules: tooMany}); err == nil {
		t.Fatal("accepted more than 512 rules")
	}
	// Confirm ErrUnsupportedPlatform maps cleanly.
	if code, _ := classifyError(errors.Join(ErrUnsupportedPlatform)); code != "Unsupported" {
		t.Fatalf("classify unsupported = %q", code)
	}
}

func TestFailedSwitchKeepsTheReceiptOfTheModeStillRunning(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}
	depA, depB := testDeployment("dep-a"), testDeployment("dep-b")
	if _, err := a.Apply(t.Context(), depA, intent); err != nil {
		t.Fatal(err)
	}

	// The service refuses B and keeps running A.
	svc.mu.Lock()
	svc.failCmd = map[string]string{"start": "core B unreachable"}
	svc.mu.Unlock()
	if _, err := a.Apply(t.Context(), depB, intent); err == nil {
		t.Fatal("failed switch reported success")
	}
	receipt, err := a.loadReceipt()
	if err != nil || receipt == nil || receipt.DeploymentID != "dep-a" || receipt.Target != "tun:dep-a" {
		t.Fatalf("receipt after failed switch = %+v, %v", receipt, err)
	}
	if fact, err := a.Observe(t.Context(), &depA, &intent); err != nil || fact.Observed != session.ResourceOn ||
		fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-a" {
		t.Fatalf("restored A = %+v, %v", fact, err)
	}

	// If the refused start also stopped the service, nothing is owned.
	svc.mu.Lock()
	svc.running = false
	svc.mu.Unlock()
	if _, err := a.Apply(t.Context(), depB, intent); err == nil {
		t.Fatal("failed start reported success")
	}
	if receipt, err := a.loadReceipt(); err != nil || receipt != nil {
		t.Fatalf("receipt with the service off = %+v, %v", receipt, err)
	}
}

func (f *fakeService) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.requests))
	for i, r := range f.requests {
		out[i] = r.Cmd
	}
	return out
}

func stopsSent(f *fakeService) int {
	n := 0
	for _, c := range f.commands() {
		if c == "stop" || c == "proxify_stop" {
			n++
		}
	}
	return n
}

// Another client restarting mimox-svc in the same mode replaces the run
// MimoX started: the receipt's mode still matches, but the run ID does not,
// so MimoX reports an external owner and never stops the new run.
func TestSameModeRestartByAnotherClientIsNotOwned(t *testing.T) {
	for _, intent := range []session.PrivilegedIntent{{Mode: session.PrivilegedTun}, {Mode: session.PrivilegedProxify}} {
		t.Run(intent.Mode, func(t *testing.T) {
			svc := newFakeService()
			a := newTestAdapter(t, svc)
			dep := testDeployment("dep-1")
			if fact, err := a.Apply(t.Context(), dep, intent); err != nil || fact.Owner != session.OwnerMimoX {
				t.Fatalf("apply = %+v, %v", fact, err)
			}
			if r, _ := a.loadReceipt(); r == nil || len(r.RunID) != 32 || r.RunID != svc.runID || r.CorePort != dep.PrivilegedSocksPort || r.Pending != nil {
				t.Fatalf("receipt = %+v", r)
			}
			raw, _ := os.ReadFile(a.receiptPath())
			if strings.Contains(string(raw), dep.PrivilegedSocksPass) || strings.Contains(string(raw), dep.PrivilegedSocksUser) {
				t.Fatalf("receipt stores the upstream account: %s", raw)
			}

			svc.mu.Lock()
			svc.restartExternally(dep.PrivilegedSocksPort) // same mode and port, someone else's run
			svc.mu.Unlock()
			fact, err := a.Observe(t.Context(), &dep, &intent)
			if err != nil || fact.Owner != session.OwnerExternal || fact.Reason == nil || fact.Reason.Code != "ExternalConflict" {
				t.Fatalf("observe = %+v, %v", fact, err)
			}
			if fact, err := a.Apply(t.Context(), dep, intent); err == nil || fact.Owner != session.OwnerExternal {
				t.Fatalf("apply over the foreign run = %+v, %v", fact, err)
			}
			before := stopsSent(svc)
			rel, err := a.Release(t.Context())
			if err != nil || rel.Owner != session.OwnerExternal || rel.Observed != session.ResourceOn {
				t.Fatalf("release = %+v, %v", rel, err)
			}
			if stopsSent(svc) != before || observedMode(svc.handle(Request{Cmd: "status"})) != intent.Mode {
				t.Fatalf("release stopped a run MimoX did not start: %v", svc.commands())
			}
			if r, _ := a.loadReceipt(); r != nil {
				t.Fatalf("receipt of a gone run kept: %+v", r)
			}
		})
	}
}

func TestARunMimoXCannotProveIsNeverStopped(t *testing.T) {
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}
	dep := testDeployment("dep-1")

	// A receipt without a run ID proves nothing.
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	if err := a.saveReceipt(ownershipReceipt{runRecord: runRecord{Mode: intent.Mode, Target: targetFor(intent.Mode, dep.ID), DeploymentID: dep.ID}}); err != nil {
		t.Fatal(err)
	}
	svc.running = true
	svc.restartExternally(dep.PrivilegedSocksPort)
	if obs, _ := a.Observe(t.Context(), &dep, &intent); obs.Owner != session.OwnerUnknown || obs.Reason.Code != "InvalidReceipt" {
		t.Fatalf("observe unverified = %+v", obs)
	}
	if fact, err := a.Apply(t.Context(), dep, intent); err == nil || fact.Reason.Code != "InvalidReceipt" {
		t.Fatalf("apply over unverified = %+v, %v", fact, err)
	}
	if rel, err := a.Release(t.Context()); err == nil || rel.Owner != session.OwnerUnknown || stopsSent(svc) != 0 {
		t.Fatalf("release unverified = %+v, %v, %v", rel, err, svc.commands())
	}

	// A run on another upstream port is not ours either.
	svc = newFakeService()
	b := newTestAdapter(t, svc)
	if _, err := b.Apply(t.Context(), dep, intent); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.corePort = dep.PrivilegedSocksPort + 1
	svc.mu.Unlock()
	if obs, _ := b.Observe(t.Context(), &dep, &intent); obs.Owner != session.OwnerExternal {
		t.Fatalf("observe other port = %+v", obs)
	}
	if _, err := b.Release(t.Context()); err != nil || stopsSent(svc) != 0 {
		t.Fatalf("release other port = %v, %v", err, svc.commands())
	}
}

// A protocol v5 service can neither take a chosen run ID nor check one, so
// it is never started, even when it is idle.
func TestAVersion5ServiceIsNeverStarted(t *testing.T) {
	for _, mode := range []string{session.PrivilegedTun, session.PrivilegedProxify} {
		svc := newFakeService()
		svc.version = "5"
		a := newTestAdapter(t, svc)
		dep := testDeployment("dep-1")
		intent := session.PrivilegedIntent{Mode: mode}
		fact, err := a.Apply(t.Context(), dep, intent)
		if err == nil || fact.Observed != session.ResourceUnavailable || fact.Reason == nil || fact.Reason.Code != "ProtocolMismatch" {
			t.Fatalf("%s on v5 = %+v, %v", mode, fact, err)
		}
		for _, c := range svc.commands() {
			if c != "status" {
				t.Fatalf("%s on v5 sent %v", mode, svc.commands())
			}
		}
		if svc.running || svc.proxify {
			t.Fatalf("%s on v5 left the service running", mode)
		}
		if obs, _ := a.Observe(t.Context(), &dep, &intent); obs.Reason == nil || obs.Reason.Code != "ProtocolMismatch" {
			t.Fatalf("observe v5 = %+v", obs)
		}
		if caps := a.Capabilities(t.Context()); caps.TunSupported || caps.Reason != "ProtocolMismatch" {
			t.Fatalf("capabilities v5 = %+v", caps)
		}
		if r, _ := a.loadReceipt(); r != nil {
			t.Fatalf("receipt for a v5 service = %+v", r)
		}
	}
}

// Observe sees run A; before Release's stop arrives another client
// restarts the service as run B. The service refuses the stop, B keeps
// running, and Release reports the external owner.
func TestReleaseRacingAnExternalRestartNeverStopsTheNewRun(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}
	if _, err := a.Apply(t.Context(), dep, intent); err != nil {
		t.Fatal(err)
	}
	if fact, err := a.Observe(t.Context(), &dep, &intent); err != nil || fact.Owner != session.OwnerMimoX {
		t.Fatalf("observe A = %+v, %v", fact, err)
	}
	svc.mu.Lock()
	svc.before = func(f *fakeService, req Request) {
		if req.Cmd == "stop" {
			f.restartExternally(dep.PrivilegedSocksPort)
			f.before = nil
		}
	}
	svc.mu.Unlock()
	rel, err := a.Release(t.Context())
	if err != nil || rel.Owner != session.OwnerExternal || rel.Reason == nil || rel.Reason.Code != "ExternalConflict" {
		t.Fatalf("release = %+v, %v", rel, err)
	}
	if !svc.running || svc.runID != "external-run-1" {
		t.Fatalf("run B was stopped: running=%v run=%q", svc.running, svc.runID)
	}
	if r, _ := a.loadReceipt(); r != nil {
		t.Fatalf("receipt kept for a run that is gone: %+v", r)
	}
}

// If the owned run stops by itself between Release's status and its stop,
// the refused stop shows an idle service: Release reports off, not a
// foreign run.
func TestReleaseRacingAStopReportsOff(t *testing.T) {
	for _, mode := range []string{session.PrivilegedTun, session.PrivilegedProxify} {
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		dep := testDeployment("dep-1")
		if _, err := a.Apply(t.Context(), dep, session.PrivilegedIntent{Mode: mode}); err != nil {
			t.Fatal(err)
		}
		svc.mu.Lock()
		svc.before = func(f *fakeService, req Request) {
			if req.Cmd == "stop" || req.Cmd == "proxify_stop" {
				f.running, f.proxify, f.stopped = false, false, "core stopped answering"
				f.before = nil
			}
		}
		svc.mu.Unlock()
		rel, err := a.Release(t.Context())
		if err != nil || rel.Observed != session.ResourceOff || rel.Owner != session.OwnerNone || rel.Target != "" || rel.Reason != nil {
			t.Fatalf("%s: release = %+v, %v", mode, rel, err)
		}
		if r, _ := a.loadReceipt(); r != nil {
			t.Fatalf("%s: receipt kept: %+v", mode, r)
		}
	}
}

// The same race in Apply: MimoX updates its run A while another client
// restarts the service as B. The service refuses to replace B.
func TestApplyRacingAnExternalRestartNeverTakesOverTheNewRun(t *testing.T) {
	for _, next := range []string{session.PrivilegedTun, session.PrivilegedProxify} {
		t.Run(next, func(t *testing.T) {
			svc := newFakeService()
			a := newTestAdapter(t, svc)
			depA, depB := testDeployment("dep-a"), testDeployment("dep-b")
			if _, err := a.Apply(t.Context(), depA, session.PrivilegedIntent{Mode: session.PrivilegedTun}); err != nil {
				t.Fatal(err)
			}
			svc.mu.Lock()
			svc.before = func(f *fakeService, req Request) {
				if req.Cmd != "status" {
					f.restartExternally(depA.PrivilegedSocksPort)
					f.before = nil
				}
			}
			svc.mu.Unlock()
			intent := session.PrivilegedIntent{Mode: next}
			fact, err := a.Apply(t.Context(), depB, intent)
			if err == nil || fact.Owner != session.OwnerExternal || fact.Reason == nil || fact.Reason.Code != "ExternalConflict" {
				t.Fatalf("apply = %+v, %v", fact, err)
			}
			if !svc.running || svc.proxify || svc.runID != "external-run-1" {
				t.Fatalf("run B was replaced: %v %q %v", svc.running, svc.runID, svc.commands())
			}
			if stopsSent(svc) > 1 {
				t.Fatalf("stopped more than once: %v", svc.commands())
			}
			if rel, err := a.Release(t.Context()); err != nil || rel.Owner != session.OwnerExternal || !svc.running {
				t.Fatalf("release after the race = %+v, %v", rel, err)
			}
		})
	}
}

func writePending(t *testing.T, a *Adapter, confirmed runRecord, pending runRecord) {
	t.Helper()
	if err := a.saveReceipt(ownershipReceipt{runRecord: confirmed, Pending: &pending}); err != nil {
		t.Fatal(err)
	}
}

func record(mode string, d session.Deployment, id string) runRecord {
	return runRecord{Mode: mode, Target: targetFor(mode, d.ID), DeploymentID: d.ID, RunID: id, CorePort: d.PrivilegedSocksPort}
}

// Each crash window leaves a receipt that a restarted control plane
// settles against the service's status without losing ownership.
func TestCrashWindowsAreRecoveredFromThePendingReceipt(t *testing.T) {
	tun := session.PrivilegedTun
	intent := session.PrivilegedIntent{Mode: tun}
	depA, depB := testDeployment("dep-a"), testDeployment("dep-b")
	runA, runB := strings.Repeat("a", 32), strings.Repeat("b", 32)
	restart := func(svc *fakeService, a *Adapter) *Adapter {
		next, err := NewWithClient(a.dataDir, LineClient{Transport: pipeTransport{svc: svc}})
		if err != nil {
			t.Fatal(err)
		}
		return next
	}

	t.Run("pending written, command never sent, A still runs", func(t *testing.T) {
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		svc.running = true
		svc.newRun(depA.PrivilegedSocksPort, runA)
		writePending(t, a, record(tun, depA, runA), record(tun, depB, runB))
		a = restart(svc, a)
		fact, err := a.Observe(t.Context(), &depA, &intent)
		if err != nil || fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-a" {
			t.Fatalf("observe = %+v, %v", fact, err)
		}
		if r, _ := a.loadReceipt(); r == nil || r.RunID != runA || r.Pending != nil {
			t.Fatalf("receipt = %+v", r)
		}
	})

	t.Run("pending written from idle, command never sent", func(t *testing.T) {
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		writePending(t, a, runRecord{}, record(tun, depB, runB))
		a = restart(svc, a)
		if fact, err := a.Observe(t.Context(), &depB, &intent); err != nil || fact.Observed != session.ResourceOff || fact.Reason != nil {
			t.Fatalf("observe = %+v, %v", fact, err)
		}
		if r, _ := a.loadReceipt(); r != nil {
			t.Fatalf("receipt = %+v", r)
		}
	})

	t.Run("B started, answer lost, then crash", func(t *testing.T) {
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		svc.running = true
		svc.newRun(depB.PrivilegedSocksPort, runB)
		writePending(t, a, record(tun, depA, runA), record(tun, depB, runB))
		a = restart(svc, a)
		fact, err := a.Observe(t.Context(), &depB, &intent)
		if err != nil || fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-b" {
			t.Fatalf("observe = %+v, %v", fact, err)
		}
		rel, err := a.Release(t.Context())
		if err != nil || rel.Observed != session.ResourceOff || svc.running {
			t.Fatalf("release B = %+v, %v", rel, err)
		}
		if last := svc.lastReq; last == nil || last.Cmd != "status" {
			t.Fatalf("last request = %+v", last)
		}
		for _, r := range svc.requests {
			if r.Cmd == "stop" && (r.ExpectedRunID == nil || *r.ExpectedRunID != runB) {
				t.Fatalf("stop without proof of B: %+v", r)
			}
		}
	})

	t.Run("B started, final receipt write failed", func(t *testing.T) {
		// What the failed write leaves on disk: A confirmed, B pending,
		// and the service running B.
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		svc.running = true
		svc.newRun(depB.PrivilegedSocksPort, runB)
		writePending(t, a, record(tun, depA, runA), record(tun, depB, runB))
		a = restart(svc, a)
		rel, err := a.Release(t.Context())
		if err != nil || rel.Observed != session.ResourceOff || svc.running || stopsSent(svc) != 1 {
			t.Fatalf("release = %+v, %v, %v", rel, err, svc.commands())
		}
		if r, _ := a.loadReceipt(); r != nil {
			t.Fatalf("receipt = %+v", r)
		}
	})

	t.Run("same-mode update refused, A kept", func(t *testing.T) {
		svc := newFakeService()
		a := newTestAdapter(t, svc)
		if _, err := a.Apply(t.Context(), depA, intent); err != nil {
			t.Fatal(err)
		}
		owned := svc.runID
		svc.failCmd = map[string]string{"start": "core B unreachable"}
		if _, err := a.Apply(t.Context(), depB, intent); err == nil {
			t.Fatal("refused update reported success")
		}
		a = restart(svc, a)
		if r, _ := a.loadReceipt(); r == nil || r.RunID != owned || r.Pending != nil {
			t.Fatalf("receipt after refusal = %+v", r)
		}
		svc.failCmd = nil
		if rel, err := a.Release(t.Context()); err != nil || rel.Observed != session.ResourceOff || svc.running {
			t.Fatalf("release A = %+v, %v", rel, err)
		}
	})
}

// When only the answer to start is lost, the next status shows the run
// MimoX named, so Apply still succeeds and owns it.
func TestALostAnswerIsSettledByTheRunID(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}
	svc.loseReply = map[string]bool{"start": true}
	fact, err := a.Apply(t.Context(), dep, intent)
	if err != nil || fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-1" {
		t.Fatalf("apply with a lost answer = %+v, %v", fact, err)
	}
	if r, _ := a.loadReceipt(); r == nil || r.RunID != svc.runID || r.Pending != nil {
		t.Fatalf("receipt = %+v", r)
	}
	svc.loseReply = nil
	if rel, err := a.Release(t.Context()); err != nil || rel.Observed != session.ResourceOff {
		t.Fatalf("release = %+v, %v", rel, err)
	}
}
