package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeCaptureAdapter struct {
	mu                sync.Mutex
	supported         bool
	fact              ResourceFact
	applyErr          error
	releaseErr        error
	repairErr         error
	applyPorts        []int
	events            *[]string
	externalOnRelease bool
}

func newFakeCaptureAdapter() *fakeCaptureAdapter {
	return &fakeCaptureAdapter{supported: true, fact: ResourceFact{Observed: ResourceOff, Owner: OwnerNone}}
}

func (f *fakeCaptureAdapter) Capabilities() Capabilities {
	return Capabilities{SystemProxySupported: f.supported}
}

func (f *fakeCaptureAdapter) Observe(_ context.Context, deployment *Deployment, requested bool) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fact := cloneResourceFact(f.fact)
	fact.Requested = requested
	if deployment != nil && fact.Target != "" && fact.Target != fmt.Sprintf("127.0.0.1:%d", deployment.MixedPort) {
		fact.Reason = &ResourceReason{Code: "TargetMismatch", Stage: "observe", Message: "capture target differs from deployment"}
	}
	return fact, nil
}

func (f *fakeCaptureAdapter) Apply(_ context.Context, deployment Deployment) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applyPorts = append(f.applyPorts, deployment.MixedPort)
	if f.applyErr != nil {
		f.fact = ResourceFact{Requested: true, Observed: ResourceUnknown, Owner: OwnerUnknown,
			Reason: &ResourceReason{Code: "ApplyFailed", Stage: "apply", Message: "injected apply failure"}}
		return cloneResourceFact(f.fact), f.applyErr
	}
	f.fact = ResourceFact{Requested: true, Observed: ResourceOn, Owner: OwnerMimoX, Target: fmt.Sprintf("127.0.0.1:%d", deployment.MixedPort)}
	return cloneResourceFact(f.fact), nil
}

func (f *fakeCaptureAdapter) Release(context.Context) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.events != nil {
		*f.events = append(*f.events, "capture.release")
	}
	if f.releaseErr != nil {
		f.fact = ResourceFact{Requested: false, Observed: ResourceOn, Owner: OwnerMixed,
			Reason: &ResourceReason{Code: "ExternalConflict", Stage: "release", Message: "injected mixed ownership"}}
		return cloneResourceFact(f.fact), f.releaseErr
	}
	if f.externalOnRelease {
		f.fact = ResourceFact{Requested: false, Observed: ResourceOn, Owner: OwnerExternal, Target: "proxy.external:8080"}
		return cloneResourceFact(f.fact), nil
	}
	f.fact = ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
	return cloneResourceFact(f.fact), nil
}

func (f *fakeCaptureAdapter) Repair(_ context.Context, action string) (ResourceFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repairErr != nil {
		return cloneResourceFact(f.fact), f.repairErr
	}
	switch action {
	case "restoreOriginal":
		f.fact = ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
	case "keepCurrent":
		f.fact = ResourceFact{Requested: false, Observed: ResourceOn, Owner: OwnerExternal, Target: "proxy.external:8080"}
	default:
		return cloneResourceFact(f.fact), errors.New("invalid action")
	}
	return cloneResourceFact(f.fact), nil
}

func (f *fakeCaptureAdapter) ports() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.applyPorts...)
}

type orderedEngine struct {
	inner  *fakeEngine
	events *[]string
}

func (e *orderedEngine) Prepare(ctx context.Context, c Candidate) (Deployment, error) {
	return e.inner.Prepare(ctx, c)
}
func (e *orderedEngine) Activate(ctx context.Context, d Deployment) (ActivateResult, error) {
	return e.inner.Activate(ctx, d)
}
func (e *orderedEngine) Observe(ctx context.Context) (Observation, error) {
	return e.inner.Observe(ctx)
}
func (e *orderedEngine) Select(ctx context.Context, g, m string) error {
	return e.inner.Select(ctx, g, m)
}
func (e *orderedEngine) Unpin(ctx context.Context, g string) error                  { return e.inner.Unpin(ctx, g) }
func (*orderedEngine) ProviderMembers(context.Context) (map[string][]string, error) { return nil, nil }
func (e *orderedEngine) ReconcileProviders(ctx context.Context, d Deployment) (ActivateResult, error) {
	return e.inner.ReconcileProviders(ctx, d)
}
func (e *orderedEngine) Stop(ctx context.Context) error {
	if e.events != nil {
		*e.events = append(*e.events, "engine.stop")
	}
	return e.inner.Stop(ctx)
}

func openWithCapture(t *testing.T, j *memoryJournal, engine EngineAdapter, capture CaptureAdapter, epoch *atomic.Int64) *Coordinator {
	t.Helper()
	c, err := Open(t.Context(), j, engine, func(ctx context.Context) (int64, error) { return epoch.Load(), ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			name := map[int64]string{1: "A", 2: "B", 3: "C"}[id]
			return Candidate{PlanID: name, Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}, ctx.Err()
		}, &fakePersister{}, capture)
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

func captureCommand(name, key string, generation Counter, payload Payload) Request {
	return Request{ClientID: "capture-test", RequestID: key, CatalogEpoch: 0, ExpectedGeneration: generation, Command: name, Payload: payload}
}

func TestCaptureStartAndSwitchUpdatePortWithoutLosingOriginalRequest(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	enabled := true
	start := captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &enabled})
	if got := execute(t, c, start); got.Status != Succeeded || got.Active == nil || got.Resources.SystemProxy.Owner != OwnerMimoX {
		t.Fatalf("system proxy start failed: %+v", got)
	}
	switched := captureCommand("switch", "switch", 1, Payload{ProfileID: 2})
	if got := execute(t, c, switched); got.Status != Succeeded || got.Active == nil || got.Active.ID != "B" || got.Resources.SystemProxy.Target != "127.0.0.1:11002" {
		t.Fatalf("switch did not retarget system proxy: %+v", got)
	}
	if got := capture.ports(); !reflect.DeepEqual(got, []int{11001, 11002}) {
		t.Fatalf("applied ports = %v", got)
	}
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Active || !snapshot.Resources.SystemProxy.Requested {
		t.Fatalf("inspect after switch = %+v, %v", snapshot, err)
	}
}

func TestCaptureFailureKeepsHealthyEngineInDegraded(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	capture.applyErr = errors.New("registry access denied")
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	enabled := true
	got := execute(t, c, captureCommand("start", "denied", 0, Payload{ProfileID: 1, SystemProxy: &enabled}))
	snapshot, err := c.Inspect(t.Context())
	if err != nil || got.Status != Failed || snapshot.Status != Degraded || snapshot.Active == nil || snapshot.Resources.Core.Observed != ResourceOn {
		t.Fatalf("capture failure stopped or hid the local proxy: receipt=%+v snapshot=%+v err=%v", got, snapshot, err)
	}
	if c.ActiveDeployment() == nil {
		t.Fatal("healthy local proxy is not available while system capture is degraded")
	}
}

func TestCaptureSwitchFailureRollsSystemProxyBackToA(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	enabled := true
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &enabled})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	engine.activate = func(_ context.Context, d Deployment) error {
		if d.ID == "B" {
			return errors.New("injected B activation failure")
		}
		return nil
	}
	got := execute(t, c, captureCommand("switch", "switch-fail", 1, Payload{ProfileID: 2}))
	if got.Status != Failed || got.Active == nil || got.Active.ID != "A" || got.Resources.SystemProxy.Target != "127.0.0.1:11001" {
		t.Fatalf("failed B did not restore A and its proxy port: %+v", got)
	}
	if ports := capture.ports(); !reflect.DeepEqual(ports, []int{11001, 11001}) {
		t.Fatalf("capture was not retargeted to rollback A: %v", ports)
	}
}

func TestCaptureStopConflictCanBeRepairedAfterEngineStops(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	enabled := true
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &enabled})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	capture.releaseErr = errors.New("mixed ownership")
	stopped := execute(t, c, captureCommand("stop", "stop", 1, Payload{}))
	snapshot, err := c.Inspect(t.Context())
	if err != nil || stopped.Status != Failed || snapshot.Status != Degraded || snapshot.Active != nil ||
		snapshot.Resources.Core.Observed != ResourceOff || snapshot.Resources.SystemProxy.Owner != OwnerMixed {
		t.Fatalf("stop did not preserve unresolved conflict: receipt=%+v snapshot=%+v err=%v", stopped, snapshot, err)
	}
	capture.releaseErr = nil
	repaired := execute(t, c, captureCommand("repairSystemProxy", "repair", 2, Payload{Action: "keepCurrent"}))
	snapshot, err = c.Inspect(t.Context())
	if err != nil || repaired.Status != Succeeded || snapshot.Status != Idle || snapshot.Resources.SystemProxy.Owner != OwnerExternal {
		t.Fatalf("explicit repair did not settle stopped session: %+v %+v %v", repaired, snapshot, err)
	}
}

func TestCaptureReleasePrecedesEngineStopAndExternalProxyDoesNotBlockIdle(t *testing.T) {
	events := []string{}
	j, inner, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	capture.events = &events
	var epoch atomic.Int64
	engine := &orderedEngine{inner: inner, events: &events}
	c := openWithCapture(t, j, engine, capture, &epoch)
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	events = events[:0]
	capture.externalOnRelease = true
	got := execute(t, c, captureCommand("stop", "stop", 1, Payload{}))
	if got.Status != Succeeded || got.Resources.SystemProxy.Owner != OwnerExternal {
		t.Fatalf("external proxy prevented Idle: %+v", got)
	}
	if len(events) < 2 || events[0] != "capture.release" || events[1] != "engine.stop" {
		t.Fatalf("release order = %v", events)
	}
}

func TestOpenReleasesCaptureBeforeReconcilingOldEngineAndReadsLegacyState(t *testing.T) {
	events := []string{}
	old := &Deployment{ID: "old", PlanID: "old", MixedPort: 12000}
	j := &memoryJournal{state: State{Status: Active, Active: old}}
	inner, capture := &fakeEngine{}, newFakeCaptureAdapter()
	capture.events = &events
	var epoch atomic.Int64
	engine := &orderedEngine{inner: inner, events: &events}
	c := openWithCapture(t, j, engine, capture, &epoch)
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Idle || snapshot.Active != nil || snapshot.Capabilities.SystemProxySupported != true ||
		snapshot.Resources.Core.Observed != ResourceOff || snapshot.Resources.SystemProxy.Observed != ResourceOff {
		t.Fatalf("legacy journal was not upgraded safely: %+v %v", snapshot, err)
	}
	if !reflect.DeepEqual(events, []string{"capture.release", "engine.stop"}) {
		t.Fatalf("startup release order = %v", events)
	}
}

func TestInspectDegradesWhenUnrequestedCaptureObservationHasAnError(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	capture.mu.Lock()
	capture.fact = ResourceFact{
		Requested: false,
		Observed:  ResourceOn,
		Owner:     OwnerExternal,
		Reason: &ResourceReason{
			Code: "InvalidReceipt", Stage: "observe", Message: "receipt could not be trusted",
		},
	}
	capture.mu.Unlock()
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Degraded || snapshot.Resources.SystemProxy.Owner != OwnerExternal ||
		snapshot.Resources.SystemProxy.Reason == nil || snapshot.Resources.SystemProxy.Reason.Code != "InvalidReceipt" {
		t.Fatalf("untrusted observation was hidden by external ownership: %+v, %v", snapshot, err)
	}
}

func TestOpenPersistsExternalProxyFactsEvenWhenSessionWasAlreadyIdle(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	capture.externalOnRelease = true
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Idle || snapshot.Resources.SystemProxy.Owner != OwnerExternal {
		t.Fatalf("external proxy should remain compatible with Idle: %+v, %v", snapshot, err)
	}
	j.mu.Lock()
	persisted := j.state.Resources.SystemProxy.Owner
	j.mu.Unlock()
	if persisted != OwnerExternal {
		t.Fatalf("startup resource reconciliation was not persisted: owner=%q", persisted)
	}
}

func TestRepairDoesNotEnterIdleUntilRecordedEngineCleanupIsProven(t *testing.T) {
	j := &memoryJournal{state: State{
		Status:  Degraded,
		Cleanup: []Deployment{{ID: "leftover", PlanID: "leftover", MixedPort: 11000}},
		Resources: Resources{
			Core:        ResourceFact{Requested: true, Observed: ResourceUnknown, Owner: OwnerUnknown},
			SystemProxy: ResourceFact{Requested: false, Observed: ResourceOn, Owner: OwnerMixed},
		},
	}}
	engine := &uncertainEngine{blocked: true}
	capture := newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)

	first := execute(t, c, captureCommand("repairSystemProxy", "repair-blocked", 0,
		Payload{Action: "keepCurrent"}))
	snapshot, err := c.Inspect(t.Context())
	if err != nil || first.Status != Failed || snapshot.Status != Degraded ||
		snapshot.Resources.Core.Observed != ResourceUnknown {
		t.Fatalf("unconfirmed engine cleanup was presented as Idle: receipt=%+v snapshot=%+v err=%v", first, snapshot, err)
	}
	j.mu.Lock()
	remaining := len(j.state.Cleanup)
	j.mu.Unlock()
	if remaining == 0 {
		t.Fatal("unconfirmed engine cleanup facts were discarded")
	}

	engine.blocked = false
	second := execute(t, c, captureCommand("repairSystemProxy", "repair-settled", 1,
		Payload{Action: "keepCurrent"}))
	snapshot, err = c.Inspect(t.Context())
	if err != nil || second.Status != Succeeded || snapshot.Status != Idle ||
		snapshot.Resources.Core.Observed != ResourceOff || snapshot.Resources.SystemProxy.Owner != OwnerExternal {
		t.Fatalf("verified cleanup and proxy repair did not settle Idle: receipt=%+v snapshot=%+v err=%v", second, snapshot, err)
	}
	j.mu.Lock()
	remaining = len(j.state.Cleanup)
	j.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("confirmed cleanup facts were retained: %d", remaining)
	}
}

func (e *orderedEngine) CleanupStartup(context.Context, []Deployment) error { return nil }

func TestOpenUpgradesPreCaptureJournalJSON(t *testing.T) {
	// A V3-B2 journal: no capabilities, no resources, one finished receipt.
	const legacy = `{"generation":"2","status":"Idle","records":[{"digest":"d","receipt":{"clientId":"c","requestId":"r","command":"stop","status":"Succeeded","generation":"2","catalogEpoch":"0"}}]}`
	var state State
	if err := json.Unmarshal([]byte(legacy), &state); err != nil {
		t.Fatal(err)
	}
	j, engine, capture := &memoryJournal{state: state}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Idle || snapshot.Generation != 2 || !snapshot.Capabilities.SystemProxySupported ||
		snapshot.Resources.Core.Observed != ResourceOff || snapshot.Resources.SystemProxy.Owner != OwnerNone {
		t.Fatalf("legacy journal = %+v, %v", snapshot, err)
	}
	if got, err := c.Result(t.Context(), "c", "r", 0); err != nil || got.Status != Succeeded {
		t.Fatalf("legacy receipt = %+v, %v", got, err)
	}
	if got := execute(t, c, captureCommand("start", "after-upgrade", 2, Payload{ProfileID: 1})); got.Status != Succeeded {
		t.Fatalf("start after upgrade = %+v", got)
	}
}

func TestSetSystemProxyTogglesWithoutTouchingEngine(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1})); got.Status != Succeeded || got.Resources.SystemProxy.Requested {
		t.Fatalf("start: %+v", got)
	}
	on, off := true, false
	got := execute(t, c, captureCommand("setSystemProxy", "on", 1, Payload{SystemProxy: &on}))
	if got.Status != Succeeded || got.Active == nil || got.Active.ID != "A" || !got.Resources.SystemProxy.Requested ||
		got.Resources.SystemProxy.Target != "127.0.0.1:11001" {
		t.Fatalf("setSystemProxy on: %+v", got)
	}
	got = execute(t, c, captureCommand("setSystemProxy", "off", 2, Payload{SystemProxy: &off}))
	snapshot, err := c.Inspect(t.Context())
	if got.Status != Succeeded || err != nil || snapshot.Status != Active || snapshot.Resources.SystemProxy.Owner != OwnerNone {
		t.Fatalf("setSystemProxy off: %+v %+v %v", got, snapshot, err)
	}
	if ports := capture.ports(); !reflect.DeepEqual(ports, []int{11001}) {
		t.Fatalf("apply ports = %v", ports)
	}
}

func TestShutdownReleasesSystemProxyBeforeEngine(t *testing.T) {
	events := []string{}
	j, inner, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c, err := Open(t.Context(), j, &orderedEngine{inner: inner, events: &events}, func(ctx context.Context) (int64, error) { return epoch.Load(), ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) { return Candidate{PlanID: "A"}, ctx.Err() }, &fakePersister{}, capture)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	capture.events = &events
	events = events[:0]
	if err := c.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"capture.release", "engine.stop"}) {
		t.Fatalf("shutdown release order = %v", events)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state.Status != Idle || j.state.Resources.SystemProxy.Owner != OwnerNone || j.state.Resources.Core.Observed != ResourceOff {
		t.Fatalf("shutdown state = %+v", j.state)
	}
}

func TestSelectKeepsActiveOrOutstandingProxyFault(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	on := true
	if got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on})); got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	if got := execute(t, c, captureCommand("select", "select", 1, Payload{Group: "Main", Member: "HK"})); got.Status != Succeeded {
		t.Fatalf("select: %+v", got)
	}
	if snapshot, err := c.Inspect(t.Context()); err != nil || snapshot.Status != Active || c.ActiveDeployment() == nil {
		t.Fatalf("select on a healthy session left %+v, %v", snapshot, err)
	}
	capture.mu.Lock()
	capture.fact.Owner = OwnerMixed
	capture.fact.Reason = &ResourceReason{Code: "ExternalConflict", Stage: "observe", Message: "external edit"}
	capture.mu.Unlock()
	if snapshot, err := c.Inspect(t.Context()); err != nil || snapshot.Status != Degraded {
		t.Fatalf("external edit was not observed: %+v, %v", snapshot, err)
	}
	if got := execute(t, c, captureCommand("select", "select-2", 2, Payload{Group: "Main", Member: "DIRECT"})); got.Status != Succeeded {
		t.Fatalf("select while degraded: %+v", got)
	}
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Degraded || snapshot.Fault == nil || snapshot.Fault.Code != "ExternalConflict" || c.ActiveDeployment() == nil {
		t.Fatalf("select hid the outstanding proxy conflict: %+v, %v", snapshot, err)
	}
}

// gatewayCapture points every deployment at one fixed inbound, like the
// OpenWrt gateway, and says so through CaptureTargeter.
type gatewayCapture struct{ *fakeCaptureAdapter }

func (g gatewayCapture) CaptureTarget(Deployment) string { return "gateway:tcp/7892" }

func (g gatewayCapture) Observe(_ context.Context, _ *Deployment, requested bool) (ResourceFact, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fact := cloneResourceFact(g.fact)
	fact.Requested = requested
	return fact, nil
}

func (g gatewayCapture) Apply(ctx context.Context, d Deployment) (ResourceFact, error) {
	fact, err := g.fakeCaptureAdapter.Apply(ctx, d)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fact.Target, fact.Target = "gateway:tcp/7892", "gateway:tcp/7892"
	return fact, err
}

func TestCaptureTargeterNamesTheConfirmedTarget(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, gatewayCapture{newFakeCaptureAdapter()}
	var epoch atomic.Int64
	c := openWithCapture(t, j, engine, capture, &epoch)
	on := true
	got := execute(t, c, captureCommand("start", "start", 0, Payload{ProfileID: 1, SystemProxy: &on}))
	if got.Status != Succeeded || got.Resources.SystemProxy.Target != "gateway:tcp/7892" {
		t.Fatalf("start with gateway: %+v", got)
	}
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Active || snapshot.Fault != nil {
		t.Fatalf("gateway target was not accepted: %+v %v", snapshot, err)
	}
}
