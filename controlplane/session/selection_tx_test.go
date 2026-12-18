package session

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"reflect"
	"slices"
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

// onDisk is what a process killed now leaves on disk: the journal and the
// catalog as they were saved.
func onDisk(j *memoryJournal, p *fakePersister) (map[string]PendingSelectionEntry, map[string]SelectionIntent) {
	j.mu.Lock()
	defer j.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(j.state.PendingSelectionSync), maps.Clone(p.saved)
}

// kill stops every later journal save and catalog write, as killing the
// process at this point would. Inside an afterWrite hook the catalog lock is
// already held: held says so.
func kill(j *memoryJournal, p *fakePersister, held bool) {
	j.mu.Lock()
	j.frozen = true
	j.mu.Unlock()
	if !held {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	p.frozen = true
}

// leavePending makes one select of group whose catalog write fails and
// leaves member pending.
func leavePending(t *testing.T, c *Coordinator, p *fakePersister, generation Counter, group, member string) Receipt {
	t.Helper()
	p.failWrites(errors.New("database is locked"))
	got := execute(t, c, txCommand("select", "pending-"+member, generation, Payload{Group: group, Member: member}))
	p.failWrites(nil)
	if got.Status != Failed || got.Failure.Code != "CatalogPersistFailed" || pending(c)[pendingKey(1, group)].Intent.Member != member {
		t.Fatalf("pending %s = %+v %+v", member, got, pending(c))
	}
	return got
}

// A choice the catalog refuses for good, or one made before a restore moved
// the catalog epoch (T2), is shown as the engine runs it and never becomes
// pending.
func TestSelectRefusedForGoodNeverBecomesPending(t *testing.T) {
	for err, code := range map[error]string{ErrSelectionRejected: "SelectionNotSaved", ErrEpochMismatch: "StaleEpoch"} {
		f, p := &fakeEngine{}, &fakePersister{}
		c := openTx(t, &memoryJournal{}, f, p)
		start := startTx(t, c)
		p.failWrites(err)
		got := execute(t, c, txCommand("select", "select", start.Generation, Payload{Group: "Main", Member: "JP"}))
		if got.Status != Failed || got.Failure == nil || got.Failure.Code != code {
			t.Fatalf("%s: refused select = %+v %+v", code, got, got.Failure)
		}
		if got.Active == nil || got.Active.Selections["Main"] != "JP" || !slices.Equal(got.Changed, []string{"Main"}) {
			t.Fatalf("%s: runtime state was not shown truthfully: %+v", code, got)
		}
		if len(pending(c)) != 0 {
			t.Fatalf("%s: a refused choice became pending: %+v", code, pending(c))
		}
	}
}

// F1: a later choice of a group first writes the group's pending choice,
// then its own, so the pending entry never outlives it.
func TestTheNextChoiceOfAGroupSettlesItsPendingFirst(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	e := pending(c)["1:Main"]
	if e.Intent != (SelectionIntent{Member: "JP"}) || string(e.MemberJSON) != `"JP"` || e.Delete || e.CatalogEpoch != 0 {
		t.Fatalf("pending = %+v", e)
	}
	got = execute(t, c, txCommand("select", "select-2", got.Generation, Payload{Group: "Main", Member: "HK"}))
	if got.Status != Succeeded || len(pending(c)) != 0 {
		t.Fatalf("second select = %+v pending %+v", got, pending(c))
	}
	if want := []string{"1:Main=JP", "1:Main=HK"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
}

// T4g: a pending choice the catalog cannot take now refuses a new choice of
// its group before the engine is touched; other groups are not held up.
func TestUnresolvedPendingRefusesOnlyItsGroup(t *testing.T) {
	f, p := &fakeEngine{types: map[string]string{"Auto": "URLTest"}}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	p.writeErr = func(_ int64, group string) error {
		if group == "Main" {
			return errors.New("database is locked")
		}
		return nil
	}
	got = execute(t, c, txCommand("select", "held", got.Generation, Payload{Group: "Main", Member: "HK"}))
	if got.Status != Failed || got.Failure.Code != "PendingSelectionUnresolved" || got.Active.Selections["Main"] != "JP" || len(got.Changed) != 0 {
		t.Fatalf("held select = %+v %+v", got, got.Failure)
	}
	if pending(c)["1:Main"].Intent.Member != "JP" {
		t.Fatalf("the unresolved choice was dropped: %+v", pending(c))
	}
	got = execute(t, c, txCommand("select", "other", got.Generation, Payload{Group: "Auto", Member: "US"}))
	if got.Status != Succeeded || got.Active.Selections["Auto"] != "US" {
		t.Fatalf("another group was held up: %+v %+v", got, got.Failure)
	}
}

// T4h: a pending choice the catalog refuses for good, such as a node that
// was deleted, is dropped with a warning and the new choice goes on.
func TestARefusedPendingChoiceIsDroppedWithAWarning(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	p.writeErr = func(int64, string) error {
		p.writeErr = nil
		return ErrSelectionRejected
	}
	got = execute(t, c, txCommand("select", "next", got.Generation, Payload{Group: "Main", Member: "HK"}))
	if got.Status != Succeeded || len(pending(c)) != 0 || got.Active.Selections["Main"] != "HK" {
		t.Fatalf("select after a refused pending = %+v %+v", got, pending(c))
	}
	warned := slices.ContainsFunc(got.Active.SelectionWarnings, func(w SelectionWarning) bool {
		return w.Group == "Main" && w.Member == "JP" && w.Code == "PendingSelectionDiscarded"
	})
	if !warned {
		t.Fatalf("no discard warning: %+v", got.Active.SelectionWarnings)
	}
}

// T4e: when the journal cannot drop a settled pending entry, the new choice
// is refused before the engine is touched.
func TestAJournalThatCannotDropThePendingEntryRefusesTheChoice(t *testing.T) {
	j, f, p := &memoryJournal{}, &fakeEngine{}, &fakePersister{}
	c := openTx(t, j, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	p.afterWrite = func(string, string) {
		p.afterWrite = nil
		j.mu.Lock()
		j.saveErr = errors.New("disk full")
		j.mu.Unlock()
	}
	got = execute(t, c, txCommand("select", "journal", got.Generation, Payload{Group: "Main", Member: "HK"}))
	if got.Status != Failed || got.Failure.Code != "JournalFailed" {
		t.Fatalf("select = %+v %+v", got, got.Failure)
	}
	f.mu.Lock()
	running := f.active.Selections["Main"].Member
	f.mu.Unlock()
	if running != "JP" {
		t.Fatalf("the engine was changed to %q", running)
	}
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "JP" {
		t.Fatalf("catalog = %+v", saved)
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
	if saved, _ := p.savedOf(1, "Auto"); got.Status != Succeeded || saved != (SelectionIntent{Member: "HK", Fixed: true}) || got.Active.Selections["Auto"] != "HK" {
		t.Fatalf("pin = %+v saved %+v", got, saved)
	}
	got = execute(t, c, txCommand("unpin", "unpin", got.Generation, Payload{Group: "Auto"}))
	if _, saved := p.savedOf(1, "Auto"); got.Status != Succeeded || saved || p.writes[len(p.writes)-1] != "1:Auto=" {
		t.Fatalf("unpin = %+v writes %v", got, p.writes)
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
	if got.Status != Failed || got.Failure.Code != "MemberMissing" || len(p.writes) != 0 {
		t.Fatalf("missing member select = %+v %+v", got, got.Failure)
	}
}

// T30 and T4a: receipts are journaled durable; a failed journal write is
// published volatile with the pending choice kept in memory, holds every
// command but stop, and is cleared by the stop's own save, which also puts
// the pending choice on disk for the next start.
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
	// The catalog write fails, and so does the journal at the outcome.
	p.writeErr = func(int64, string) error {
		j.mu.Lock()
		j.saveErr = errors.New("disk full")
		j.mu.Unlock()
		return errors.New("database is locked")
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
	if _, kept := j.state.PendingSelectionSync["1:Main"]; kept || pending(c)["1:Main"].Intent.Member != "JP" {
		t.Fatalf("pending in memory %+v, on disk %+v", pending(c), j.state.PendingSelectionSync)
	}
	_, err := c.Submit(t.Context(), txCommand("select", "held", got.Generation, Payload{Group: "Main", Member: "HK"}))
	assertCode(t, err, "CleanupRequired")
	j.mu.Lock()
	j.saveErr = nil
	j.mu.Unlock()
	p.failWrites(nil)
	stopReq := txCommand("stop", "stop", got.Generation, Payload{})
	if _, err := c.Submit(t.Context(), stopReq); err != nil {
		t.Fatalf("stop under a journal fault: %v", err)
	}
	c.mu.RLock()
	cleared := c.journalFault == nil
	c.mu.RUnlock()
	j.mu.Lock()
	journaled := j.state.PendingSelectionSync["1:Main"].Intent.Member
	j.mu.Unlock()
	if !cleared || journaled != "JP" {
		t.Fatalf("stop admission: fault cleared %v, on disk %q", cleared, journaled)
	}
	result(t, c, stopReq)
	reopened := openTx(t, &memoryJournal{state: j.state}, &fakeEngine{}, p)
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "JP" || len(pending(reopened)) != 0 {
		t.Fatalf("restart settled %+v, kept %+v", saved, pending(reopened))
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

func pendingEntry(profile int64, member string) PendingSelectionEntry {
	raw, _ := json.Marshal(member)
	return PendingSelectionEntry{ProfileID: profile, Group: "Main", MemberJSON: raw, Intent: SelectionIntent{Member: member}}
}

// Pending choices settle at Open and before their profile compiles; another
// profile's entry is kept.
func TestPendingSettlesAtOpenAndBeforeTargetCompile(t *testing.T) {
	j := &memoryJournal{state: State{PendingSelectionSync: map[string]PendingSelectionEntry{"1:Main": pendingEntry(1, "HK"), "2:Main": pendingEntry(2, "JP")}}}
	p := &fakePersister{}
	p.failWrites(errors.New("busy"))
	c := openTx(t, j, &fakeEngine{}, p)
	if len(j.state.PendingSelectionSync) != 2 {
		t.Fatalf("open dropped unsettled entries: %+v", j.state.PendingSelectionSync)
	}
	p.mu.Lock()
	p.writeErr = func(profile int64, _ string) error {
		if profile == 2 {
			return errors.New("busy")
		}
		return nil
	}
	p.mu.Unlock()
	startTx(t, c)
	if got := j.state.PendingSelectionSync; !reflect.DeepEqual(got, map[string]PendingSelectionEntry{"2:Main": pendingEntry(2, "JP")}) {
		t.Fatalf("starting profile 1 settled %+v", got)
	}
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "HK" {
		t.Fatalf("catalog = %+v", saved)
	}
}

// T3b: a pending choice the catalog still cannot take at a start wins over
// what the catalog holds, stays pending, and says so; the next restart
// settles it.
func TestAnUnsettledPendingChoiceStillDecidesTheStart(t *testing.T) {
	j := &memoryJournal{state: State{PendingSelectionSync: map[string]PendingSelectionEntry{"1:Main": pendingEntry(1, "JP")}}}
	p := &fakePersister{}
	p.failWrites(errors.New("busy"))
	c := openTx(t, j, &fakeEngine{}, p)
	got := startTx(t, c)
	if got.Active.Selections["Main"] != "JP" {
		t.Fatalf("started on %+v", got.Active.Selections)
	}
	warned := slices.ContainsFunc(got.Active.SelectionWarnings, func(w SelectionWarning) bool {
		return w.Group == "Main" && w.Code == "PendingSelectionUnsynced"
	})
	if !warned || pending(c)["1:Main"].Intent.Member != "JP" {
		t.Fatalf("warnings %+v, pending %+v", got.Active.SelectionWarnings, pending(c))
	}
	p.failWrites(nil)
	execute(t, c, txCommand("stop", "stop", got.Generation, Payload{}))
	reopened := openTx(t, &memoryJournal{state: j.state}, &fakeEngine{}, p)
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "JP" || len(pending(reopened)) != 0 {
		t.Fatalf("restart settled %+v, kept %+v", saved, pending(reopened))
	}
}

// T18: entries written by the Phase 3 draft still decode. A delete settles
// as a delete; a choice without a member to store is dropped, never written
// as a delete.
func TestPendingEntriesOfTheDraftJournal(t *testing.T) {
	var s State
	draft := `{"generation":"0","status":"Idle","records":[],"pendingSelectionSync":{
		"1:Main":{"profileId":"1","group":"Main","deploymentId":"d","generation":"4","catalogEpoch":"0","catalogRevision":"r","baseSelectionVersion":2,"intent":{"member":"HK"},"delete":true,"updatedAtUnixMs":"1"},
		"1:Auto":{"profileId":"1","group":"Auto","deploymentId":"d","generation":"4","catalogEpoch":"0","catalogRevision":"r","baseSelectionVersion":1,"intent":{"member":"JP","fixed":true},"updatedAtUnixMs":"1"}}}`
	if err := json.Unmarshal([]byte(draft), &s); err != nil {
		t.Fatal(err)
	}
	p := &fakePersister{saved: map[string]SelectionIntent{"1:Main": {Member: "US"}, "1:Auto": {Member: "US", Fixed: true}}}
	j := &memoryJournal{state: s}
	var logged strings.Builder
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)
	openTx(t, j, &fakeEngine{}, p)
	if want := []string{"1:Main="}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
	if !strings.Contains(logged.String(), `dropped the pending choice "JP" of group "Auto" in profile 1: no member to save`) {
		t.Fatalf("log = %q", logged.String())
	}
	if saved, ok := p.savedOf(1, "Auto"); !ok || saved.Member != "US" || len(j.state.PendingSelectionSync) != 0 {
		t.Fatalf("auto %+v, journal %+v", saved, j.state.PendingSelectionSync)
	}
}

// T4b: killed after the engine switched and before anything was saved, the
// choice is lost and the earlier one stays.
func TestKilledBeforeTheSaveLosesOnlyTheNewChoice(t *testing.T) {
	j, p := &memoryJournal{}, &fakePersister{saved: map[string]SelectionIntent{"1:Main": {Member: "HK"}}}
	f := &fakeEngine{}
	c := openTx(t, j, f, p)
	start := startTx(t, c)
	f.selectFault = func(string) (bool, error) { kill(j, p, false); return true, nil }
	execute(t, c, txCommand("select", "killed", start.Generation, Payload{Group: "Main", Member: "JP"}))
	journal, saved := onDisk(j, p)
	if len(journal) != 0 || saved["1:Main"].Member != "HK" {
		t.Fatalf("journal %+v, catalog %+v", journal, saved)
	}
}

// T4c: killed after the new choice was written and before finish saved the
// journal, no older pending entry is left to overwrite it.
func TestKilledAfterTheNewWriteLeavesNoOlderPending(t *testing.T) {
	j, f, p := &memoryJournal{}, &fakeEngine{}, &fakePersister{}
	c := openTx(t, j, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	p.afterWrite = func(_, member string) {
		if member == "HK" {
			kill(j, p, true)
		}
	}
	execute(t, c, txCommand("select", "killed", got.Generation, Payload{Group: "Main", Member: "HK"}))
	journal, saved := onDisk(j, p)
	if len(journal) != 0 || saved["1:Main"].Member != "HK" {
		t.Fatalf("journal %+v, catalog %+v", journal, saved)
	}
}

// T4f: killed after the pending JP was settled and before the engine took
// HK, the catalog holds JP: the confirmed choice survives.
func TestKilledAfterTheSettleKeepsTheConfirmedChoice(t *testing.T) {
	j, f, p := &memoryJournal{}, &fakeEngine{}, &fakePersister{saved: map[string]SelectionIntent{"1:Main": {Member: "US"}}}
	c := openTx(t, j, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	f.selectFault = func(string) (bool, error) { kill(j, p, false); return true, nil }
	execute(t, c, txCommand("select", "killed", got.Generation, Payload{Group: "Main", Member: "HK"}))
	journal, saved := onDisk(j, p)
	if len(journal) != 0 || saved["1:Main"].Member != "JP" {
		t.Fatalf("journal %+v, catalog %+v", journal, saved)
	}
}

// T3c: a pending choice written to the catalog whose removal never reached
// the journal is written again at the next start with the same value, and
// then dropped, so it cannot outlive a later choice.
func TestASettledEntryLeftInTheJournalIsHarmless(t *testing.T) {
	j, f, p := &memoryJournal{}, &fakeEngine{}, &fakePersister{}
	c := openTx(t, j, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	p.afterWrite = func(string, string) { p.afterWrite = nil; kill(j, p, true) }
	execute(t, c, txCommand("select", "killed", got.Generation, Payload{Group: "Main", Member: "HK"}))
	journal, saved := onDisk(j, p)
	if journal["1:Main"].Intent.Member != "JP" || saved["1:Main"].Member != "JP" {
		t.Fatalf("journal %+v, catalog %+v", journal, saved)
	}
	p.mu.Lock()
	p.frozen = false
	p.mu.Unlock()
	again := openTx(t, &memoryJournal{state: j.state}, &fakeEngine{}, p)
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "JP" || len(pending(again)) != 0 {
		t.Fatalf("restart settled %+v, kept %+v", saved, pending(again))
	}
	if want := []string{"1:Main=JP", "1:Main=JP"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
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

// P1-02: a path choice of a group with a pending choice is saved even when
// the engine already shows it, so the older pending choice never replaces
// it in the catalog or at a restart.
func TestAPathChoiceTheEngineShowsStillSettlesThePendingOne(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	f.mu.Lock()
	f.active.Selections["Main"] = SelectionIntent{Member: "HK"} // changed outside MimoX
	f.mu.Unlock()
	got = execute(t, c, txCommand("select", "path-hk", got.Generation, Payload{Group: "Main", Member: "HK", Path: true}))
	if got.Status != Succeeded || len(pending(c)) != 0 || got.Active.Selections["Main"] != "HK" {
		t.Fatalf("path select = %+v %+v, pending %+v", got, got.Failure, pending(c))
	}
	if want := []string{"1:Main=JP", "1:Main=HK"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
}

// P1-01: a runtime proxy chosen while the catalog cannot save it is
// journaled as a runtime proxy with its one provider, or with none when two
// hold the name, and a restart from that journal replays it that way, so
// the replay checks its provider as it would for a saved choice.
func TestAPendingRuntimeChoiceKeepsItsIdentityAcrossARestart(t *testing.T) {
	for name, tc := range map[string]struct {
		providers map[string][]string
		want      SelectionIntent
	}{
		"one provider holds it": {map[string][]string{"a": {"JP"}, "c": {"US"}}, SelectionIntent{Member: "JP", Runtime: true, Provider: "a"}},
		"two providers hold it": {map[string][]string{"a": {"JP"}, "c": {"JP"}}, SelectionIntent{Member: "JP", Runtime: true}},
	} {
		t.Run(name, func(t *testing.T) {
			p := &fakePersister{runtime: []string{"JP"}}
			var replayed SelectionIntent
			open := func(j *memoryJournal) *Coordinator {
				f := &fakeEngine{providers: tc.providers, activate: func(_ context.Context, d Deployment) error {
					replayed = d.Selections["Main"]
					return nil
				}}
				c, err := Open(t.Context(), j, f, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
					func(ctx context.Context, id int64) (Candidate, error) {
						return Candidate{ProfileID: id, PlanID: "A", Identity: DeploymentIdentity{GroupProviders: map[string][]string{"Main": {"a", "c"}}}}, ctx.Err()
					}, p)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = c.Shutdown(context.Background()) })
				return c
			}
			c := open(&memoryJournal{})
			leavePending(t, c, p, startTx(t, c).Generation, "Main", "JP")
			// What the journal holds on disk, read back by a new process.
			data, err := json.Marshal(pending(c)["1:Main"])
			if err != nil {
				t.Fatal(err)
			}
			var entry PendingSelectionEntry
			if err := json.Unmarshal(data, &entry); err != nil || entry.Intent != tc.want {
				t.Fatalf("journaled %+v, %v; want %+v", entry.Intent, err, tc.want)
			}
			p.failWrites(errors.New("database is locked"))
			c = open(&memoryJournal{state: State{PendingSelectionSync: map[string]PendingSelectionEntry{"1:Main": entry}}})
			startTx(t, c)
			if replayed != tc.want {
				t.Fatalf("restart replayed %+v, want %+v", replayed, tc.want)
			}
			wantWarning := tc.want.Warning("Main", "PendingSelectionUnsynced", "catalog_unavailable")
			if !slices.ContainsFunc(c.readState().Active.CompileWarnings, func(w SelectionWarning) bool { return reflect.DeepEqual(w, wantWarning) }) {
				t.Fatalf("warnings = %+v, want %+v", c.readState().Active.CompileWarnings, wantWarning)
			}
		})
	}
}

// A confirmed runtime choice stays one in the running deployment, through
// later commands on other groups too, so a rollback to that deployment
// replays it with its provider check rather than by name.
// openRuntime runs a session whose Main and Region groups take the runtime
// proxies JP (only provider "a" holds it) and US (only "c").
func openRuntime(t *testing.T, f *fakeEngine) *Coordinator {
	t.Helper()
	f.providers = map[string][]string{"a": {"JP"}, "c": {"US"}}
	providers := map[string][]string{"Main": {"a", "c"}, "Region": {"a", "c"}}
	c, err := Open(t.Context(), &memoryJournal{}, f, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			return Candidate{ProfileID: id, PlanID: "A", Identity: DeploymentIdentity{GroupProviders: providers}}, ctx.Err()
		}, &fakePersister{runtime: []string{"JP", "US"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Shutdown(context.Background()) })
	return c
}

// jpFromA is the runtime choice of JP from provider "a".
var jpFromA = SelectionIntent{Member: "JP", Runtime: true, Provider: "a"}

// selectJP starts the session and chooses JP for Main.
func selectJP(t *testing.T, c *Coordinator) Receipt {
	t.Helper()
	got := execute(t, c, txCommand("select", "jp", startTx(t, c).Generation, Payload{Group: "Main", Member: "JP"}))
	if active := c.readState().Active; got.Status != Succeeded || active.Selections["Main"] != jpFromA {
		t.Fatalf("after the select: %+v %+v", got, active.Selections)
	}
	return got
}

func TestTheRunningDeploymentKeepsARuntimeChoice(t *testing.T) {
	c := openRuntime(t, &fakeEngine{types: map[string]string{"Other": "Selector"}})
	got := execute(t, c, txCommand("select", "other", selectJP(t, c).Generation, Payload{Group: "Other", Member: "HK"}))
	if active := c.readState().Active; got.Status != Succeeded || active.Selections["Main"] != jpFromA {
		t.Fatalf("after another group's select: %+v %+v", got, active.Selections)
	}
}

// A choice of another group the engine refuses is settled with what the
// engine runs; Main's runtime choice keeps its provider, so a rollback
// still checks it.
func TestAFailedChoiceOfAnotherGroupKeepsARuntimeChoice(t *testing.T) {
	f := &fakeEngine{types: map[string]string{"Other": "Selector"}}
	c := openRuntime(t, f)
	gen := selectJP(t, c).Generation
	f.selectFault = func(group string) (bool, error) { return false, errors.New("refused") }
	got := execute(t, c, txCommand("select", "other", gen, Payload{Group: "Other", Member: "HK"}))
	if active := c.readState().Active; got.Status != Failed || got.Failure.Code != "SelectionFailed" || active.Selections["Main"] != jpFromA {
		t.Fatalf("after the refused select: %+v %+v", got, active.Selections)
	}
}

// A stop the engine survives keeps the running deployment, and with it the
// identity of its runtime choice.
func TestAFailedStopKeepsARuntimeChoice(t *testing.T) {
	f := &fakeEngine{}
	c := openRuntime(t, f)
	gen := selectJP(t, c).Generation
	f.stopErr = errors.New("still running")
	got := execute(t, c, txCommand("stop", "stop", gen, Payload{}))
	if active := c.readState().Active; got.Status != Failed || got.Failure.Code != "StopFailed" || active == nil || active.Selections["Main"] != jpFromA {
		t.Fatalf("after the failed stop: %+v %+v", got, active)
	}
}

// A path select that fails on its outer group keeps the inner group the
// engine already switched, with the identity this request chose it by.
func TestAPathThatFailsHalfwayKeepsTheIdentityOfWhatItSet(t *testing.T) {
	f := &fakeEngine{members: map[string][]string{"Main": {"DIRECT", "Region"}, "Region": {"JP", "US"}}}
	c := openRuntime(t, f)
	gen := startTx(t, c).Generation
	f.selectFault = func(group string) (bool, error) {
		if group == "Main" {
			return false, errors.New("refused")
		}
		return true, nil
	}
	got := execute(t, c, txCommand("select", "jp", gen, Payload{Group: "Main", Member: "JP", Path: true}))
	if active := c.readState().Active; got.Status != Failed || active.Selections["Region"] != jpFromA {
		t.Fatalf("after the half path: %+v %+v", got, active.Selections)
	}
}

// A reconcile that applies one waiting choice and fails on the next runs the
// first one: it keeps the provider it waited for.
func TestAReconcileThatFailsHalfwayKeepsTheIdentityOfWhatItApplied(t *testing.T) {
	f := &fakeEngine{types: map[string]string{"Region": "Selector"}}
	c := openRuntime(t, f)
	gen := startTx(t, c).Generation
	f.reconcile = func() (ActivateResult, error) {
		if err := f.Select(t.Context(), "Main", "JP"); err != nil {
			return ActivateResult{}, err
		}
		return ActivateResult{AppliedSelections: map[string]SelectionIntent{"Main": jpFromA}}, errors.New("Region refused")
	}
	got := execute(t, c, txCommand("reconcile_providers", "reconcile", gen, Payload{}))
	if active := c.readState().Active; got.Status != Failed || got.Failure.Code != "ProviderReconcileFailed" || active.Selections["Main"] != jpFromA {
		t.Fatalf("after the failed reconcile: %+v %+v", got, active.Selections)
	}
}
