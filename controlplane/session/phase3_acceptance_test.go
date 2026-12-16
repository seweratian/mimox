package session

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// T20: a failed switch rolls back to the old deployment through the same
// ActivateResult → Selections/Warnings → confirm path, so the restored
// state matches what the engine runs, stale choices included.
func TestRollbackReplaysTheOldDeploymentWithItsWarnings(t *testing.T) {
	f := &fakeEngine{missing: map[string]bool{"Gone": true}}
	p := &fakePersister{}
	j := &memoryJournal{}
	c, err := Open(t.Context(), j, f, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			return Candidate{ProfileID: id, PlanID: map[int64]string{1: "A", 2: "B"}[id],
				Selections: map[string]SelectionIntent{"Main": {Member: "HK"}, "Gone": {Member: "JP"}}}, ctx.Err()
		}, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Shutdown(context.Background()) })
	start := startTx(t, c)
	stale := []SelectionWarning{{Group: "Gone", Member: "JP", Code: "SelectionStale", Reason: "group_missing"}}
	if start.Active.Selections["Main"] != "HK" || !reflect.DeepEqual(start.Active.SelectionWarnings, stale) {
		t.Fatalf("start = %+v", start.Active)
	}
	f.activate = func(_ context.Context, d Deployment) error {
		if d.PlanID == "B" {
			return errors.New("boom on B")
		}
		return nil
	}
	got := execute(t, c, txCommand("switch", "switch", start.Generation, Payload{ProfileID: 2}))
	if got.Status != Failed || got.Active == nil || got.Active.ID != "A" {
		t.Fatalf("switch = %+v", got)
	}
	if got.Active.Selections["Main"] != "HK" || got.Active.Selections["Gone"] != "" || !reflect.DeepEqual(got.Active.SelectionWarnings, stale) {
		t.Fatalf("rolled back state = %+v", got.Active)
	}
	obs, _ := f.Observe(t.Context())
	if !reflect.DeepEqual(c.readState().Active.Selections, observedIntents(obs)) {
		t.Fatalf("active %v differs from the engine %v", c.readState().Active.Selections, observedIntents(obs))
	}
}

// T27: a copy shares nothing mutable with its deployment.
func TestCopyDeploymentSharesNothing(t *testing.T) {
	orig := &Deployment{
		ID:                "d1",
		GroupOrder:        []string{"Main"},
		Bindings:          map[string]any{"nested": map[string]any{"list": []any{"a"}}},
		Selections:        map[string]SelectionIntent{"Main": {Member: "HK"}},
		SelectionWarnings: []SelectionWarning{{Group: "Sub", PendingProviders: []string{"proxy:a"}}},
		CompileWarnings:   []SelectionWarning{{Group: "Old", PendingProviders: []string{"proxy:b"}}},
		Identity: DeploymentIdentity{NodeIDByName: map[string]int64{"HK": 1}, GroupProviders: map[string][]string{"Sub": {"a"}},
			Providers: map[string]ProviderMeta{"proxy:a": {Kind: "proxy", Name: "a"}}},
	}
	want := copyDeployment(orig)
	clone := copyDeployment(orig)
	clone.GroupOrder[0] = "x"
	clone.Bindings["nested"].(map[string]any)["list"].([]any)[0] = "x"
	clone.Selections["Main"] = SelectionIntent{Member: "x"}
	clone.SelectionWarnings[0].PendingProviders[0] = "x"
	clone.CompileWarnings[0].PendingProviders[0] = "x"
	clone.Identity.NodeIDByName["HK"] = 9
	clone.Identity.GroupProviders["Sub"][0] = "x"
	clone.Identity.Providers["proxy:a"] = ProviderMeta{}
	if !reflect.DeepEqual(orig, want) {
		t.Fatalf("a copy changed its deployment:\n%+v\n%+v", orig, want)
	}
}

// T29 ③: a pending choice of profile A survives a switch to profile B and
// is applied when A is deployed again.
func TestPendingOfAnotherProfileSurvivesASwitch(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{persistErr: errors.New("database is locked")}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
	if _, ok := pending(c)["1:Main"]; !ok {
		t.Fatalf("no pending entry: %+v", got)
	}
	p.persistErr, p.status = nil, PendingApplied
	got = execute(t, c, txCommand("switch", "to-b", got.Generation, Payload{ProfileID: 2}))
	if got.Status != Succeeded || len(p.applied) != 0 {
		t.Fatalf("switching to B touched A's pending: %+v %+v", got, p.applied)
	}
	if _, ok := pending(c)["1:Main"]; !ok {
		t.Fatal("A's pending entry was dropped by a switch to B")
	}
	got = execute(t, c, txCommand("switch", "to-a", got.Generation, Payload{ProfileID: 1}))
	if got.Status != Succeeded || len(pending(c)) != 0 || len(p.applied) != 1 || p.applied[0].Intent.Member != "JP" || p.applied[0].CatalogRevision != "rev" {
		t.Fatalf("A's pending was not applied before A compiled: %+v %+v", pending(c), p.applied)
	}
}

// jsonJournal keeps the state as the bytes a real journal writes.
type jsonJournal struct{ data []byte }

func (j *jsonJournal) Load(context.Context) (State, error) {
	var s State
	if j.data == nil {
		return s, nil
	}
	return s, json.Unmarshal(j.data, &s)
}
func (j *jsonJournal) Save(_ context.Context, s State) (err error) {
	j.data, err = json.Marshal(s)
	return err
}

// T30 ①: the journal keeps the deployment's identity and group order and
// the pending entries with their catalog revision; a restart is a cold
// start that releases the engine and keeps every pending entry.
func TestJournalKeepsIdentityOrderAndPendingAcrossARestart(t *testing.T) {
	j := &jsonJournal{}
	f, p := &fakeEngine{}, &fakePersister{persistErr: errors.New("busy")}
	identity := DeploymentIdentity{NodeIDByName: map[string]int64{"HK": 3}, GroupProviders: map[string][]string{"Main": {"sub"}},
		Providers: map[string]ProviderMeta{"proxy:sub": {Kind: "proxy", Name: "sub", VehicleType: "http"}}}
	planner := func(ctx context.Context, id int64) (Candidate, error) {
		return Candidate{ProfileID: id, PlanID: "A", GroupOrder: []string{"Main", "Sub"}, Identity: identity,
			Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}, ctx.Err()
	}
	epoch := func(ctx context.Context) (int64, error) { return 0, ctx.Err() }
	c, err := Open(t.Context(), j, f, epoch, planner, p)
	if err != nil {
		t.Fatal(err)
	}
	start := startTx(t, c)
	execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
	saved, err := j.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Active == nil || !reflect.DeepEqual(saved.Active.Identity, identity) || !reflect.DeepEqual(saved.Active.GroupOrder, []string{"Main", "Sub"}) {
		t.Fatalf("journaled active = %+v", saved.Active)
	}
	// The process dies without stopping the engine.
	p.status = PendingUnresolved
	c2, err := Open(t.Context(), j, f, epoch, planner, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c2.Shutdown(context.Background()) })
	st := c2.readState()
	if st.Active != nil || f.active != nil {
		t.Fatalf("a restart left a deployment running: %+v", st.Active)
	}
	if e, ok := st.PendingSelectionSync["1:Main"]; !ok || e.CatalogRevision != "rev" || e.Intent.Member != "JP" || e.DeploymentID != "A" {
		t.Fatalf("restored pending = %+v", st.PendingSelectionSync)
	}
}

// T31 ③: a Fallback select that times out is judged by what the engine
// shows: applied, it is saved; not applied, it fails with the runtime truth.
func TestFallbackSelectTimeoutIsConfirmedByTheEngine(t *testing.T) {
	f, p := &fakeEngine{types: map[string]string{"Auto": "Fallback"}}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	f.selectFault = func(string) (bool, error) { return true, context.DeadlineExceeded }
	got := execute(t, c, txCommand("select", "late", start.Generation, Payload{Group: "Auto", Member: "JP"}))
	if got.Status != Succeeded || got.Active.Selections["Auto"] != "JP" || p.saved["1:Auto"] != (SelectionIntent{Member: "JP", Fixed: true}) {
		t.Fatalf("an applied pin that timed out = %+v %+v", got, p.saved)
	}
	f.selectFault = func(string) (bool, error) { return false, context.DeadlineExceeded }
	got = execute(t, c, txCommand("select", "lost", got.Generation, Payload{Group: "Auto", Member: "US"}))
	if got.Status != Failed || got.Failure == nil || got.Failure.Code != "SelectionFailed" || got.Active.Selections["Auto"] != "JP" {
		t.Fatalf("a pin the engine never took = %+v %+v", got, got.Failure)
	}
	if p.saved["1:Auto"].Member != "JP" {
		t.Fatalf("a pin the engine never took was saved: %+v", p.saved)
	}
}

// P1 audit: a select confirms its own group. A Fallback whose pin the
// engine dropped by itself neither blocks it nor goes unreported: the new
// choice is applied and saved, the deployment shows what the engine runs,
// the Fallback carries a warning and its saved pin stays for the next start.
func TestSelectConfirmsItsGroupAndWarnsOfAnotherGroupsDrift(t *testing.T) {
	f, p := &fakeEngine{types: map[string]string{"Auto": "Fallback"}}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	got := startTx(t, c)
	for _, s := range []Payload{{Group: "Main", Member: "HK"}, {Group: "Auto", Member: "JP"}} {
		if got = execute(t, c, txCommand("select", "pre-"+s.Group, got.Generation, s)); got.Status != Succeeded {
			t.Fatalf("select %+v = %+v", s, got)
		}
	}
	// The engine drops the Fallback pin, as on a failed health check.
	f.mu.Lock()
	delete(f.active.Selections, "Auto")
	f.mu.Unlock()
	drifted := []SelectionWarning{{Group: "Auto", Member: "JP", Fixed: true, Code: "SelectionStale", Reason: "fixed_unhealthy"}}

	got = execute(t, c, txCommand("select", "main", got.Generation, Payload{Group: "Main", Member: "US"}))
	if got.Status != Succeeded || got.Failure != nil {
		t.Fatalf("select of Main = %+v %+v", got, got.Failure)
	}
	if p.saved["1:Main"] != (SelectionIntent{Member: "US"}) || p.saved["1:Auto"] != (SelectionIntent{Member: "JP", Fixed: true}) {
		t.Fatalf("catalog = %+v", p.saved)
	}
	if got.Active.Selections["Main"] != "US" || got.Active.Selections["Auto"] != "" || !reflect.DeepEqual(got.Active.SelectionWarnings, drifted) {
		t.Fatalf("deployment = %+v", got.Active)
	}
	obs, _ := f.Observe(t.Context())
	if !reflect.DeepEqual(c.readState().Active.Selections, observedIntents(obs)) {
		t.Fatalf("active %v differs from the engine %v", c.readState().Active.Selections, observedIntents(obs))
	}

	// A provider reconcile that replays nothing follows the same rule.
	got = execute(t, c, txCommand("reconcile_providers", "reconcile", got.Generation, Payload{}))
	if got.Status != Succeeded || !reflect.DeepEqual(got.Active.SelectionWarnings, drifted) {
		t.Fatalf("reconcile = %+v %+v", got, got.Failure)
	}
	// The target group itself must still show the choice.
	f.selectFault = func(string) (bool, error) { return false, nil }
	if got = execute(t, c, txCommand("select", "lost", got.Generation, Payload{Group: "Main", Member: "HK"})); got.Status != Failed {
		t.Fatalf("a select the engine never took = %+v", got)
	}
}
