package session

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func openTx(t *testing.T, j *memoryJournal, f *fakeEngine, p *fakePersister) *Coordinator {
	t.Helper()
	c, err := Open(t.Context(), j, f, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			return Candidate{ProfileID: id, PlanID: map[int64]string{1: "A", 2: "B"}[id], Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}, ctx.Err()
		}, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.Shutdown(ctx)
	})
	return c
}

func txCommand(name, key string, generation Counter, payload Payload) Request {
	return Request{ClientID: "tx", RequestID: key, Command: name, ExpectedGeneration: generation, Payload: payload}
}

func startTx(t *testing.T, c *Coordinator) Receipt {
	t.Helper()
	got := execute(t, c, txCommand("start", "start", 0, Payload{ProfileID: 1}))
	if got.Status != Succeeded {
		t.Fatalf("start: %+v", got)
	}
	return got
}

func pending(c *Coordinator) map[string]PendingSelectionEntry {
	return c.readState().PendingSelectionSync
}

// T29-A: a newer catalog write between the snapshot and the save makes the
// runtime choice fail as superseded, keeps the runtime truth on screen and
// never leaves a pending entry that could overwrite the newer choice.
func TestSelectSupersededNeverBecomesPending(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	p.prepare = func() { p.bump(1, "Main"); p.prepare = nil }
	got := execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
	if got.Status != Failed || got.Failure == nil || got.Failure.Code != "SelectionSuperseded" {
		t.Fatalf("superseded select = %+v %+v", got, got.Failure)
	}
	if got.Active == nil || got.Active.Selections["Main"] != "JP" {
		t.Fatalf("runtime state was not shown truthfully: %+v", got.Active)
	}
	if len(pending(c)) != 0 {
		t.Fatalf("a superseded choice became pending: %+v", pending(c))
	}
	if _, saved := p.saved["1:Main"]; saved {
		t.Fatal("the stale choice overwrote the catalog")
	}
}

func TestSelectTransientPersistFailureKeepsPendingUntilSettled(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{persistErr: errors.New("database is locked")}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
	if got.Status != Failed || got.Failure.Code != "CatalogPersistFailed" || got.Active == nil || got.Active.Selections["Main"] != "JP" {
		t.Fatalf("transient failure = %+v %+v", got, got.Failure)
	}
	e, ok := pending(c)["1:Main"]
	if !ok || e.Intent != (SelectionIntent{Member: "JP"}) || e.Generation != got.Generation || e.CatalogRevision != "rev" || string(e.MemberJSON) != `{"builtin":"JP"}` || e.Delete {
		t.Fatalf("pending = %+v", pending(c))
	}
	// A later choice of the same group replaces it, never the other way round.
	got = execute(t, c, txCommand("select", "select-2", got.Generation, Payload{Group: "Main", Member: "HK"}))
	if e := pending(c)["1:Main"]; e.Intent.Member != "HK" || e.Generation != got.Generation {
		t.Fatalf("pending was not replaced by the newer choice: %+v", e)
	}
	p.persistErr = nil
	got = execute(t, c, txCommand("select", "select-3", got.Generation, Payload{Group: "Main", Member: "US"}))
	if got.Status != Succeeded || len(pending(c)) != 0 {
		t.Fatalf("a saved choice left pending: %+v %+v", got, pending(c))
	}
}

func TestSyncPendingSelectionsKeepsUnresolved(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{persistErr: errors.New("busy")}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
	p.status = PendingUnresolved
	got = execute(t, c, txCommand("sync_pending_selections", "sync", got.Generation, Payload{}))
	if got.Status != Succeeded || len(pending(c)) != 1 {
		t.Fatalf("unresolved pending was dropped: %+v %+v", got, pending(c))
	}
	p.status = PendingSuperseded
	got = execute(t, c, txCommand("sync_pending_selections", "sync-2", got.Generation, Payload{}))
	if got.Status != Succeeded || len(pending(c)) != 0 || got.Active == nil {
		t.Fatalf("settled pending was kept: %+v %+v", got, pending(c))
	}
}

func TestUnpinOnlyForURLTestAndFallback(t *testing.T) {
	f, p := &fakeEngine{types: map[string]string{"Auto": "URLTest"}}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("unpin", "unpin-selector", start.Generation, Payload{Group: "Main"}))
	if got.Status != Failed || got.Failure.Code != "UnsupportedGroupAction" {
		t.Fatalf("selector unpin = %+v %+v", got, got.Failure)
	}
	got = execute(t, c, txCommand("select", "pin", got.Generation, Payload{Group: "Auto", Member: "HK"}))
	if got.Status != Succeeded || p.saved["1:Auto"] != (SelectionIntent{Member: "HK", Fixed: true}) || got.Active.Selections["Auto"] != "HK" {
		t.Fatalf("pin = %+v saved %+v", got, p.saved)
	}
	got = execute(t, c, txCommand("unpin", "unpin", got.Generation, Payload{Group: "Auto"}))
	if _, saved := p.saved["1:Auto"]; got.Status != Succeeded || saved || p.versions["1:Auto"] != 2 {
		t.Fatalf("unpin = %+v saved %+v versions %+v", got, p.saved, p.versions)
	}
	if _, shown := got.Active.Selections["Auto"]; shown {
		t.Fatalf("an automatic group still shows a pin: %+v", got.Active.Selections)
	}
}

func TestSelectRefusesLoadBalanceAndMissingMembersBeforeTheEngine(t *testing.T) {
	f, p := &fakeEngine{types: map[string]string{"Balance": "LoadBalance"}}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "lb", start.Generation, Payload{Group: "Balance", Member: "HK"}))
	if got.Status != Failed || got.Failure.Code != "UnsupportedGroupAction" {
		t.Fatalf("load balance select = %+v %+v", got, got.Failure)
	}
	got = execute(t, c, txCommand("select", "missing", got.Generation, Payload{Group: "Main", Member: "Nowhere"}))
	if got.Status != Failed || got.Failure.Code != "MemberMissing" || p.versions["1:Main"] != 0 {
		t.Fatalf("missing member select = %+v %+v", got, got.Failure)
	}
}

// T30: receipts are journaled durable; a failed journal write is published
// volatile; an Accepted receipt found at startup becomes unknown.
func TestReceiptDurability(t *testing.T) {
	j, p := &memoryJournal{}, &fakePersister{}
	c := openTx(t, j, &fakeEngine{}, p)
	start := startTx(t, c)
	raw, _ := json.Marshal(j.state.Records[0].Receipt)
	if j.state.Records[0].Receipt.Durability != durable || !strings.Contains(string(raw), `"durability":"durable"`) {
		t.Fatalf("journaled receipt = %s", raw)
	}
	j.mu.Lock()
	j.saveErr = errors.New("disk full")
	j.mu.Unlock()
	req := txCommand("select", "volatile", start.Generation, Payload{Group: "Main", Member: "JP"})
	if _, err := c.Submit(t.Context(), req); err == nil {
		t.Fatal("admission saved without a journal")
	}
	j.mu.Lock()
	j.saveErr = nil
	j.mu.Unlock()
	// Fail the journal only at the outcome commit, after admission.
	p.prepare = func() {
		j.mu.Lock()
		j.saveErr = errors.New("disk full")
		j.mu.Unlock()
	}
	if _, err := c.Submit(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	got := result(t, c, req)
	if got.Status != Failed || got.Durability != volatile || got.Failure.Code != "JournalFailed" {
		t.Fatalf("volatile receipt = %+v %+v", got, got.Failure)
	}
	if snapshot, err := c.Inspect(t.Context()); err != nil || snapshot.Status != Degraded {
		t.Fatalf("journal fault not shown: %+v %v", snapshot, err)
	}

	restart := &memoryJournal{state: State{Records: []Record{
		{Receipt: Receipt{ClientID: "a", RequestID: "1", Command: "select", Status: Accepted}},
		{Receipt: Receipt{ClientID: "a", RequestID: "2", Command: "select", Status: Succeeded}},
	}, Status: Recovering}}
	openTx(t, restart, &fakeEngine{}, &fakePersister{})
	records := restart.state.Records
	if records[0].Receipt.Status != Failed || records[0].Receipt.Durability != unknown || records[0].Receipt.Failure.Code != "Interrupted" || records[1].Receipt.Durability != durable {
		t.Fatalf("restart durability = %+v", records)
	}
}

// T29-B: pending choices settle at Open before any command, and before the
// target profile compiles; another profile's pending entry is kept.
func TestPendingSettlesAtOpenAndBeforeTargetCompile(t *testing.T) {
	entry := func(profile int64) PendingSelectionEntry {
		return PendingSelectionEntry{ProfileID: profile, Group: "Main", CatalogEpoch: 3, Intent: SelectionIntent{Member: "HK"}}
	}
	j := &memoryJournal{state: State{PendingSelectionSync: map[string]PendingSelectionEntry{"1:Main": entry(1), "2:Main": entry(2)}}}
	p := &fakePersister{status: PendingUnresolved}
	c := openTx(t, j, &fakeEngine{}, p)
	if len(p.applied) != 2 || len(j.state.PendingSelectionSync) != 2 {
		t.Fatalf("open applied %+v, kept %+v", p.applied, j.state.PendingSelectionSync)
	}
	p.status = PendingObsolete
	startTx(t, c)
	if got := j.state.PendingSelectionSync; !reflect.DeepEqual(got, map[string]PendingSelectionEntry{"2:Main": entry(2)}) {
		t.Fatalf("starting profile 1 settled %+v", got)
	}
}

func TestLegacyJournalSelectionString(t *testing.T) {
	var d Deployment
	if err := json.Unmarshal([]byte(`{"selections":{"Main":"HK","Auto":{"member":"JP"}}}`), &d); err != nil {
		t.Fatal(err)
	}
	want := map[string]SelectionIntent{"Main": {Member: "HK", Fixed: true}, "Auto": {Member: "JP"}}
	if !reflect.DeepEqual(d.Selections, want) {
		t.Fatalf("selections = %+v", d.Selections)
	}
}

func TestConfirmRejectsPinOutsideMembers(t *testing.T) {
	g := ObservedGroup{Type: "Fallback", Now: "HK", Fixed: "Gone", All: []string{"HK", "JP"}}
	if confirmed(g, SelectionIntent{Member: "Gone", Fixed: true}) {
		t.Fatal("a pin the provider dropped was confirmed")
	}
	if confirmed(ObservedGroup{Type: "Fallback", Fixed: "HK", All: []string{"HK"}}, SelectionIntent{Member: "HK"}) {
		t.Fatal("an unpinned intent accepted a pin")
	}
	if confirmed(ObservedGroup{Type: "LoadBalance", All: []string{"HK"}}, SelectionIntent{Member: "HK"}) {
		t.Fatal("a load balance group was confirmed")
	}
	if !confirmed(ObservedGroup{Type: "Selector", Now: "HK", All: []string{"HK"}}, SelectionIntent{Member: "HK", Fixed: true}) {
		t.Fatal("a legacy fixed Selector choice was refused")
	}
}
