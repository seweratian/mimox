package session

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memoryJournal struct {
	mu    sync.Mutex
	state State
	// saveErr fails every save while set.
	saveErr error
	// frozen drops every later save, as a process killed here would.
	frozen bool
}

func (m *memoryJournal) Load(context.Context) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, nil
}
func (m *memoryJournal) Save(_ context.Context, s State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	if m.frozen {
		return nil
	}
	s.Records = slices.Clone(s.Records)
	s.PendingSelectionSync = maps.Clone(s.PendingSelectionSync)
	m.state = s
	return nil
}

type fakeEngine struct {
	mu       sync.Mutex
	active   *Deployment
	called   []string
	activate func(context.Context, Deployment) error
	prepare  func(context.Context, Candidate) error
	stopErr  error
	// observeErr makes Observe fail.
	observeErr error
	// types adds groups of another type than Selector.
	types map[string]string
	// missing groups are not run: Activate reports them stale.
	missing map[string]bool
	// selectFault, when set, decides whether a select lands and what
	// the request returns, like a Fallback select that times out.
	selectFault func(group string) (applied bool, err error)
	// members gives groups other members than fakeMembers; its groups run
	// as Selectors unless types says otherwise.
	members map[string][]string
	// providers are what ProviderMembers reports, or providersErr fails it.
	providers    map[string][]string
	providersErr error
	// reconcile, when set, is what ReconcileProviders does.
	reconcile func() (ActivateResult, error)
}

// fakeMembers are the members of every fake group; Main always runs.
var fakeMembers = []string{"DIRECT", "HK", "JP", "US"}

func (f *fakeEngine) Prepare(ctx context.Context, p Candidate) (Deployment, error) {
	if f.prepare != nil {
		if err := f.prepare(ctx, p); err != nil {
			return Deployment{}, err
		}
	}
	ports := map[string]int{"A": 11001, "B": 11002, "C": 11003}
	groups := map[string]int{}
	for i, group := range p.ForcedGroups {
		groups[group] = 12001 + i
	}
	return Deployment{ID: p.PlanID, PlanID: p.PlanID, ConfigPath: "snapshot/" + p.PlanID, MixedPort: ports[p.PlanID], GroupPorts: groups}, nil
}
func (f *fakeEngine) Activate(ctx context.Context, d Deployment) (ActivateResult, error) {
	f.mu.Lock()
	f.called = append(f.called, d.ConfigPath)
	f.mu.Unlock()
	if f.activate != nil {
		if err := f.activate(ctx, d); err != nil {
			return ActivateResult{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active = copyDeployment(&d)
	if f.active.Selections == nil {
		f.active.Selections = map[string]SelectionIntent{}
	}
	res := ActivateResult{AppliedSelections: maps.Clone(d.Selections)}
	for group := range f.missing {
		if intent, ok := d.Selections[group]; ok {
			delete(f.active.Selections, group)
			delete(res.AppliedSelections, group)
			res.Warnings = append(res.Warnings, SelectionWarning{Group: group, Member: intent.Member, Code: "SelectionStale", Reason: "group_missing"})
		}
	}
	return res, nil
}
func (f *fakeEngine) Observe(context.Context) (Observation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.observeErr != nil {
		return Observation{}, f.observeErr
	}
	if f.active == nil {
		return Observation{}, nil
	}
	groups := map[string]ObservedGroup{}
	names := append(slices.Collect(maps.Keys(f.active.Selections)), slices.Collect(maps.Keys(f.types))...)
	for _, name := range append(append(names, slices.Collect(maps.Keys(f.members))...), "Main") {
		g := ObservedGroup{Type: "Selector", All: fakeMembers}
		if all, ok := f.members[name]; ok {
			g.All = all
		}
		if t := f.types[name]; t != "" {
			g.Type = t
		}
		intent := f.active.Selections[name]
		if g.Type == "Selector" {
			g.Now = intent.Member
		} else if intent.Fixed {
			g.Now, g.Fixed = intent.Member, intent.Member
		}
		groups[name] = g
	}
	return Observation{Running: true, DeploymentID: f.active.ID, Groups: groups}, nil
}
func (f *fakeEngine) Select(_ context.Context, group, member string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == nil {
		return errors.New("no active stack")
	}
	applied, err := true, error(nil)
	if f.selectFault != nil {
		applied, err = f.selectFault(group)
	}
	if applied {
		f.active.Selections[group] = SelectionIntent{Member: member, Fixed: f.types[group] != ""}
	}
	return err
}
func (f *fakeEngine) Unpin(_ context.Context, group string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == nil {
		return errors.New("no active stack")
	}
	delete(f.active.Selections, group)
	return nil
}
func (f *fakeEngine) ProviderMembers(context.Context) (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.providers, f.providersErr
}
func (f *fakeEngine) ReconcileProviders(_ context.Context, d Deployment) (ActivateResult, error) {
	if f.reconcile != nil {
		return f.reconcile()
	}
	return ActivateResult{Warnings: d.SelectionWarnings}, nil
}
func (f *fakeEngine) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopErr != nil {
		return f.stopErr
	}
	f.active = nil
	return nil
}

// fakePersister is a catalog of saved choices keyed like pending entries.
// A member is stored as its JSON name.
type fakePersister struct {
	mu      sync.Mutex
	saved   map[string]SelectionIntent
	writes  []string // "<key>=<member>" in order, "<key>=" for a delete
	sources map[string][]string
	// writeErr, when set, decides each write before it is stored.
	writeErr func(profileID int64, group string) error
	// frozen drops every later write, as a process killed here would.
	frozen bool
	// runtime names the members Member reports as runtime proxies.
	runtime []string
	// afterWrite runs once a write is stored.
	afterWrite func(key, member string)
}

func (p *fakePersister) Member(_ Deployment, group, member string, sources []string) (json.RawMessage, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sources == nil {
		p.sources = map[string][]string{}
	}
	p.sources[group] = sources
	data, err := json.Marshal(member)
	return data, slices.Contains(p.runtime, member), err
}
func (p *fakePersister) Write(_ context.Context, profileID int64, group string, _ Counter, member json.RawMessage, fixed bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.writeErr != nil {
		if err := p.writeErr(profileID, group); err != nil {
			return err
		}
	}
	if p.frozen {
		return nil
	}
	if p.saved == nil {
		p.saved = map[string]SelectionIntent{}
	}
	key := pendingKey(profileID, group)
	if member == nil {
		delete(p.saved, key)
		p.writes = append(p.writes, key+"=")
		return nil
	}
	var name string
	if err := json.Unmarshal(member, &name); err != nil {
		return ErrSelectionRejected
	}
	p.saved[key] = SelectionIntent{Member: name, Fixed: fixed}
	p.writes = append(p.writes, key+"="+name)
	if p.afterWrite != nil {
		p.afterWrite(key, name)
	}
	return nil
}
func (p *fakePersister) savedOf(profileID int64, group string) (SelectionIntent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	intent, ok := p.saved[pendingKey(profileID, group)]
	return intent, ok
}
func (p *fakePersister) failWrites(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.writeErr = nil
		return
	}
	p.writeErr = func(int64, string) error { return err }
}

func newSession(t *testing.T, j *memoryJournal, f *fakeEngine, epoch *atomic.Int64) (*Coordinator, *atomic.Int64) {
	t.Helper()
	var plans atomic.Int64
	c, err := Open(t.Context(), j, f, func(ctx context.Context) (int64, error) { return epoch.Load(), ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			plans.Add(1)
			name := map[int64]string{1: "A", 2: "B", 3: "C"}[id]
			return Candidate{PlanID: name, Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}, ctx.Err()
		}, &fakePersister{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := c.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return c, &plans
}

func command(name, key string, epoch, generation Counter, id int64) Request {
	return Request{ClientID: "user", RequestID: key, Command: name, CatalogEpoch: epoch, ExpectedGeneration: generation, Payload: Payload{ProfileID: Counter(id)}}
}

func result(t *testing.T, c *Coordinator, r Request) Receipt {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		receipt, err := c.Result(ctx, r.ClientID, r.RequestID, r.CatalogEpoch)
		if err != nil {
			t.Fatal(err)
		}
		if receipt.Status != Accepted {
			return receipt
		}
		_ = c.enter(ctx)
		op := c.running
		c.leave()
		if op != nil {
			select {
			case <-op.done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
}

func execute(t *testing.T, c *Coordinator, r Request) Receipt {
	t.Helper()
	receipt, err := c.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Status != Accepted {
		t.Fatalf("admission status = %s", receipt.Status)
	}
	return result(t, c, r)
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	var p *ProtocolError
	if !errors.As(err, &p) || p.Code != code {
		t.Fatalf("error %v, want %s", err, code)
	}
}

func TestAdmissionPersistsThenReplaysWithoutEngineActions(t *testing.T) {
	j, f := &memoryJournal{}, &fakeEngine{}
	var epoch atomic.Int64
	epoch.Store(9007199254740993)
	c, plans := newSession(t, j, f, &epoch)
	f.prepare = func(ctx context.Context, _ Candidate) error {
		state, err := j.Load(ctx)
		if err != nil {
			return err
		}
		if state.Generation != 1 || len(state.Records) != 1 || state.Records[0].Receipt.Status != Accepted {
			return errors.New("prepare ran before durable admission")
		}
		return nil
	}
	req := command("start", "initial", Counter(epoch.Load()), 0, 1)
	got := execute(t, c, req)
	if got.Status != Succeeded || got.Active.ID != "A" {
		t.Fatalf("unexpected receipt: %+v", got)
	}
	replay, err := c.Submit(t.Context(), req)
	if err != nil || !reflect.DeepEqual(replay, got) || plans.Load() != 1 {
		t.Fatalf("replay = %+v, %v; plans %d", replay, err, plans.Load())
	}
	changed := req
	changed.Payload.ProfileID = 2
	_, err = c.Submit(t.Context(), changed)
	assertCode(t, err, "IdConflict")
	_, err = c.Submit(t.Context(), command("stop", "stale", req.CatalogEpoch, 0, 0))
	assertCode(t, err, "StaleGeneration")
	epoch.Add(1)
	_, err = c.Submit(t.Context(), req)
	assertCode(t, err, "StaleEpoch")
}

func TestSwitchFailureRestoresExactPreviousDeployment(t *testing.T) {
	for _, dual := range []bool{false, true} {
		label := "recover prior"
		if dual {
			label = "recovery also fails"
		}
		t.Run(label, func(t *testing.T) {
			f := &fakeEngine{}
			var epoch atomic.Int64
			c, plans := newSession(t, &memoryJournal{}, f, &epoch)
			if r := execute(t, c, command("start", "A", 0, 0, 1)); r.Status != Succeeded {
				t.Fatalf("start %+v", r)
			}
			f.activate = func(_ context.Context, d Deployment) error {
				if d.ID == "B" {
					return errors.New("candidate port unavailable")
				}
				if dual && d.ID == "A" {
					return errors.New("previous port unavailable")
				}
				return nil
			}
			r := execute(t, c, command("switch", "B", 0, 1, 2))
			if r.Status != Failed || r.Failure == nil || r.Failure.Stage != "activate" || r.Generation != 2 {
				t.Fatalf("failed switch receipt: %+v", r)
			}
			if failure := c.LastDeploymentFailure(); failure == nil || failure.Stage != "activate" {
				t.Fatalf("missing diagnostic after switch rollback: %+v", failure)
			}
			snapshot, err := c.Inspect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"snapshot/A", "snapshot/B", "snapshot/A"}
			if !reflect.DeepEqual(f.called, want) || plans.Load() != 2 {
				t.Fatalf("restored by replanning or wrong artifact: %v", f.called)
			}
			if dual {
				if snapshot.Status != Degraded || snapshot.Active != nil || r.RecoveryFailure == nil {
					t.Fatalf("lost dual failure: %+v %+v", snapshot, r)
				}
			} else if snapshot.Status != Active || snapshot.Active.ID != "A" || r.RecoveryFailure != nil {
				t.Fatalf("did not restore actual A: %+v %+v", snapshot, r)
			}
		})
	}
}

func TestStopCancelsReplacementWithoutRestartingA(t *testing.T) {
	f := &fakeEngine{}
	var epoch atomic.Int64
	c, _ := newSession(t, &memoryJournal{}, f, &epoch)
	_ = execute(t, c, command("start", "A", 0, 0, 1))
	started := make(chan struct{})
	f.activate = func(ctx context.Context, d Deployment) error {
		if d.ID != "B" {
			return nil
		}
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	b := command("switch", "B", 0, 1, 2)
	if _, err := c.Submit(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("B was not attempted")
	}
	stop := execute(t, c, command("stop", "stop", 0, 2, 0))
	if stop.Status != Succeeded || stop.Active != nil {
		t.Fatalf("stop receipt %+v", stop)
	}
	if got := result(t, c, b); got.Status != Failed {
		t.Fatalf("B receipt %+v", got)
	}
	if want := []string{"snapshot/A", "snapshot/B"}; !reflect.DeepEqual(f.called, want) {
		t.Fatalf("stop restarted A: %v", f.called)
	}
}

func TestWatchGapAndRestartRequireSnapshot(t *testing.T) {
	var epoch atomic.Int64
	j := &memoryJournal{}
	f := &fakeEngine{}
	c, _ := newSession(t, j, f, &epoch)
	first, err := c.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := Cursor{InstanceID: first.InstanceID, EventSeq: first.EventSeq}
	for i := range eventLimit/2 + 1 {
		r := execute(t, c, command("stop", time.Unix(int64(i), 0).String(), 0, Counter(i), 0))
		if r.Status != Succeeded {
			t.Fatalf("stop failed %+v", r)
		}
	}
	_, err = c.Watch(t.Context(), old)
	assertCode(t, err, "SnapshotRequired")
	fresh, err := c.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	events, err := c.Watch(t.Context(), Cursor{InstanceID: fresh.InstanceID, EventSeq: fresh.EventSeq - 1})
	if err != nil || len(events) != 1 || events[0].Receipt.Status != Succeeded {
		t.Fatalf("watch tail %+v, %v", events, err)
	}
	c2, _ := newSession(t, j, &fakeEngine{}, &epoch)
	_, err = c2.Watch(t.Context(), Cursor{InstanceID: fresh.InstanceID, EventSeq: fresh.EventSeq})
	assertCode(t, err, "SnapshotRequired")
}

func TestCounterRequiresLosslessDecimalString(t *testing.T) {
	input := []byte(`{"catalogEpoch":"9007199254740993","expectedGeneration":"9223372036854775807","payload":{"profileId":"9007199254740994"}}`)
	var req Request
	if err := json.Unmarshal(input, &req); err != nil {
		t.Fatal(err)
	}
	if req.CatalogEpoch != 9007199254740993 || req.ExpectedGeneration != 9223372036854775807 || req.Payload.ProfileID != 9007199254740994 {
		t.Fatalf("lost precision: %+v", req)
	}
	for _, raw := range []string{`9007199254740993`, `"-1"`, `"01"`, `"9223372036854775808"`, `null`} {
		var n Counter
		if err := json.Unmarshal([]byte(raw), &n); err == nil {
			t.Errorf("accepted invalid counter %s", raw)
		}
	}
}

type uncertainEngine struct {
	fakeEngine
	blocked bool
	seen    []Deployment
}

func (e *uncertainEngine) CleanupStartup(_ context.Context, suspects []Deployment) error {
	e.seen = append(e.seen, suspects...)
	if e.blocked {
		return errors.New("unverified prior listener")
	}
	return nil
}

func TestRestartSettlesPendingAndFencesUnknownResources(t *testing.T) {
	const prior = 9007199254740993
	prev := Deployment{ID: "A", ProfileID: 1, PlanID: "A", ConfigPath: "snapshot/A"}
	next := Deployment{ID: "B", ProfileID: 2, PlanID: "B", ConfigPath: "snapshot/B"}
	journal := &memoryJournal{state: State{Generation: prior, Status: Recovering, Active: &prev,
		Records: []Record{{Receipt: Receipt{ClientID: "user", RequestID: "old", Command: "switch", Status: Accepted, Generation: prior}, Before: &prev, Desired: &next}},
	}}
	engine := &uncertainEngine{blocked: true}
	c, err := Open(t.Context(), journal, engine, func(context.Context) (int64, error) { return 0, nil },
		func(context.Context, int64) (Candidate, error) {
			t.Error("restart replanned an old deployment")
			return Candidate{}, nil
		}, &fakePersister{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	priorReceipt, err := c.Result(t.Context(), "user", "old", 0)
	if err != nil || priorReceipt.Status != Failed || priorReceipt.Failure.Code != "Interrupted" || priorReceipt.RecoveryFailure == nil {
		t.Fatalf("lost interrupted receipt: %+v, %v", priorReceipt, err)
	}
	snapshot, err := c.Inspect(t.Context())
	if err != nil || snapshot.Status != Degraded || snapshot.Active != nil || snapshot.Generation != prior {
		t.Fatalf("unknown prior deployment presented as established: %+v, %v", snapshot, err)
	}
	_, err = c.Submit(t.Context(), command("start", "new", 0, prior, 3))
	assertCode(t, err, "CleanupRequired")
	engine.blocked = false
	stop := execute(t, c, command("stop", "reap", 0, prior, 0))
	if stop.Generation != prior+1 || stop.Status != Succeeded || len(engine.seen) != 4 {
		t.Fatalf("exact prior ownership was not reconciled: %+v", stop)
	}
	if err := c.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// One status read that fails, as when the engine is slow to answer, ends
// with the next one that finds the same deployment running.
func TestAReadThatFailedOnceIsRecovered(t *testing.T) {
	engine := &fakeEngine{}
	c, _ := newSession(t, &memoryJournal{}, engine, &atomic.Int64{})
	if got := execute(t, c, command("start", "first", 0, 0, 1)); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	observeFails := func(err error) Snapshot {
		engine.mu.Lock()
		engine.observeErr = err
		engine.mu.Unlock()
		return status(t, c)
	}
	if got := observeFails(errors.New("timeout")); got.Status != Degraded || got.Resources.Core.Observed != ResourceUnknown {
		t.Fatalf("while unreadable: %+v", got)
	}
	if got := observeFails(nil); got.Status != Active || got.Fault != nil || got.Resources.Core.Observed != ResourceOn || got.Resources.Core.Reason != nil {
		t.Fatalf("after a good read: %+v", got)
	}
}
