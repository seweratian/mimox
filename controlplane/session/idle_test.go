package session

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fakePrivilegedAdapter) hold(fact *ResourceFact, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held, f.releaseErr = fact, err
}

func status(t *testing.T, c *Coordinator) Snapshot {
	t.Helper()
	s, err := c.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func repairRequest(key string, generation Counter) Request {
	return Request{ClientID: "u", RequestID: key, ExpectedGeneration: generation, Command: "repairSystemProxy",
		Payload: Payload{Action: "restoreOriginal"}}
}

// With no deployment, repairSystemProxy releases privileged capture too and
// reports Idle only once it is proven released.
func TestRepairWithoutDeploymentReleasesPrivilegedBeforeIdle(t *testing.T) {
	for name, held := range map[string]struct {
		fact ResourceFact
		err  error
	}{
		"release fails": {ResourceFact{Observed: ResourceOn, Owner: OwnerMimoX, Target: "tun:A"}, errors.New("pipe closed")},
		"still owned":   {ResourceFact{Observed: ResourceOn, Owner: OwnerMimoX, Target: "tun:A"}, nil},
		"unknown": {ResourceFact{Observed: ResourceUnknown, Owner: OwnerUnknown,
			Reason: &ResourceReason{Code: "ObserveFailed", Stage: privilegedStage, Message: "service did not answer"}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var epoch atomic.Int64
			priv := newFakePrivilegedAdapter()
			priv.fact = held.fact
			priv.hold(&held.fact, held.err)
			c := openWithPrivileged(t, &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), priv, &epoch)
			if s := status(t, c); s.Status != Degraded {
				t.Fatalf("startup with privileged capture held: %s", s.Status)
			}

			got := execute(t, c, repairRequest("still", status(t, c).Generation))
			s := status(t, c)
			if s.Status != Degraded || got.Failure == nil || got.Resources.Privileged == nil ||
				got.Resources.Privileged.Observed == ResourceOff {
				t.Fatalf("repair with privileged capture held = %s, %+v", s.Status, got)
			}

			priv.hold(nil, nil)
			got = execute(t, c, repairRequest("released", status(t, c).Generation))
			if s := status(t, c); s.Status != Idle || got.Status != Succeeded || got.Resources.Privileged.Observed != ResourceOff {
				t.Fatalf("repair after privileged release = %s, %+v", s.Status, got)
			}
		})
	}
}

// With no deployment, set_privileged(off) reports Idle only if the system
// proxy and the core are released as well.
func TestSetPrivilegedOffWithoutDeploymentKeepsHeldResourcesDegraded(t *testing.T) {
	var epoch atomic.Int64
	capture := newFakeCaptureAdapter()
	capture.releaseErr = errors.New("registry write refused")
	capture.fact = ResourceFact{Observed: ResourceOn, Owner: OwnerMimoX, Target: "127.0.0.1:11001"}
	c := openWithPrivileged(t, &memoryJournal{}, &fakeEngine{}, capture, newFakePrivilegedAdapter(), &epoch)
	t.Cleanup(func() { // let shutdown release it
		capture.mu.Lock()
		capture.releaseErr = nil
		capture.mu.Unlock()
	})
	off := Request{ClientID: "u", RequestID: "off", ExpectedGeneration: status(t, c).Generation, Command: "set_privileged",
		Payload: Payload{Privileged: &PrivilegedIntent{Mode: PrivilegedOff}}}
	got := execute(t, c, off)
	if s := status(t, c); s.Status != Degraded || got.Failure == nil || s.Resources.SystemProxy.Owner != OwnerMixed {
		t.Fatalf("set_privileged(off) with the system proxy held = %s, %+v", s.Status, got)
	}
}

func TestIdleInvariantNamesTheHeldResource(t *testing.T) {
	released := Resources{Core: coreOff(), SystemProxy: ResourceFact{Observed: ResourceOff, Owner: OwnerNone}}
	for name, tc := range map[string]struct {
		edit func(*Resources)
		want string
	}{
		"all released":        {func(*Resources) {}, Idle},
		"external proxy":      {func(r *Resources) { r.SystemProxy = ResourceFact{Observed: ResourceOn, Owner: OwnerExternal} }, Idle},
		"proxy unavailable":   {func(r *Resources) { r.SystemProxy = unavailableFact(false) }, Idle},
		"privileged off":      {func(r *Resources) { r.Privileged = &ResourceFact{Observed: ResourceOff, Owner: OwnerNone} }, Idle},
		"core on":             {func(r *Resources) { r.Core = coreOn() }, Degraded},
		"core unknown":        {func(r *Resources) { r.Core = coreUnknown("stop", errors.New("observe failed")) }, Degraded},
		"proxy owned":         {func(r *Resources) { r.SystemProxy = ResourceFact{Observed: ResourceOn, Owner: OwnerMimoX} }, Degraded},
		"proxy stopping":      {func(r *Resources) { r.SystemProxy = ResourceFact{Observed: ResourceStopping, Owner: OwnerMimoX} }, Degraded},
		"proxy unknown":       {func(r *Resources) { r.SystemProxy = ResourceFact{Observed: ResourceUnknown, Owner: OwnerUnknown} }, Degraded},
		"privileged starting": {func(r *Resources) { r.Privileged = &ResourceFact{Observed: ResourceStarting, Owner: OwnerMimoX} }, Degraded},
	} {
		t.Run(name, func(t *testing.T) {
			res := outcome{status: Idle, resources: cloneResources(released)}
			tc.edit(&res.resources)
			settleWithoutDeployment(&res, "test")
			if res.status != tc.want || (tc.want == Degraded) != (res.failure != nil) {
				t.Fatalf("status %s failure %+v, want %s", res.status, res.failure, tc.want)
			}
		})
	}
}

// coupledCapture is an Android-style VPN: one host stack with the engine.
type coupledCapture struct {
	*fakeCaptureAdapter
	engine *fakeEngine
	// leftOn keeps the VPN reported on after the engine stopped.
	leftOn bool
	// lostEngine makes the engine unobservable once the repair ran.
	lostEngine error
}

func (*coupledCapture) CaptureCoupledWithEngine() bool { return true }

func (c *coupledCapture) CaptureTarget(d Deployment) string {
	return "127.0.0.1:" + strconv.Itoa(d.MixedPort)
}

func (c *coupledCapture) Repair(ctx context.Context, action string) (ResourceFact, error) {
	_ = c.engine.Stop(ctx) // the host stack goes as a whole
	if c.lostEngine != nil {
		c.engine.mu.Lock()
		c.engine.observeErr = c.lostEngine
		c.engine.mu.Unlock()
	}
	if c.leftOn {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.fact = ResourceFact{Observed: ResourceUnknown, Owner: OwnerUnknown,
			Reason: &ResourceReason{Code: "VpnUnconfirmed", Stage: "vpn", Message: "the VPN interface and its foreground service disagree"}}
		return cloneResourceFact(c.fact), nil
	}
	return c.fakeCaptureAdapter.Repair(ctx, action)
}

func startCoupled(t *testing.T, leftOn bool) (*Coordinator, *fakeEngine) {
	t.Helper()
	var epoch atomic.Int64
	engine := &fakeEngine{}
	capture := &coupledCapture{fakeCaptureAdapter: newFakeCaptureAdapter(), engine: engine, leftOn: leftOn}
	c := openWithCapture(t, &memoryJournal{}, engine, capture, &epoch)
	on := true
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on})); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	return c, engine
}

func TestCoupledCaptureCannotBeTurnedOffAlone(t *testing.T) {
	c, engine := startCoupled(t, false)
	before := status(t, c)
	off := false
	_, err := c.Submit(t.Context(), captureCommand("setSystemProxy", "off", before.Generation, Payload{SystemProxy: &off}))
	assertCode(t, err, "UnsupportedOperation")
	after := status(t, c)
	if after.Status != Active || after.Active == nil || after.Resources.Core.Observed != ResourceOn ||
		after.Generation != before.Generation || engine.active == nil {
		t.Fatalf("a refused turn-off changed the session: %+v", after)
	}
}

func TestCoupledRepairThatStopsTheHostEndsTheDeployment(t *testing.T) {
	c, _ := startCoupled(t, false)
	got := execute(t, c, Request{ClientID: "u", RequestID: "repair", ExpectedGeneration: status(t, c).Generation,
		Command: "repairSystemProxy", Payload: Payload{Action: "restoreOriginal"}})
	s := status(t, c)
	if s.Status != Idle || s.Active != nil || s.Resources.Core.Observed != ResourceOff || got.Active != nil {
		t.Fatalf("host stopped by repair, session = %s active %v core %s", s.Status, s.Active, s.Resources.Core.Observed)
	}
}

func TestCoupledRepairWithTheVPNLeftBehindIsDegraded(t *testing.T) {
	c, _ := startCoupled(t, true)
	execute(t, c, Request{ClientID: "u", RequestID: "repair", ExpectedGeneration: status(t, c).Generation,
		Command: "repairSystemProxy", Payload: Payload{Action: "restoreOriginal"}})
	s := status(t, c)
	if s.Status != Degraded || s.Active != nil || s.Resources.Core.Observed != ResourceOff || s.Fault == nil && s.Resources.SystemProxy.Reason == nil {
		t.Fatalf("core off, VPN unconfirmed: session = %+v", s)
	}
}

// The engine cannot be observed after the repair and the VPN is left
// unconfirmed: the engine fault leads, the capture fault is kept beside it.
func TestCoupledRepairKeepsTheEngineFaultAndTheCaptureFault(t *testing.T) {
	c, engine := startCoupled(t, true)
	c.capture.(*coupledCapture).lostEngine = errors.New("controller unreachable")
	t.Cleanup(func() {
		engine.mu.Lock()
		defer engine.mu.Unlock()
		engine.observeErr = nil
	})
	got := execute(t, c, Request{ClientID: "u", RequestID: "repair", ExpectedGeneration: status(t, c).Generation,
		Command: "repairSystemProxy", Payload: Payload{Action: "restoreOriginal"}})
	if got.Failure == nil || got.Failure.Code != "EngineUnconfirmed" || got.RecoveryFailure == nil {
		t.Fatalf("receipt failure %+v recovery %+v", got.Failure, got.RecoveryFailure)
	}
	if s := status(t, c); s.Status != Degraded {
		t.Fatalf("session = %s", s.Status)
	}
}

// reopen shuts c down as SIGTERM would and opens its journal again.
func reopen(t *testing.T, c *Coordinator, j *memoryJournal, engine *fakeEngine, capture CaptureAdapter, epoch *atomic.Int64) *Coordinator {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	return openWithCapture(t, j, engine, capture, epoch)
}

func TestRepairThatStopsACoupledHostForgetsTheReconnect(t *testing.T) {
	var epoch atomic.Int64
	j, engine := &memoryJournal{}, &fakeEngine{}
	capture := &coupledCapture{fakeCaptureAdapter: newFakeCaptureAdapter(), engine: engine}
	c := openWithCapture(t, j, engine, capture, &epoch)
	on := true
	execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on}))
	if c.ReconnectIntent() == nil {
		t.Fatal("no reconnect intent after start")
	}
	got := execute(t, c, Request{ClientID: "u", RequestID: "repair", ExpectedGeneration: status(t, c).Generation,
		Command: "repairSystemProxy", Payload: Payload{Action: "restoreOriginal"}})
	if got.Status != Succeeded || c.ReconnectIntent() != nil {
		t.Fatalf("repair = %+v, intent %+v", got, c.ReconnectIntent())
	}
	if again := reopen(t, c, j, engine, capture, &epoch); again.ReconnectIntent() != nil {
		t.Fatalf("a restart would reconnect: %+v", again.ReconnectIntent())
	}
}

func TestRepairThatKeepsTheEngineKeepsTheReconnect(t *testing.T) {
	for _, action := range []string{"restoreOriginal", "keepCurrent"} {
		t.Run(action, func(t *testing.T) {
			var epoch atomic.Int64
			j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
			c := openWithCapture(t, j, engine, capture, &epoch)
			on := true
			execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on}))
			want := c.ReconnectIntent()
			if want == nil {
				t.Fatal("no reconnect intent after start")
			}
			execute(t, c, Request{ClientID: "u", RequestID: "repair", ExpectedGeneration: status(t, c).Generation,
				Command: "repairSystemProxy", Payload: Payload{Action: action}})
			if s := status(t, c); s.Active == nil || s.Resources.Core.Observed != ResourceOn {
				t.Fatalf("the desktop repair stopped the engine: %+v", s)
			}
			if got := reopen(t, c, j, engine, capture, &epoch).ReconnectIntent(); got == nil || got.ProfileID != want.ProfileID {
				t.Fatalf("intent after repair and restart = %+v, want %+v", got, want)
			}
		})
	}
}
