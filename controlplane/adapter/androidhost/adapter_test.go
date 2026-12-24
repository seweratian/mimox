package androidhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// fakeHost stands in for the Kotlin VpnService host and the linked core.
type fakeHost struct {
	mu        sync.Mutex
	state     HostState
	failStart []error         // consumed by successive starts
	gate      chan struct{}   // when set, Start waits for it to close
	entered   chan struct{}   // closed when a gated Start is running
	leave     map[string]bool // resources Stop fails to release
	stopErr   error           // what Stop reports after releasing
	starts    int
	stops     int
	requests  []StartRequest
	mode      string
	onSetMode func()
}

func newFakeHost() *fakeHost {
	return &fakeHost{state: HostState{Grant: GrantGranted, VPNInterface: session.ResourceOff,
		ForegroundService: session.ResourceOff, Core: session.ResourceOff}}
}

func (h *fakeHost) Validate(_ context.Context, r StartRequest) error {
	if _, err := os.Stat(r.ConfigPath); err != nil {
		return err
	}
	return nil
}

func (h *fakeHost) Start(_ context.Context, r StartRequest) error {
	h.mu.Lock()
	h.starts++
	h.requests = append(h.requests, r)
	gate, entered := h.gate, h.entered
	h.gate, h.entered = nil, nil // a gate holds one start
	var fail error
	if len(h.failStart) > 0 {
		fail, h.failStart = h.failStart[0], h.failStart[1:]
	}
	h.mu.Unlock()
	if gate != nil {
		close(entered)
		<-gate
	}
	if fail != nil {
		return fail
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state = HostState{Grant: GrantGranted, DeploymentID: r.DeploymentID, VPNInterface: session.ResourceOn,
		ForegroundService: session.ResourceOn, Core: session.ResourceOn}
	return nil
}

func (h *fakeHost) Stop(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stops++
	set := func(name string, field *string) {
		if !h.leave[name] {
			*field = session.ResourceOff
		}
	}
	set("vpnInterface", &h.state.VPNInterface)
	set("foregroundService", &h.state.ForegroundService)
	set("coreResource", &h.state.Core)
	if h.state.Core == session.ResourceOff {
		h.state.DeploymentID = ""
	}
	return h.stopErr
}

func (h *fakeHost) Observe(context.Context) (HostState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state, nil
}

func (h *fakeHost) counts() (starts, stops int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.starts, h.stops
}

func (h *fakeHost) allOff() bool {
	st, _ := h.Observe(context.Background())
	return len(st.running()) == 0
}

// fakeController is the stock controller behind the private socket.
type fakeController struct {
	mu         sync.Mutex
	selections map[string]string
	selects    int
	sockets    []string
}

func (c *fakeController) VerifyInbounds(context.Context, session.Deployment) error { return nil }

func (c *fakeController) Groups(context.Context) (map[string]session.ObservedGroup, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.selections["Main"]
	if now == "" {
		now = "a"
	}
	return map[string]session.ObservedGroup{"Main": {Type: "Selector", Now: now, All: []string{"a", "b"}}}, nil
}

func (c *fakeController) Unpin(context.Context, string) error { return nil }

func (c *fakeController) Providers(context.Context, string) (map[string]shared.ProviderStatus, error) {
	return map[string]shared.ProviderStatus{}, nil
}

func (c *fakeController) UpdateProvider(context.Context, string, string) error { return nil }

func (c *fakeController) Rules(context.Context) ([]session.RuleInfo, error) { return nil, nil }

func (c *fakeController) DNSQuery(context.Context, string, string) (session.DNSResult, error) {
	return session.DNSResult{}, nil
}

func (c *fakeController) Select(_ context.Context, group, member string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.selects++
	c.selections[group] = member
	return nil
}

func (c *fakeController) ProxyGroups(context.Context) ([]session.ProxyGroup, error) {
	return []session.ProxyGroup{{Name: "Main", Type: "Selector", Current: "a", Options: []string{"a", "b"}}}, nil
}

func (c *fakeController) Delay(context.Context, string, string, time.Duration) (int, error) {
	return 42, nil
}

func (c *fakeController) Connections(context.Context) (session.ConnectionsSnapshot, error) {
	return session.ConnectionsSnapshot{Connections: []session.ConnectionInfo{}}, nil
}

func (c *fakeController) CloseConnection(context.Context, string) error {
	return nil
}

func (c *fakeController) CloseAllConnections(context.Context) error {
	return nil
}

func (c *fakeHost) SetMode(_ context.Context, _ string, mode string) error {
	c.mu.Lock()
	c.mode = mode
	hook := c.onSetMode
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

func (c *fakeController) Memory(context.Context) (session.Counter, error) { return 0, nil }

func (c *fakeController) TrafficSample(context.Context) (session.TrafficSnapshot, error) {
	return session.TrafficSnapshot{}, nil
}

func testCandidate(t *testing.T) session.Candidate {
	t.Helper()
	cfg := catalog.Config{
		"mixed-port": 17890, "external-controller": "0.0.0.0:9090", "x-mimox-note": "private",
		"proxies": []any{
			catalog.Config{"name": "a", "type": "socks5", "server": "192.0.2.1", "port": 1080},
			catalog.Config{"name": "b", "type": "socks5", "server": "192.0.2.2", "port": 1080},
		},
		"proxy-groups": []any{catalog.Config{"name": "Main", "type": "select", "proxies": []any{"a", "b"}}},
	}
	plan, err := compiler.ExtractPlan(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound,
		Selections: map[string]session.SelectionIntent{"Main": {Member: "b"}}}
}

// shortDir keeps controller socket paths within sun_path, as on a device.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ah")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestLongDataDirectoryIsRefused(t *testing.T) {
	if _, err := New(filepath.Join(shortDir(t), strings.Repeat("d", 100)), newFakeHost()); err == nil {
		t.Fatal("a controller socket beyond sun_path was accepted")
	}
}

func testAdapter(t *testing.T, host *fakeHost) (*Adapter, *fakeController) {
	t.Helper()
	a, err := New(shortDir(t), host)
	if err != nil {
		t.Fatal(err)
	}
	ctl := &fakeController{selections: map[string]string{"Main": "a"}}
	a.controller = func(socket, _ string) Controller {
		ctl.mu.Lock()
		ctl.sockets = append(ctl.sockets, socket)
		ctl.mu.Unlock()
		return ctl
	}
	return a, ctl
}

type harness struct {
	t     *testing.T
	host  *fakeHost
	a     *Adapter
	ctl   *fakeController
	coord *session.Coordinator
	seq   int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return reopenHarness(t, newFakeHost(), session.State{})
}

func reopenHarness(t *testing.T, host *fakeHost, saved session.State) *harness {
	t.Helper()
	store := statefile.New(filepath.Join(t.TempDir(), "state.json"))
	if err := store.Save(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	a, ctl := testAdapter(t, host)
	candidate := testCandidate(t)
	coord, err := session.Open(t.Context(), store, a,
		func(context.Context) (int64, error) { return 1, nil },
		func(context.Context, int64) (session.Candidate, error) { return candidate, nil }, nopPersister{}, a.Capture(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.SetReconciler(coord.Reconcile)
	t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })
	return &harness{t: t, host: host, a: a, ctl: ctl, coord: coord}
}

func (h *harness) submit(command string, payload session.Payload) session.Receipt {
	h.t.Helper()
	return h.wait(h.send(command, payload))
}

func (h *harness) send(command string, payload session.Payload) string {
	h.t.Helper()
	snap := h.inspect()
	h.seq++
	req := session.Request{ClientID: "test", RequestID: fmt.Sprint(h.seq), CatalogEpoch: 1,
		ExpectedGeneration: snap.Generation, Command: command, Payload: payload}
	if _, err := h.coord.Submit(h.t.Context(), req); err != nil {
		h.t.Fatalf("submit %s: %v", command, err)
	}
	return req.RequestID
}

func (h *harness) wait(id string) session.Receipt {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, err := h.coord.Result(h.t.Context(), "test", id, 1)
		if err != nil {
			h.t.Fatal(err)
		}
		if r.Status != session.Accepted {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("request %s did not finish", id)
	return session.Receipt{}
}

func (h *harness) inspect() session.Snapshot {
	h.t.Helper()
	snap, err := h.coord.Inspect(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return snap
}

var withVPN = func() *bool { v := true; return &v }()

func TestInterruptedAndroidSession(t *testing.T) {
	old := session.Deployment{ID: "previous"}
	for _, saved := range []session.State{
		{Status: session.Active, Active: &old},
		{Status: session.Degraded, Cleanup: []session.Deployment{old}},
	} {
		h := reopenHarness(t, newFakeHost(), saved)
		if s := h.inspect(); s.Status != session.Idle || s.Active != nil {
			t.Fatalf("reopen %s: %s %+v", saved.Status, s.Status, s.Fault)
		}
		if r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN}); r.Status != session.Succeeded {
			t.Fatal(receiptDetail(r))
		}
	}
}

func TestInterruptedAndroidSessionRequiresConfirmedStop(t *testing.T) {
	host := newFakeHost()
	host.state.Core = session.ResourceOn
	host.state.DeploymentID = "previous"
	host.leave = map[string]bool{"coreResource": true}
	h := reopenHarness(t, host, session.State{Status: session.Active, Active: &session.Deployment{ID: "previous"}})
	if s := h.inspect(); s.Status != session.Degraded {
		t.Fatalf("unreleased core: %s", s.Status)
	}
	host.mu.Lock()
	host.leave = nil
	host.mu.Unlock()
	if r := h.submit("stop", session.Payload{}); r.Status != session.Succeeded {
		t.Fatal(receiptDetail(r))
	}
}

func TestInterruptedAndroidXrayListener(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	old := session.Deployment{ID: "old", Bindings: map[string]any{"xray.1.port": l.Addr().(*net.TCPAddr).Port}}
	h := reopenHarness(t, newFakeHost(), session.State{Status: session.Active, Active: &old})
	if s := h.inspect(); s.Status != session.Degraded {
		t.Fatalf("occupied listener: %s", s.Status)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if r := h.submit("stop", session.Payload{}); r.Status != session.Succeeded {
		t.Fatal(receiptDetail(r))
	}
}

func TestStartSelectAndStopThroughTheSession(t *testing.T) {
	h := newHarness(t)
	r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	if r.Status != session.Succeeded || r.Active == nil {
		t.Fatalf("start = %s", receiptDetail(r))
	}
	snap := h.inspect()
	vpn, core := snap.Resources.Capture, snap.Resources.Core
	if snap.Status != session.Active || vpn.Observed != session.ResourceOn || vpn.Owner != session.OwnerMimoX ||
		vpn.Target != "vpn:"+snap.Active.ID || core.Observed != session.ResourceOn || snap.Active.Selections["Main"] != "b" {
		t.Fatalf("active snapshot = %+v", snap)
	}

	req := h.host.requests[0]
	config, err := os.ReadFile(req.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "external-controller") || strings.Contains(string(config), "x-mimox") ||
		strings.Contains(string(config), req.Secret) || len(req.Secret) != 64 ||
		filepath.Dir(req.ControllerSocket) != h.a.sockets || req.GrantEpoch != 0 {
		t.Fatalf("start request or rendered config is not private: %+v\n%s", req, config)
	}

	// The UI may be gone: a switch of node goes through the controller only.
	starts, stops := h.host.counts()
	if r := h.submit("select", session.Payload{Group: "Main", Member: "a"}); r.Status != session.Succeeded {
		t.Fatalf("select = %s", receiptDetail(r))
	}
	if s2, st2 := h.host.counts(); s2 != starts || st2 != stops {
		t.Fatalf("select reloaded the host: starts %d→%d, stops %d→%d", starts, s2, stops, st2)
	}
	if groups, err := h.a.ProxyGroups(t.Context(), snap.Active.ID); err != nil || groups[0].Name != "Main" {
		t.Fatalf("groups = %v, %v", groups, err)
	}
	if _, err := h.a.Delay(t.Context(), "stale", "a", "http://example.test", time.Second); !errors.Is(err, session.ErrDeploymentChanged) {
		t.Fatalf("stale delay = %v", err)
	}

	if r := h.submit("stop", session.Payload{}); r.Status != session.Succeeded {
		t.Fatalf("stop = %s", receiptDetail(r))
	}
	if snap := h.inspect(); snap.Status != session.Idle || !h.host.allOff() || snap.Resources.Capture.Observed != session.ResourceOff {
		t.Fatalf("after stop = %+v", snap)
	}
}

func TestSetModeIsLiveAndBoundToTheDeployment(t *testing.T) {
	h := newHarness(t)
	r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	if r.Status != session.Succeeded || r.Active == nil {
		t.Fatalf("start = %s", receiptDetail(r))
	}
	id := r.Active.ID
	starts, stops := h.host.counts()
	if err := h.a.SetMode(t.Context(), id, "global"); err != nil || h.host.mode != "global" {
		t.Fatalf("SetMode = %v, mode %q", err, h.host.mode)
	}
	if s2, st2 := h.host.counts(); s2 != starts || st2 != stops {
		t.Fatalf("SetMode reloaded the host: starts %d→%d, stops %d→%d", starts, s2, stops, st2)
	}
	if err := h.a.SetMode(t.Context(), "stale", "rule"); !errors.Is(err, session.ErrDeploymentChanged) {
		t.Fatalf("stale SetMode = %v", err)
	}
	// A stop that lands while the mode request is in flight wins.
	h.host.onSetMode = func() { h.submit("stop", session.Payload{}) }
	if err := h.a.SetMode(t.Context(), id, "direct"); !errors.Is(err, session.ErrDeploymentChanged) {
		t.Fatalf("SetMode raced by stop = %v, want ErrDeploymentChanged", err)
	}
}

func TestFailedSwitchRestoresThePreviousDeployment(t *testing.T) {
	h := newHarness(t)
	first := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	h.host.mu.Lock()
	h.host.failStart = []error{errors.New("core refused B")}
	h.host.mu.Unlock()
	r := h.submit("switch", session.Payload{ProfileID: 1})
	if r.Status != session.Failed || r.Failure == nil || r.Failure.Stage != "activate" {
		t.Fatalf("switch = %s", receiptDetail(r))
	}
	snap := h.inspect()
	if snap.Status != session.Active || snap.Active == nil || snap.Active.ID != first.Active.ID {
		t.Fatalf("A was not restored: %+v", snap)
	}
	if starts, _ := h.host.counts(); starts != 3 {
		t.Fatalf("starts = %d, want A, B, A", starts)
	}
}

func TestRevocationWinsOverALateStartAndIsReleasedInPlace(t *testing.T) {
	host := newFakeHost()
	a, _ := testAdapter(t, host)
	d, err := a.Prepare(t.Context(), testCandidate(t))
	if err != nil {
		t.Fatal(err)
	}
	gate, entered := make(chan struct{}), make(chan struct{})
	host.gate, host.entered = gate, entered
	done := make(chan error, 1)
	go func() {
		_, err := a.Activate(context.Background(), d)
		done <- err
	}()
	<-entered
	if err := a.OnRevoked(t.Context(), 1); err != nil {
		t.Fatalf("revocation release = %v", err)
	}
	close(gate) // the start now completes and brings the VPN up
	err = <-done
	if !errors.Is(err, ErrRevoked) || !host.allOff() || a.active() != nil {
		t.Fatalf("late start = %v, host off %v", err, host.allOff())
	}
	if _, stops := host.counts(); stops != 2 {
		t.Fatalf("stops = %d, want the revocation and the in-place release", stops)
	}
	fact, _ := a.Capture().Observe(t.Context(), nil, true)
	if fact.Reason == nil || fact.Reason.Code != "Revoked" || !strings.Contains(fact.Reason.Message, "after the revocation was released") {
		t.Fatalf("revoked fact = %+v", fact)
	}
	// Nothing starts again until the host reports a new grant.
	if _, err := a.Activate(t.Context(), d); !errors.Is(err, ErrRevoked) {
		t.Fatalf("start after revocation = %v", err)
	}
	if starts, _ := host.counts(); starts != 1 {
		t.Fatalf("a revoked start reached the host: %d", starts)
	}
	if err := a.OnGranted(2); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(t.Context(), d); err != nil || host.allOff() {
		t.Fatalf("start after a new grant = %v", err)
	}
	if req := host.requests[len(host.requests)-1]; req.GrantEpoch != 2 {
		t.Fatalf("grant epoch = %d", req.GrantEpoch)
	}
}

func TestRollbackNeverRestartsARevokedVPN(t *testing.T) {
	h := newHarness(t)
	h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	h.host.mu.Lock()
	h.host.gate, h.host.entered = make(chan struct{}), make(chan struct{})
	gate, entered := h.host.gate, h.host.entered
	h.host.mu.Unlock()
	// A→B: the revocation lands while B is starting. The rollback to A
	// must not bring the VPN back.
	id := h.send("switch", session.Payload{ProfileID: 1})
	<-entered
	if err := h.a.OnRevoked(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	close(gate)
	r := h.wait(id)
	if r.Status != session.Failed || r.RecoveryFailure == nil || !h.host.allOff() {
		t.Fatalf("switch during revocation = %s", receiptDetail(r))
	}
	if starts, _ := h.host.counts(); starts != 2 {
		t.Fatalf("rollback restarted the revoked VPN: %d starts", starts)
	}
	snap := h.inspect()
	if snap.Active != nil || snap.Resources.Core.Observed == session.ResourceOn {
		t.Fatalf("revoked session still active: %+v", snap)
	}
}

// Xray died while mihomo and the VPN stayed: the host reads the core back as
// unknown. The session says so, and connecting again repairs it.
func TestEngineLostDuringASessionIsReported(t *testing.T) {
	h := newHarness(t)
	h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	h.host.mu.Lock()
	h.host.state.Core = session.ResourceUnknown
	h.host.mu.Unlock()
	snap := h.inspect()
	if snap.Status != session.Degraded || snap.Fault == nil || snap.Active == nil ||
		snap.Resources.Core.Observed != session.ResourceUnknown || snap.Resources.Capture.Observed != session.ResourceOn {
		t.Fatalf("session after an engine exited = %+v", snap)
	}
	if r := h.submit("switch", session.Payload{ProfileID: 1}); r.Status != session.Succeeded {
		t.Fatalf("connecting again = %s", receiptDetail(r))
	}
	if snap := h.inspect(); snap.Status != session.Active || snap.Fault != nil {
		t.Fatalf("session after connecting again = %+v", snap)
	}
}

func TestPartialStopStaysDegradedUntilAllThreeStop(t *testing.T) {
	h := newHarness(t)
	h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	h.host.mu.Lock()
	h.host.leave = map[string]bool{"foregroundService": true}
	h.host.mu.Unlock()
	r := h.submit("stop", session.Payload{})
	if snap := h.inspect(); r.Status != session.Failed || snap.Status != session.Degraded ||
		!strings.Contains(r.Failure.Message, "foregroundService") {
		t.Fatalf("partial stop = %+v / %+v", r, snap)
	}
	h.host.mu.Lock()
	h.host.leave = nil
	h.host.mu.Unlock()
	if r := h.submit("stop", session.Payload{}); r.Status != session.Succeeded || h.inspect().Status != session.Idle {
		t.Fatalf("second stop = %s", receiptDetail(r))
	}
}

// The host stopped all three resources but reported a cleanup it could
// not finish (Kotlin's StopFailed for a network callback the system kept):
// the stop fails and the session stays Degraded with that reason until a
// stop goes through.
func TestAStopErrorIsReportedEvenWithEverythingOff(t *testing.T) {
	h := newHarness(t)
	h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	cleanup := errors.New("StopFailed: unregister network callback: binder busy")
	h.host.mu.Lock()
	h.host.stopErr = cleanup
	h.host.mu.Unlock()

	if err := h.a.Stop(t.Context()); !errors.Is(err, cleanup) {
		t.Fatalf("Adapter.Stop = %v, want the host's cleanup error", err)
	}
	if !h.host.allOff() || h.a.active() != nil {
		t.Fatal("the stopped deployment is still recorded as running")
	}
	r := h.submit("stop", session.Payload{})
	if snap := h.inspect(); r.Status != session.Failed || snap.Status != session.Degraded ||
		!strings.Contains(r.Failure.Message, "unregister network callback") {
		t.Fatalf("stop with a cleanup error = %s / %+v", receiptDetail(r), snap)
	}

	h.host.mu.Lock()
	h.host.stopErr = nil
	h.host.mu.Unlock()
	if r := h.submit("stop", session.Payload{}); r.Status != session.Succeeded || h.inspect().Status != session.Idle {
		t.Fatalf("stop once the host recovered = %s", receiptDetail(r))
	}
}

func TestPermissionDenialIsStructuredAndLeavesNothing(t *testing.T) {
	h := newHarness(t)
	h.host.failStart = []error{&HostError{Code: "PermissionDenied", Message: "the user declined VPN consent"}}
	r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	if r.Status != session.Failed || !strings.Contains(r.Failure.Message, "PermissionDenied") {
		t.Fatalf("denied start = %s", receiptDetail(r))
	}
	if snap := h.inspect(); snap.Status != session.Idle || !h.host.allOff() {
		t.Fatalf("after denial = %+v", snap)
	}
}

func TestActivateRefusesForeignOrTamperedArtifacts(t *testing.T) {
	host := newFakeHost()
	a, _ := testAdapter(t, host)
	d, err := a.Prepare(t.Context(), testCandidate(t))
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "mihomo.yaml")
	data, _ := os.ReadFile(d.ConfigPath)
	if err := os.WriteFile(outside, data, 0600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*session.Deployment){
		"config outside":    func(d *session.Deployment) { d.ConfigPath = outside },
		"foreign socket":    func(d *session.Deployment) { d.ControllerAddr = filepath.Join(t.TempDir(), "x.sock") },
		"traversal ID":      func(d *session.Deployment) { d.ID = "../" + d.ID[3:] },
		"xray not prepared": func(d *session.Deployment) { d.XrayPath, d.XraySHA256 = outside, "00" },
		"changed digest":    func(d *session.Deployment) { d.ConfigSHA256 = strings.Repeat("0", 64) },
	}
	for name, change := range cases {
		changed := d
		change(&changed)
		if _, err := a.Activate(t.Context(), changed); !errors.Is(err, ErrArtifact) {
			t.Errorf("%s: activate = %v", name, err)
		}
	}
	if err := os.WriteFile(d.ConfigPath, append(data, []byte("\nmode: direct\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(t.Context(), d); !errors.Is(err, ErrArtifact) {
		t.Errorf("tampered config: activate = %v", err)
	}
	if starts, _ := host.counts(); starts != 0 {
		t.Fatalf("rejected artifacts reached the host: %d starts", starts)
	}
}

type refusingHost struct{ *fakeHost }

func (refusingHost) SetMode(context.Context, string, string) error { return errors.New("refused") }
func (refusingHost) Validate(context.Context, StartRequest) error {
	return errors.New("core rejected the config")
}

func TestFailedValidationRemovesTheDeployment(t *testing.T) {
	a, _ := testAdapter(t, newFakeHost())
	a.bridge = refusingHost{newFakeHost()}
	if _, err := a.Prepare(t.Context(), testCandidate(t)); err == nil || !strings.Contains(err.Error(), "core rejected") {
		t.Fatalf("prepare = %v", err)
	}
	if entries, err := os.ReadDir(a.deployments); err != nil || len(entries) != 0 {
		t.Fatalf("failed preparation left %v, %v", entries, err)
	}
}

type validatingHost struct {
	*fakeHost
	err error
}

func (h validatingHost) Validate(context.Context, StartRequest) error { return h.err }

// The linked core's rejection comes back as the desktop's does: a
// structured check error, credentials taken out, the host error still
// reachable — and only sanitized — through errors.As.
func TestValidateFailureIsASanitizedEngineCheckError(t *testing.T) {
	for _, c := range []struct{ message, engine, category, secret string }{
		{"proxy 1: trojan: password: tr0jan-secret, sni: a.example", "mihomo", "proxy[1]", "tr0jan-secret"},
		{`parse proxy provider P error: Get "https://sub.example.com/s?token=9f8e7d6c": EOF`, "mihomo", "rejected", "9f8e7d6c"},
		{"xray: infra/conf: id 1b671a64-40d5-491e-99b0-da01ff1f3341 invalid", "Xray", "rejected", "1b671a64-40d5-491e-99b0-da01ff1f3341"},
	} {
		a, _ := testAdapter(t, newFakeHost())
		a.bridge = validatingHost{newFakeHost(), &HostError{Code: "ValidateFailed", Message: c.message}}
		_, err := a.Prepare(t.Context(), testCandidate(t))
		var check *session.EngineCheckError
		var host *HostError
		if !errors.As(err, &check) || !errors.As(err, &host) {
			t.Fatalf("prepare = %v", err)
		}
		if check.Engine != c.engine || check.Stage != "validate" || check.Category != c.category || check.EngineVersion == "" ||
			strings.Contains(err.Error(), c.secret) || strings.Contains(host.Message, c.secret) {
			t.Errorf("%q: %+v / %q", c.message, check, host.Message)
		}
	}
	a, _ := testAdapter(t, newFakeHost())
	a.bridge = validatingHost{newFakeHost(), &HostError{Code: "HostFailed", Message: "binder died"}}
	if _, err := a.Prepare(t.Context(), testCandidate(t)); errors.As(err, new(*session.EngineCheckError)) || !strings.Contains(err.Error(), "binder died") {
		t.Errorf("a host failure was taken for an engine verdict: %v", err)
	}
}

// Check has the core validate what a candidate renders to and keeps
// nothing, whether the core accepts it or not.
func TestCheckKeepsNothing(t *testing.T) {
	for _, refusal := range []error{nil, &HostError{Code: "ValidateFailed", Message: "proxy group[0]: G: 'X' not found"}} {
		a, _ := testAdapter(t, newFakeHost())
		a.bridge = validatingHost{newFakeHost(), refusal}
		err := a.Check(t.Context(), testCandidate(t))
		if (refusal == nil) != (err == nil) || refusal != nil && !errors.As(err, new(*session.EngineCheckError)) {
			t.Fatalf("check = %v", err)
		}
		if entries, err := os.ReadDir(a.deployments); err != nil || len(entries) != 0 {
			t.Fatalf("check left %v, %v", entries, err)
		}
		if gens, _ := filepath.Glob(filepath.Join(a.home, "providers", "*", "*")); len(gens) != 0 {
			t.Fatalf("check left provider generations %v", gens)
		}
	}
}

// T18: a plan whose providers could not load within 180s is refused
// before anything is written or started.
func TestPrepareRefusesAProviderBudgetOver180s(t *testing.T) {
	a, _ := testAdapter(t, newFakeHost())
	c := testCandidate(t)
	c.Identity.Providers = map[string]session.ProviderMeta{}
	for i := range 1000 {
		key := session.ProviderKey("rule", strconv.Itoa(i))
		c.Identity.Providers[key] = session.ProviderMeta{Kind: "rule", Name: strconv.Itoa(i), VehicleType: "inline"}
	}
	if _, err := a.Prepare(t.Context(), c); err == nil || !strings.Contains(err.Error(), "ProviderBudgetExceeded") {
		t.Fatalf("prepare = %v", err)
	}
	if entries, err := os.ReadDir(a.deployments); err != nil || len(entries) != 0 {
		t.Fatalf("a refused plan left %v, %v", entries, err)
	}
}

func TestOnRevokedActivelyConvergesRunningSessionWithoutInspect(t *testing.T) {
	h := newHarness(t)
	if r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN}); r.Status != session.Succeeded {
		t.Fatalf("start = %s", receiptDetail(r))
	}
	before := h.inspect()
	if before.Status != session.Active || before.Active == nil {
		t.Fatalf("before revoke = %+v", before)
	}
	cursor := session.Cursor{InstanceID: before.InstanceID, EventSeq: before.EventSeq}

	// Revoke while active: must actively release and push convergence without
	// waiting for a client Inspect call.
	if err := h.a.OnRevoked(t.Context(), 1); err != nil {
		t.Fatalf("OnRevoked = %v", err)
	}
	if !h.host.allOff() {
		t.Fatal("host resources were not released on revoke")
	}
	if active := h.coord.ActiveDeployment(); active != nil {
		t.Fatalf("session still reports an active deployment before Inspect: %+v", active)
	}
	events, err := h.coord.Watch(t.Context(), cursor)
	if err != nil {
		t.Fatalf("watch after revoke = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("watch events = %d (%+v), want 1 atomic convergence event", len(events), events)
	}
	ev := events[0]
	if ev.Status != session.Degraded || ev.Active != nil ||
		ev.Resources.Core.Observed != session.ResourceOff ||
		ev.Resources.Capture.Reason == nil || ev.Resources.Capture.Reason.Code != "Revoked" ||
		ev.Fault == nil || ev.Fault.Code != "Revoked" {
		t.Fatalf("pushed revoke event = %+v", ev)
	}

	// Subsequent select is rejected immediately; after a new grant, start succeeds.
	h.seq++
	_, err = h.coord.Submit(t.Context(), session.Request{
		ClientID: "test", RequestID: fmt.Sprint(h.seq), CatalogEpoch: 1,
		ExpectedGeneration: ev.Generation, Command: "select",
		Payload: session.Payload{Group: "Main", Member: "a"},
	})
	var proto *session.ProtocolError
	if !errors.As(err, &proto) || proto.Code != "InvalidState" {
		t.Fatalf("select after active revoke = %v, want InvalidState", err)
	}

	if err := h.a.OnGranted(2); err != nil {
		t.Fatal(err)
	}
	if r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN}); r.Status != session.Succeeded {
		t.Fatalf("reconnect after grant = %s", receiptDetail(r))
	}
	if snap := h.inspect(); snap.Status != session.Active || snap.Fault != nil {
		t.Fatalf("after reconnect = %+v", snap)
	}
}

func TestOnRevokedPartialStopPublishesDegradedWithReason(t *testing.T) {
	h := newHarness(t)
	if r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN}); r.Status != session.Succeeded {
		t.Fatalf("start = %s", receiptDetail(r))
	}
	before := h.inspect()
	cursor := session.Cursor{InstanceID: before.InstanceID, EventSeq: before.EventSeq}

	h.host.mu.Lock()
	h.host.leave = map[string]bool{"foregroundService": true}
	h.host.mu.Unlock()

	if err := h.a.OnRevoked(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "foregroundService") {
		t.Fatalf("OnRevoked partial stop err = %v", err)
	}
	events, err := h.coord.Watch(t.Context(), cursor)
	if err != nil || len(events) != 1 {
		t.Fatalf("watch after partial revoke = %+v, %v", events, err)
	}
	ev := events[0]
	if ev.Status != session.Degraded || ev.Fault == nil || ev.Fault.Code != "Revoked" ||
		!strings.Contains(ev.Fault.Message, "foregroundService") {
		t.Fatalf("partial revoke event = %+v", ev)
	}
}

func TestOnRevokedConcurrentWithInspectAndWatchIsRaceFree(t *testing.T) {
	h := newHarness(t)
	if r := h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN}); r.Status != session.Succeeded {
		t.Fatalf("start = %s", receiptDetail(r))
	}
	before := h.inspect()
	cursor := session.Cursor{InstanceID: before.InstanceID, EventSeq: before.EventSeq}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		_ = h.a.OnRevoked(t.Context(), 1)
	}()
	go func() {
		defer wg.Done()
		for range 10 {
			_, _ = h.coord.Inspect(t.Context())
		}
	}()
	go func() {
		defer wg.Done()
		for range 10 {
			_, _ = h.coord.Watch(t.Context(), cursor)
		}
	}()
	wg.Wait()

	snap := h.inspect()
	if snap.Status != session.Degraded || snap.Active != nil || snap.Fault == nil || snap.Fault.Code != "Revoked" {
		t.Fatalf("final snapshot after concurrent revoke = %+v", snap)
	}
}

func TestAdapterUnixControllerConnectionsAndTraffic(t *testing.T) {
	dir := shortDir(t)
	host := newFakeHost()
	a, err := New(dir, host)
	if err != nil {
		t.Fatal(err)
	}
	// Prepare a deployment using the real default UnixController factory.
	d, err := a.Prepare(t.Context(), testCandidate(t))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", d.ControllerAddr)
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	proxy, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", d.MixedPort))
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	var closedID string
	var closedAll bool
	mux := http.NewServeMux()
	mux.HandleFunc("/proxies/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"proxies": map[string]any{
				"Main": map[string]any{"type": "Selector", "now": "b", "all": []string{"a", "b"}},
			},
		})
	})
	mux.HandleFunc("/connections", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+d.ControllerSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			closedAll = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uploadTotal":   77,
			"downloadTotal": 88,
			"connections": []map[string]any{
				{"id": "u-1", "metadata": map[string]any{"host": "android.example"}, "upload": 7, "download": 8, "chains": []string{"Main"}, "rule": "MATCH"},
			},
		})
	})
	mux.HandleFunc("/connections/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+d.ControllerSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		closedID = strings.TrimPrefix(r.URL.Path, "/connections/")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+d.ControllerSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule", "mixed-port": d.MixedPort})
	})
	mux.HandleFunc("/traffic", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+d.ControllerSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("{\"up\":12,\"down\":34}\n"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	if _, err := a.Activate(t.Context(), d); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	conns, err := a.Connections(t.Context(), d.ID)
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	if conns.DeploymentID != d.ID || conns.UploadTotal != 77 || conns.DownloadTotal != 88 || len(conns.Connections) != 1 || conns.Connections[0].Host != "android.example" {
		t.Fatalf("unexpected android connections: %+v", conns)
	}
	if err := a.CloseConnection(t.Context(), d.ID, "u-1"); err != nil || closedID != "u-1" {
		t.Fatalf("CloseConnection: err=%v id=%q", err, closedID)
	}
	if err := a.CloseAllConnections(t.Context(), d.ID); err != nil || !closedAll {
		t.Fatalf("CloseAllConnections: err=%v closedAll=%v", err, closedAll)
	}
	if err := a.SetMode(t.Context(), d.ID, "global"); err != nil || host.mode != "global" {
		t.Fatalf("SetMode: err=%v mode=%q", err, host.mode)
	}
	tr, err := a.Traffic(t.Context(), d.ID)
	if err != nil || tr.DeploymentID != d.ID || tr.Up != 12 || tr.Down != 34 {
		t.Fatalf("Traffic: %+v, %v", tr, err)
	}
}

// The Kotlin gate names every epoch; the adapter adopts it, issues starts
// under it, and drops callbacks older than the last one it saw.
func TestGrantEpochsComeFromTheHostAndStaleCallbacksAreRefused(t *testing.T) {
	host := newFakeHost()
	a, _ := testAdapter(t, host)
	a.SetEpoch(7)
	d, err := a.Prepare(t.Context(), testCandidate(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if req := host.requests[len(host.requests)-1]; req.GrantEpoch != 7 {
		t.Fatalf("start epoch = %d, want the host's 7", req.GrantEpoch)
	}
	if err := a.OnRevoked(t.Context(), 8); err != nil || !host.allOff() {
		t.Fatalf("revoke = %v", err)
	}
	if err := a.OnGranted(9); err != nil {
		t.Fatal(err)
	}
	// A revocation reported late, after the grant that superseded it.
	if err := a.OnRevoked(t.Context(), 8); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("late revoke = %v, want ErrStaleEpoch", err)
	}
	if err := a.OnGranted(3); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("stale grant = %v", err)
	}
	if _, err := a.Activate(t.Context(), d); err != nil {
		t.Fatalf("start after the grant = %v", err)
	}
	if req := host.requests[len(host.requests)-1]; req.GrantEpoch != 9 {
		t.Fatalf("start epoch = %d, want 9", req.GrantEpoch)
	}
}

// A grant queued before a revocation reaches Go in either order; Go ends
// revoked both times and admits no start.
func TestAGrantDeliveredAfterANewerRevocationIsDropped(t *testing.T) {
	for _, grantFirst := range []bool{true, false} {
		host := newFakeHost()
		a, _ := testAdapter(t, host)
		d, err := a.Prepare(t.Context(), testCandidate(t))
		if err != nil {
			t.Fatal(err)
		}
		if grantFirst {
			if err := a.OnGranted(1); err != nil {
				t.Fatal(err)
			}
			if err := a.OnRevoked(t.Context(), 2); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := a.OnRevoked(t.Context(), 2); err != nil {
				t.Fatal(err)
			}
			if err := a.OnGranted(1); !errors.Is(err, ErrStaleEpoch) {
				t.Fatalf("late grant = %v, want ErrStaleEpoch", err)
			}
		}
		if _, err := a.Activate(t.Context(), d); !errors.Is(err, ErrRevoked) {
			t.Fatalf("grant first %v: start = %v, want ErrRevoked", grantFirst, err)
		}
	}
}

// receiptDetail prints a receipt with its faults spelled out, not as
// pointers, so a failure shows its stage, code and message.
func receiptDetail(r session.Receipt) string {
	detail := fmt.Sprintf("%+v", r)
	if f := r.Failure; f != nil {
		detail += fmt.Sprintf("; failure: stage=%s code=%s message=%s", f.Stage, f.Code, f.Message)
	}
	if f := r.RecoveryFailure; f != nil {
		detail += fmt.Sprintf("; recoveryFailure: stage=%s code=%s message=%s", f.Stage, f.Code, f.Message)
	}
	return detail
}

var _ session.CoupledCaptureAdapter = (*Capture)(nil)

// The VPN and the core are one host stack: turning the VPN off alone is
// refused and leaves the running session untouched.
func TestVPNCannotBeTurnedOffApartFromTheCore(t *testing.T) {
	h := newHarness(t)
	h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
	before := h.inspect()
	_, stopsBefore := h.host.counts()
	off := false
	_, err := h.coord.Submit(t.Context(), session.Request{ClientID: "test", RequestID: "off", CatalogEpoch: 1,
		ExpectedGeneration: before.Generation, Command: "setSystemProxy", Payload: session.Payload{Capture: &off}})
	var protocol *session.ProtocolError
	if !errors.As(err, &protocol) || protocol.Code != "UnsupportedOperation" {
		t.Fatalf("turning the VPN off alone = %v", err)
	}
	after := h.inspect()
	if _, stops := h.host.counts(); stops != stopsBefore || after.Status != session.Active || after.Generation != before.Generation ||
		after.Resources.Core.Observed != session.ResourceOn {
		t.Fatalf("refused turn-off changed the host or session: %+v", after)
	}
}

// A repair that releases the VPN takes the core with it: the session ends
// Idle when all three stopped and Degraded when any is left.
func TestRepairThatStopsTheHostIsNeverReportedActive(t *testing.T) {
	for name, leave := range map[string]string{"all stop": "", "VPN left": "vpnInterface", "service left": "foregroundService"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.submit("start", session.Payload{ProfileID: 1, Capture: withVPN})
			if leave != "" {
				h.host.mu.Lock()
				h.host.leave = map[string]bool{leave: true}
				h.host.mu.Unlock()
			}
			h.submit("repairSystemProxy", session.Payload{Action: "restoreOriginal"})
			snap := h.inspect()
			want := session.Idle
			if leave != "" {
				want = session.Degraded
			}
			if snap.Status != want || snap.Active != nil || snap.Resources.Core.Observed != session.ResourceOff {
				t.Fatalf("after repair: %s active=%v core=%s, want %s", snap.Status, snap.Active, snap.Resources.Core.Observed, want)
			}
		})
	}
}

type testProbeHost struct {
	*fakeHost
	request string
	sent    []string
}

func (h *testProbeHost) Probe(input, output, xray string, socks shared.SOCKSEndpoint) error {
	h.request = input
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	var req struct {
		Method  string
		Target  string
		Proxies []catalog.Config
	}
	if err = json.Unmarshal(data, &req); err != nil {
		return err
	}
	var names []string
	for _, p := range req.Proxies {
		names = append(names, p["name"].(string))
	}
	h.sent = append(h.sent, req.Method+" "+req.Target+": "+strings.Join(names, " "))
	if xray != "" || socks.Port != 0 {
		return errors.New("bad request")
	}
	return os.WriteFile(output, []byte(`{"delays":{"`+req.Target+`":35},"country":"JP","city":"Tokyo","lat":35.6,"lon":139.7}`), 0600)
}
func TestStandaloneProbeSendsTheNodeAndItsFronts(t *testing.T) {
	h := &testProbeHost{fakeHost: newFakeHost()}
	a, err := New(shortDir(t), h)
	if err != nil {
		t.Fatal(err)
	}
	result := compiler.Result{Nodes: []string{"A", "B", "C"}, Config: catalog.Config{"proxies": []any{catalog.Config{"name": "A"}, catalog.Config{"name": "B", "dialer-proxy": "front"}, catalog.Config{"name": "front"}, catalog.Config{"name": "C", "dialer-proxy": "gone"}}}}
	ms, err := a.OfflineDelay(t.Context(), result, "A", "https://example.invalid", 5000)
	if err != nil || ms != 35 || !h.allOff() {
		t.Fatal(ms, err)
	}
	if _, err = os.Stat(h.request); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("probe files retained")
	}
	// C has no front to go through: it is not tested without one.
	for _, name := range []string{"C", "front", "missing"} {
		if _, err = a.OfflineDelay(t.Context(), result, name, "https://example.invalid", 5000); err == nil {
			t.Fatal(name)
		}
	}
	loc, err := a.ProbeExit(t.Context(), result, "B", 5000)
	if err != nil || loc != (session.ExitLocation{Country: "JP", City: "Tokyo", Lat: 35.6, Lon: 139.7}) {
		t.Fatalf("a node behind a front proxy: %+v, %v", loc, err)
	}
	if want := []string{"delay A: A", "exit B: B front"}; !slices.Equal(h.sent, want) {
		t.Fatalf("sent %q", h.sent)
	}
}

// xrayProbeHost keeps what it was asked to start.
type xrayProbeHost struct {
	*fakeHost
	dir             string
	socks           shared.SOCKSEndpoint
	request, config []byte
	fail            error
}

func (h *xrayProbeHost) Probe(input, output, xray string, socks shared.SOCKSEndpoint) (err error) {
	h.dir, h.socks = filepath.Dir(input), socks
	if h.request, err = os.ReadFile(input); err != nil {
		return err
	}
	if h.config, err = os.ReadFile(xray); err != nil {
		return err
	}
	if h.fail != nil {
		return h.fail
	}
	return os.WriteFile(output, []byte(`{"delays":{"X":42}}`), 0600)
}

// A node Xray runs is tested through a sidecar of its own: the host gets its
// config and where it listens with which account, and no file outlives the test.
func TestStandaloneProbeStartsXray(t *testing.T) {
	plan, err := compiler.ExtractPlan(catalog.Config{
		"mixed-port": 7890,
		"proxies": []any{catalog.Config{"name": "X", "type": "socks5", "server": "127.0.0.1",
			"port": 20000, "username": "u", "password": "p"}},
		"x-mimox-xray": catalog.Config{
			"inbounds": []any{catalog.Config{"tag": "in-1", "listen": "127.0.0.1", "port": 20000, "protocol": "socks",
				"settings": catalog.Config{"auth": "password", "accounts": []any{catalog.Config{"user": "u", "pass": "p"}}}}},
			"outbounds": []any{catalog.Config{"protocol": "vless", "tag": "out-1"}},
		},
	}, []compiler.PlanNode{{ID: 1, Name: "X"}})
	if err != nil {
		t.Fatal(err)
	}
	result := compiler.Result{
		Nodes: []string{"X"}, NodeIDByName: map[string]int64{"X": 1}, XrayRunIDs: []int64{1},
		Config: catalog.Config{"proxies": []any{catalog.Config{"name": "X"}}},
		PlanID: &plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound,
	}
	for _, fail := range []error{nil, errors.New("Xray did not start")} {
		h := &xrayProbeHost{fakeHost: newFakeHost(), fail: fail}
		a, err := New(shortDir(t), h)
		if err != nil {
			t.Fatal(err)
		}
		ms, err := a.OfflineDelay(t.Context(), result, "X", "https://example.invalid", 5000)
		if !errors.Is(err, fail) || fail == nil && ms != 42 {
			t.Fatalf("%d, %v; want %v", ms, err, fail)
		}
		var sent struct {
			Proxies []struct {
				Type, Server, Username, Password string
				Port                             int
			}
		}
		var xray struct {
			Inbounds []struct {
				Port     int
				Settings struct {
					Accounts []struct{ User, Pass string }
				}
			}
			Outbounds []struct{ Protocol string }
		}
		if err = errors.Join(json.Unmarshal(h.request, &sent), json.Unmarshal(h.config, &xray)); err != nil {
			t.Fatal(err)
		}
		if len(sent.Proxies) != 1 || len(xray.Inbounds) != 1 || len(xray.Outbounds) != 1 || xray.Outbounds[0].Protocol != "vless" {
			t.Fatalf("sent %s, Xray %s", h.request, h.config)
		}
		// Port and account are of this run, the same on both sides.
		p, in := sent.Proxies[0], xray.Inbounds[0]
		if p.Type != "socks5" || p.Server != "127.0.0.1" || h.socks != (shared.SOCKSEndpoint{Port: p.Port, User: p.Username, Password: p.Password}) || in.Port != p.Port || p.Port == 0 ||
			len(in.Settings.Accounts) != 1 || in.Settings.Accounts[0].User != p.Username || in.Settings.Accounts[0].Pass != p.Password {
			t.Fatalf("%+v, sent %s, Xray %s", h.socks, h.request, h.config)
		}
		if _, err = os.Stat(h.dir); !errors.Is(err, os.ErrNotExist) || !h.allOff() {
			t.Fatal("the test left files or a session")
		}
	}
}

func TestPrepareNeverAutoWritesGlobalSelection(t *testing.T) {
	a, _ := testAdapter(t, newFakeHost())
	cand := testCandidate(t)
	d, err := a.Prepare(t.Context(), cand)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if _, hasGlobal := d.Selections["GLOBAL"]; hasGlobal {
		t.Fatalf("androidhost.Prepare must never auto-write GLOBAL selection: %+v", d.Selections)
	}
}

// nopPersister accepts every selection write without a catalog.
type nopPersister struct{}

func (nopPersister) Member(session.Deployment, string, string, []string) (json.RawMessage, bool, error) {
	return json.RawMessage(`{}`), false, nil
}
func (nopPersister) Write(context.Context, int64, string, session.Counter, json.RawMessage, bool) error {
	return nil
}
