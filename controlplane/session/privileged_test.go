package session

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePrivilegedAdapter struct {
	mu        sync.Mutex
	caps      PrivilegedCapabilities
	fact      ResourceFact
	applyErr  error
	applyFact *ResourceFact
	events    *[]string
	applied   []string
	intents   []PrivilegedIntent
	// held, when set, is what every Release leaves behind, with releaseErr.
	held       *ResourceFact
	releaseErr error
}

func newFakePrivilegedAdapter() *fakePrivilegedAdapter {
	return &fakePrivilegedAdapter{
		caps: PrivilegedCapabilities{
			ServiceAvailable:   true,
			ServiceVersion:     "5",
			TunSupported:       true,
			ProxifierSupported: true,
			NdisAvailable:      true,
		},
		fact: ResourceFact{Observed: ResourceOff, Owner: OwnerNone},
	}
}

func (f *fakePrivilegedAdapter) Capabilities(context.Context) PrivilegedCapabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.caps
}

func (f *fakePrivilegedAdapter) Observe(_ context.Context, _ *Deployment, intent *PrivilegedIntent) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := cloneResourceFact(f.fact)
	out.Requested = privilegedWanted(intent)
	return out, nil
}

func (f *fakePrivilegedAdapter) Apply(_ context.Context, d Deployment, intent PrivilegedIntent) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.events != nil {
		*f.events = append(*f.events, "privileged.apply:"+intent.Mode+":"+d.ID)
	}
	f.applied = append(f.applied, intent.Mode+":"+d.ID)
	f.intents = append(f.intents, intent)
	if f.applyErr != nil {
		if f.applyFact != nil {
			f.fact = cloneResourceFact(*f.applyFact)
		} else {
			f.fact = ResourceFact{
				Requested: true,
				Observed:  ResourceUnknown,
				Owner:     OwnerUnknown,
				Reason:    &ResourceReason{Code: "ApplyFailed", Stage: privilegedStage, Message: f.applyErr.Error()},
			}
		}
		return cloneResourceFact(f.fact), f.applyErr
	}
	f.fact = ResourceFact{
		Requested: true,
		Observed:  ResourceOn,
		Owner:     OwnerMimoX,
		Target:    intent.Mode + ":" + d.ID,
	}
	return cloneResourceFact(f.fact), nil
}

func (f *fakePrivilegedAdapter) Release(context.Context) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.events != nil {
		*f.events = append(*f.events, "privileged.release")
	}
	if f.held != nil {
		f.fact = cloneResourceFact(*f.held)
		return cloneResourceFact(f.fact), f.releaseErr
	}
	if !f.caps.ServiceAvailable {
		f.fact = ResourceFact{
			Requested: false,
			Observed:  ResourceUnavailable,
			Owner:     OwnerNone,
			Reason:    &ResourceReason{Code: "ServiceNotInstalled", Stage: privilegedStage, Message: "not installed"},
		}
		return cloneResourceFact(f.fact), nil
	}
	f.fact = ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
	return cloneResourceFact(f.fact), nil
}

func openWithPrivileged(t *testing.T, j *memoryJournal, engine EngineAdapter, capture CaptureAdapter, priv PrivilegedAdapter, epoch *atomic.Int64) *Coordinator {
	t.Helper()
	return openWithPlan(t, j, engine, capture, priv, epoch, func(_ context.Context, mode string) (PrivilegedIntent, error) {
		return PrivilegedIntent{Mode: mode}, nil
	})
}

func openWithPlan(t *testing.T, j *memoryJournal, engine EngineAdapter, capture CaptureAdapter, priv PrivilegedAdapter, epoch *atomic.Int64, plan PrivilegedPlanner) *Coordinator {
	t.Helper()
	c, err := Open(t.Context(), j, engine, func(ctx context.Context) (int64, error) { return epoch.Load(), ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			name := map[int64]string{1: "A", 2: "B"}[id]
			return Candidate{PlanID: name, GroupOrder: []string{"Main"}, Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}, ctx.Err()
		}, &fakePersister{}, capture, priv, plan)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := c.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return c
}

func TestPrivilegedStartOnlineSwitchAndReleaseOrder(t *testing.T) {
	events := []string{}
	j, inner, capture, priv := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	capture.events = &events
	priv.events = &events
	engine := &orderedEngine{inner: inner, events: &events}
	var epoch atomic.Int64
	c := openWithPrivileged(t, j, engine, capture, priv, &epoch)

	// Start with privileged TUN mode.
	got := execute(t, c, captureCommand("start", "start-tun", 0, Payload{
		ProfileID:  1,
		Privileged: &PrivilegedChoice{Mode: PrivilegedTun},
	}))
	if got.Status != Succeeded || got.Resources.Privileged == nil || got.Resources.Privileged.Target != "tun:A" ||
		got.Capabilities.Privileged == nil || !got.Capabilities.Privileged.ServiceAvailable {
		t.Fatalf("start with tun = %+v", got)
	}

	// Online mode transition via set_privileged does not restart the engine.
	calledBefore := len(inner.called)
	got = execute(t, c, captureCommand("set_privileged", "to-proxify", 1, Payload{
		Privileged: &PrivilegedChoice{Mode: PrivilegedProxify},
	}))
	if got.Status != Succeeded || got.Resources.Privileged == nil || got.Resources.Privileged.Target != "proxify:A" {
		t.Fatalf("set_privileged proxify = %+v", got)
	}
	if len(inner.called) != calledBefore {
		t.Fatalf("set_privileged restarted engine: %v", inner.called)
	}

	// Stop must release privileged capture BEFORE system proxy and engine.
	events = events[:0]
	got = execute(t, c, captureCommand("stop", "stop", 2, Payload{}))
	if got.Status != Succeeded || got.Resources.Privileged == nil || got.Resources.Privileged.Observed != ResourceOff {
		t.Fatalf("stop = %+v", got)
	}
	wantOrder := []string{"privileged.release", "capture.release", "engine.stop"}
	if !reflect.DeepEqual(events, wantOrder) {
		t.Fatalf("stop order = %v, want %v", events, wantOrder)
	}
}

func TestPrivilegedSwitchFailureRestoresPreviousDeploymentCapture(t *testing.T) {
	j, engine, capture, priv := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	var epoch atomic.Int64
	c := openWithPrivileged(t, j, engine, capture, priv, &epoch)

	if got := execute(t, c, captureCommand("start", "start-a", 0, Payload{
		ProfileID:  1,
		Privileged: &PrivilegedChoice{Mode: PrivilegedTunOnly},
	})); got.Status != Succeeded {
		t.Fatalf("start A = %+v", got)
	}

	engine.activate = func(_ context.Context, d Deployment) error {
		if d.ID == "B" {
			return errors.New("B failed to start")
		}
		return nil
	}
	got := execute(t, c, captureCommand("switch", "switch-b", 1, Payload{ProfileID: 2}))
	if got.Status != Failed || got.Active == nil || got.Active.ID != "A" ||
		got.Resources.Privileged == nil || got.Resources.Privileged.Target != "tun_only:A" {
		t.Fatalf("rollback switch = %+v", got)
	}
	if !reflect.DeepEqual(priv.applied, []string{"tun_only:A", "tun_only:A"}) {
		t.Fatalf("privileged apply history = %v", priv.applied)
	}
}

func TestPrivilegedUninstalledDoesNotDegradeUnrequestedSessionAndOmitsWhenNil(t *testing.T) {
	// 1. Nil privileged adapter (non-Windows): JSON omits privileged fields completely.
	j1, eng1, cap1 := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var ep1 atomic.Int64
	c1 := openWithCapture(t, j1, eng1, cap1, &ep1)
	snap1, err := c1.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw1, err := json.Marshal(snap1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw1), `"privileged"`) {
		t.Fatalf("non-privileged snapshot should omit privileged fields: %s", raw1)
	}

	// 2. Windows with mimox-svc not installed: unrequested start stays Active.
	j2, eng2, cap2, priv2 := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	priv2.caps = PrivilegedCapabilities{ServiceAvailable: false, Reason: "ServiceNotInstalled"}
	var ep2 atomic.Int64
	c2 := openWithPrivileged(t, j2, eng2, cap2, priv2, &ep2)
	got := execute(t, c2, captureCommand("start", "start", 0, Payload{ProfileID: 1}))
	snap2, err := c2.Inspect(t.Context())
	if err != nil || got.Status != Succeeded || snap2.Status != Active ||
		snap2.Capabilities.Privileged == nil || snap2.Capabilities.Privileged.Reason != "ServiceNotInstalled" {
		t.Fatalf("uninstalled mimox-svc degraded normal start: receipt=%+v snap=%+v err=%v", got, snap2, err)
	}
}

func TestPrivilegedDriftDegradesRunningSession(t *testing.T) {
	j, eng, cap, priv := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	var ep atomic.Int64
	c := openWithPrivileged(t, j, eng, cap, priv, &ep)
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{
		ProfileID:  1,
		Privileged: &PrivilegedChoice{Mode: PrivilegedTun},
	})); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	priv.mu.Lock()
	priv.fact = ResourceFact{
		Requested: true,
		Observed:  ResourceOff,
		Owner:     OwnerNone,
		Reason:    &ResourceReason{Code: "ServiceStopped", Stage: privilegedStage, Message: "core stopped answering"},
	}
	priv.mu.Unlock()
	snap, err := c.Inspect(t.Context())
	if err != nil || snap.Status != Degraded || snap.Fault == nil || snap.Fault.Code != "ServiceStopped" {
		t.Fatalf("drift inspect = %+v, %v", snap, err)
	}
}

// A read that failed says nothing once a later one is good. The fault of a
// core that ended stays.
func TestReadsThatFailedAreRecovered(t *testing.T) {
	j, eng, cap, priv := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	var ep atomic.Int64
	c := openWithPrivileged(t, j, eng, cap, priv, &ep)
	unread := &ResourceReason{Code: "ObserveFailed", Stage: "observe", Message: "timeout"}
	read := func(engineErr error, reason, privReason *ResourceReason) Snapshot {
		t.Helper()
		eng.mu.Lock()
		eng.observeErr = engineErr
		eng.mu.Unlock()
		cap.mu.Lock()
		cap.fact.Reason = reason
		cap.mu.Unlock()
		priv.mu.Lock()
		priv.fact.Reason = privReason
		priv.mu.Unlock()
		snap, err := c.Inspect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	if got := read(nil, unread, nil); got.Status != Degraded {
		t.Fatalf("idle, unreadable: %+v", got)
	}
	idle := read(nil, nil, nil)
	if idle.Status != Idle || idle.Fault != nil {
		t.Fatalf("idle, read again: %+v", idle)
	}
	on := true
	if got := execute(t, c, captureCommand("start", "start", idle.Generation, Payload{
		ProfileID: 1, Capture: &on, Privileged: &PrivilegedChoice{Mode: PrivilegedTun},
	})); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	timeout := errors.New("timeout")
	for name, failed := range map[string]func() Snapshot{
		"system proxy": func() Snapshot { return read(nil, unread, nil) },
		"TUN":          func() Snapshot { return read(nil, nil, unread) },
		"all":          func() Snapshot { return read(timeout, unread, unread) },
		"one by one":   func() Snapshot { read(timeout, unread, nil); return read(nil, unread, nil) },
	} {
		if got := failed(); got.Status != Degraded || got.Fault == nil {
			t.Fatalf("%s, unreadable: %+v", name, got)
		}
		if got := read(nil, nil, nil); got.Status != Active || got.Fault != nil {
			t.Fatalf("%s, read again: status %s, fault %+v", name, got.Status, got.Fault)
		}
	}
	eng.mu.Lock()
	eng.active = nil
	eng.mu.Unlock()
	read(nil, unread, nil)
	if got := read(nil, nil, nil); got.Status != Degraded || got.Fault == nil {
		t.Fatalf("the core ended: %+v", got)
	}
}

func TestSetPrivilegedFailureDoesNotPoisonNextSwitch(t *testing.T) {
	j, eng, cap, priv := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter(), newFakePrivilegedAdapter()
	priv.caps = PrivilegedCapabilities{ServiceAvailable: false, Reason: "ServiceNotInstalled"}
	priv.applyErr = errors.New("mimox-svc is not installed or not running")
	unavail := ResourceFact{
		Observed: ResourceUnavailable,
		Owner:    OwnerNone,
		Reason:   &ResourceReason{Code: "ServiceNotInstalled", Stage: privilegedStage, Message: "mimox-svc is not installed or not running"},
	}
	priv.fact = unavail
	priv.applyFact = &unavail
	var ep atomic.Int64
	c := openWithPrivileged(t, j, eng, cap, priv, &ep)

	if got := execute(t, c, captureCommand("start", "start-a", 0, Payload{ProfileID: 1})); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	failed := execute(t, c, captureCommand("set_privileged", "try-tun", 1, Payload{
		Privileged: &PrivilegedChoice{Mode: PrivilegedTun},
	}))
	if failed.Status != Failed || failed.Failure == nil || failed.Failure.Code != "ServiceNotInstalled" {
		t.Fatalf("expected ServiceNotInstalled failure, got %+v", failed)
	}
	snap, err := c.Inspect(t.Context())
	if err != nil || snap.Status != Active {
		t.Fatalf("session should stay Active after unacquired privileged failure: snap=%+v err=%v", snap, err)
	}
	switched := execute(t, c, captureCommand("switch", "switch-b", snap.Generation, Payload{ProfileID: 2}))
	if switched.Status != Succeeded || switched.Active == nil || switched.Active.ID != "B" {
		t.Fatalf("subsequent switch was poisoned by failed privileged intent: %+v", switched)
	}
}

// Every deployment and every mode change takes the settings and rules as they
// are then; a rollback puts back what was applied before.
// The engine opens a listener for each group programs are forced through. A
// takeover that needs one the running engine lacks starts it again; a group
// the profile does not have never does.
func TestForcedGroupListeners(t *testing.T) {
	engine, priv := &fakeEngine{}, newFakePrivilegedAdapter()
	var epoch atomic.Int64
	rules := []PrivilegedRule{
		{Kind: "name", Pattern: "gone.exe", Action: "group", ProfileID: 1, Group: "Gone"},
		{Kind: "name", Pattern: "other.exe", Action: "group", ProfileID: 2, Group: "Main"},
	}
	c := openWithPlan(t, &memoryJournal{}, engine, newFakeCaptureAdapter(), priv, &epoch,
		func(_ context.Context, mode string) (PrivilegedIntent, error) {
			return PrivilegedIntent{Mode: mode, Rules: slices.Clone(rules)}, nil
		})
	started := func() int { return len(engine.called) }
	set := func(id string, generation Counter, mode string) Receipt {
		t.Helper()
		got := execute(t, c, captureCommand("set_privileged", id, generation, Payload{Privileged: &PrivilegedChoice{Mode: mode}}))
		if got.Status != Succeeded {
			t.Fatalf("%s = %+v", id, got)
		}
		return got
	}
	execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1}))
	before := started()
	set("missing", 1, PrivilegedTun)
	snap, err := c.Inspect(t.Context())
	if err != nil || started() != before || !slices.Equal(snap.BlockedPrograms, []string{"gone.exe", "other.exe"}) {
		t.Fatalf("groups this profile lacks: %d starts, blocked %v, %v", started()-before, snap.BlockedPrograms, err)
	}
	rules = append(rules[:1:1], PrivilegedRule{Kind: "name", Pattern: "game.exe", Action: "group", ProfileID: 1, Group: "Main"})
	set("forced", 2, PrivilegedProxify)
	if started() != before+1 {
		t.Fatalf("%d starts for a new listener: %v", started()-before, engine.called)
	}
	set("again", 3, PrivilegedTun)
	snap, err = c.Inspect(t.Context())
	if err != nil || started() != before+1 || !slices.Equal(snap.BlockedPrograms, []string{"gone.exe"}) {
		t.Fatalf("listener already open: %d starts, blocked %v, %v", started()-before, snap.BlockedPrograms, err)
	}
}

func TestPrivilegedIntentIsPlannedWhenApplied(t *testing.T) {
	engine, priv := &fakeEngine{}, newFakePrivilegedAdapter()
	var epoch, mtu atomic.Int64
	var planErr error
	c := openWithPlan(t, &memoryJournal{}, engine, newFakeCaptureAdapter(), priv, &epoch,
		func(_ context.Context, mode string) (PrivilegedIntent, error) {
			return PrivilegedIntent{Mode: mode, MTU: int(mtu.Load())}, planErr
		})
	applied := func() []PrivilegedIntent {
		priv.mu.Lock()
		defer priv.mu.Unlock()
		out := priv.intents
		priv.intents = nil
		return out
	}
	tun := func(n int) PrivilegedIntent { return PrivilegedIntent{Mode: PrivilegedTun, MTU: n} }

	mtu.Store(1400)
	got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, Privileged: &PrivilegedChoice{Mode: PrivilegedTun}}))
	if got.Status != Succeeded || !reflect.DeepEqual(applied(), []PrivilegedIntent{tun(1400)}) {
		t.Fatalf("start = %+v", got)
	}
	mtu.Store(1500)
	got = execute(t, c, captureCommand("switch", "refresh", 1, Payload{ProfileID: 1}))
	if got.Status != Succeeded || !reflect.DeepEqual(applied(), []PrivilegedIntent{tun(1500)}) {
		t.Fatalf("switch = %+v", got)
	}

	mtu.Store(1600)
	engine.activate = func(_ context.Context, d Deployment) error {
		if d.ID == "B" {
			return errors.New("B failed to start")
		}
		return nil
	}
	got = execute(t, c, captureCommand("switch", "rollback", 2, Payload{ProfileID: 2}))
	if got.Status != Failed || !reflect.DeepEqual(applied(), []PrivilegedIntent{tun(1500)}) {
		t.Fatalf("rollback = %+v", got)
	}

	planErr = errors.New("rules unreadable")
	got = execute(t, c, captureCommand("set_privileged", "unplanned", 3, Payload{Privileged: &PrivilegedChoice{Mode: PrivilegedTunOnly}}))
	if got.Status != Failed || got.Failure == nil || got.Failure.Code != "PrivilegedPlanFailed" || len(applied()) != 0 ||
		got.Resources.Privileged == nil || got.Resources.Privileged.Observed != ResourceOn {
		t.Fatalf("set_privileged without a plan = %+v", got)
	}
	// Turning it off needs no plan.
	got = execute(t, c, captureCommand("set_privileged", "off", 4, Payload{Privileged: &PrivilegedChoice{Mode: PrivilegedOff}}))
	if got.Status != Succeeded || got.Resources.Privileged.Observed != ResourceOff {
		t.Fatalf("set_privileged off = %+v", got)
	}
}
