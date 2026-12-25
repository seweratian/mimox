package session

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/seweratian/mimox/controlplane/selectpath"
)

func member(name string) json.RawMessage {
	raw, _ := json.Marshal(name)
	return raw
}

// T5: the running profile, and the target of a start in progress, change
// only through a session select; the catalog is left alone.
func TestWritePreferenceRefusesTheRunningProfile(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	err := c.WritePreference(t.Context(), 1, "Main", member("JP"), false)
	assertCode(t, err, "UseSessionSelect")
	if err := c.WritePreference(t.Context(), 2, "Main", member("JP"), false); err != nil {
		t.Fatalf("another profile: %v", err)
	}
	// A switch to profile 2 that is still running holds profile 2 as well.
	release := make(chan struct{})
	entered := make(chan struct{})
	f.prepare = func(context.Context, Candidate) error {
		close(entered)
		<-release
		return nil
	}
	req := txCommand("switch", "to-2", start.Generation, Payload{ProfileID: 2})
	if _, err := c.Submit(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	<-entered
	err = c.WritePreference(t.Context(), 2, "Main", member("HK"), false)
	close(release)
	assertCode(t, err, "UseSessionSelect")
	result(t, c, req)
	if want := []string{"2:Main=JP"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
}

// T6/T6b/T7/T7b: an offline write first settles the group's pending choice;
// a later offline value or delete wins over it; a delete needs no group;
// a failed new write keeps the settled value and says so.
func TestWritePreferenceSettlesThePendingChoiceFirst(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	execute(t, c, txCommand("stop", "stop", got.Generation, Payload{}))
	if err := c.WritePreference(t.Context(), 1, "Main", member("HK"), false); err != nil {
		t.Fatal(err)
	}
	if want := []string{"1:Main=JP", "1:Main=HK"}; !slices.Equal(p.writes, want) || len(pending(c)) != 0 {
		t.Fatalf("writes = %v, pending %+v", p.writes, pending(c))
	}
	if err := c.WritePreference(t.Context(), 1, "Main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.savedOf(1, "Main"); ok {
		t.Fatal("the delete left a choice")
	}
	if err := c.WritePreference(t.Context(), 1, "Gone", nil, false); err != nil {
		t.Fatalf("delete of a gone group: %v", err)
	}

	// T6b: the pending choice settles, the new value cannot be written.
	got = execute(t, c, txCommand("start", "start-2", c.readState().Generation, Payload{ProfileID: 1}))
	got = leavePending(t, c, p, got.Generation, "Main", "US")
	execute(t, c, txCommand("stop", "stop-2", got.Generation, Payload{}))
	p.writeErr = func(int64, string) error {
		p.writeErr = func(int64, string) error { return errors.New("database is locked") }
		return nil
	}
	err := c.WritePreference(t.Context(), 1, "Main", member("HK"), false)
	assertCode(t, err, "CatalogWriteFailed")
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "US" || len(pending(c)) != 0 {
		t.Fatalf("catalog %+v, pending %+v", saved, pending(c))
	}
}

// An offline write behind a pending choice the catalog cannot take now is
// refused, and both stay as they were.
func TestWritePreferenceBehindAnUnresolvedPendingChoice(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	execute(t, c, txCommand("stop", "stop", got.Generation, Payload{}))
	p.failWrites(errors.New("database is locked"))
	err := c.WritePreference(t.Context(), 1, "Main", member("HK"), false)
	assertCode(t, err, "PendingSelectionUnresolved")
	if pending(c)["1:Main"].Intent.Member != "JP" || len(p.writes) != 0 {
		t.Fatalf("pending %+v, writes %v", pending(c), p.writes)
	}
}

// T16: stop and repairCapture never settle pending choices.
func TestStopLeavesPendingChoicesAlone(t *testing.T) {
	f, p := &fakeEngine{}, &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := leavePending(t, c, p, start.Generation, "Main", "JP")
	got = execute(t, c, txCommand("stop", "stop", got.Generation, Payload{}))
	execute(t, c, txCommand("repairSystemProxy", "repair", got.Generation, Payload{Action: "keepCurrent"}))
	if len(p.writes) != 0 || pending(c)["1:Main"].Intent.Member != "JP" {
		t.Fatalf("writes %v, pending %+v", p.writes, pending(c))
	}
}

// T8f/T8g: every group on a path settles its own pending choice just before
// it changes. When the second group's switch fails, the first group's new
// choice is saved, the second's old choice is settled and the third's is
// left as it was; a failed save of one group leaves only that group pending.
func TestPathSelectSettlesEachGroupInTurn(t *testing.T) {
	f := &fakeEngine{members: map[string][]string{
		"Main":  {"DIRECT", "Asia"},
		"Asia":  {"US", "Japan"},
		"Japan": {"JP-1", "JP-2"},
	}}
	j, p := &memoryJournal{}, &fakePersister{}
	c := openTx(t, j, f, p)
	got := startTx(t, c)
	for _, step := range []selectpath.Step{{Group: "Japan", Member: "JP-1"}, {Group: "Asia", Member: "US"}, {Group: "Main", Member: "DIRECT"}} {
		got = leavePending(t, c, p, got.Generation, step.Group, step.Member)
	}
	f.selectFault = func(group string) (bool, error) {
		if group == "Asia" {
			return false, errors.New("engine refused")
		}
		return true, nil
	}
	got = execute(t, c, txCommand("select", "jp2", got.Generation, Payload{Group: "Main", Member: "JP-2", Path: true}))
	if got.Status != Failed || !slices.Equal(got.Changed, []string{"Japan"}) {
		t.Fatalf("path = %+v %+v", got, got.Failure)
	}
	if want := []string{"1:Japan=JP-1", "1:Japan=JP-2", "1:Asia=US"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
	if keys := slices.Sorted(maps.Keys(pending(c))); !slices.Equal(keys, []string{"1:Main"}) {
		t.Fatalf("pending = %v", keys)
	}

	// T8g: the second group's save fails; only it is left pending.
	f.selectFault = nil
	p.writeErr = func(_ int64, group string) error {
		if group == "Asia" {
			return errors.New("database is locked")
		}
		return nil
	}
	got = execute(t, c, txCommand("select", "jp1", got.Generation, Payload{Group: "Main", Member: "JP-1", Path: true}))
	if got.Status != Failed || got.Failure.Code != "CatalogPersistFailed" || !slices.Equal(got.Changed, []string{"Japan", "Asia", "Main"}) {
		t.Fatalf("path = %+v %+v", got, got.Failure)
	}
	if keys := slices.Sorted(maps.Keys(pending(c))); !slices.Equal(keys, []string{"1:Asia"}) || pending(c)["1:Asia"].Intent.Member != "Japan" {
		t.Fatalf("pending = %+v", pending(c))
	}
	if saved, _ := p.savedOf(1, "Main"); saved.Member != "Asia" {
		t.Fatalf("Main = %+v", saved)
	}
}

// T11/T10b: a proxy of a group that draws from providers is saved with the
// providers that hold it, read from the engine at the time; when they
// cannot be read, or one of them has not loaded yet, with none.
func TestSelectRecordsTheProvidersThatHoldTheProxy(t *testing.T) {
	f := &fakeEngine{providers: map[string][]string{"a": {"JP"}, "b": {"HK", "JP"}, "c": {"US"}, "d": {"HK"}}, types: map[string]string{"Other": "Selector"}}
	p := &fakePersister{}
	c, err := Open(t.Context(), &memoryJournal{}, f, func(ctx context.Context) (int64, error) { return 0, ctx.Err() },
		func(ctx context.Context, id int64) (Candidate, error) {
			return Candidate{ProfileID: id, PlanID: "A", Identity: DeploymentIdentity{GroupProviders: map[string][]string{"Main": {"a", "c"}, "Other": {"b", "d"}}}}, ctx.Err()
		}, p, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Shutdown(context.Background()) })
	got := startTx(t, c)
	got = execute(t, c, txCommand("select", "jp", got.Generation, Payload{Group: "Main", Member: "JP"}))
	if got.Status != Succeeded || !slices.Equal(p.sources["Main"], []string{"a"}) {
		t.Fatalf("select = %+v, sources %v", got, p.sources)
	}
	f.mu.Lock()
	f.providersErr = errors.New("controller busy")
	f.mu.Unlock()
	got = execute(t, c, txCommand("select", "us", got.Generation, Payload{Group: "Main", Member: "US"}))
	if got.Status != Succeeded || p.sources["Main"] != nil {
		t.Fatalf("select = %+v, sources %v", got, p.sources)
	}
	// DIRECT is held by no provider.
	f.mu.Lock()
	f.providersErr = nil
	f.mu.Unlock()
	got = execute(t, c, txCommand("select", "direct", got.Generation, Payload{Group: "Main", Member: "DIRECT"}))
	if p.sources["Main"] != nil {
		t.Fatalf("sources for DIRECT = %v", p.sources["Main"])
	}
	// T10: HK is in two of Other's providers, so it is saved with both and
	// the deployment warns; a later choice clears the warning.
	got = execute(t, c, txCommand("select", "hk", got.Generation, Payload{Group: "Other", Member: "HK"}))
	want := []SelectionWarning{{Group: "Other", Member: "HK", Code: "AmbiguousRuntimeMember", Reason: "ambiguous"}}
	if got.Status != Succeeded || !slices.Equal(p.sources["Other"], []string{"b", "d"}) || !reflect.DeepEqual(got.Active.SelectionWarnings, want) {
		t.Fatalf("select = %+v, sources %v", got.Active, p.sources)
	}
	got = execute(t, c, txCommand("select", "direct2", got.Generation, Payload{Group: "Other", Member: "DIRECT"}))
	if len(got.Active.SelectionWarnings) != 0 {
		t.Fatalf("warnings after a new choice = %+v", got.Active.SelectionWarnings)
	}
	// T10b: while d has delivered nothing, HK is only seen in b, which does
	// not make b its one source.
	f.mu.Lock()
	f.providers["d"] = nil
	f.mu.Unlock()
	got = execute(t, c, txCommand("select", "hk2", got.Generation, Payload{Group: "Other", Member: "HK"}))
	if got.Status != Succeeded || p.sources["Other"] != nil || len(got.Active.SelectionWarnings) != 0 {
		t.Fatalf("select with d still loading = %+v, sources %v", got.Active, p.sources)
	}
}
