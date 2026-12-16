package session

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// PreferExit sets every Selector on the shortest path from the primary
// group to the picked node, and nothing off it.
func TestPreferExitWalksTheShortestSelectorPath(t *testing.T) {
	plan := Candidate{PrimaryGroup: "Main", PreferredNode: "JP", SelectorOptions: map[string][]string{"Main": {"DIRECT", "Region"}, "Region": {"Main", "US", "JP"}}, Selections: map[string]SelectionIntent{"Video": {Member: "DIRECT"}}}
	plan.PreferExit()
	want := map[string]SelectionIntent{"Video": {Member: "DIRECT"}, "Region": {Member: "JP"}, "Main": {Member: "Region"}}
	if !reflect.DeepEqual(plan.Selections, want) || len(plan.Warnings) != 0 {
		t.Fatalf("PreferExit = %+v, warnings %+v", plan.Selections, plan.Warnings)
	}
	plan = Candidate{PrimaryGroup: "Main", PreferredNode: "SG", SelectorOptions: map[string][]string{"Main": {"DIRECT", "Region"}, "Region": {"US"}}}
	plan.PreferExit()
	if len(plan.Selections) != 0 || !reflect.DeepEqual(plan.Warnings, []SelectionWarning{{Group: "Main", Member: "SG", Code: "PreferredNodeUnapplied", Reason: "not_reachable"}}) {
		t.Fatalf("unreachable PreferExit = %+v, warnings %+v", plan.Selections, plan.Warnings)
	}
}

func TestPreferExitPreservesLeadingDirectWhenNoPreferredNode(t *testing.T) {
	plan := Candidate{
		PrimaryGroup:    "♻️ 手动切换",
		SelectorOptions: map[string][]string{"♻️ 手动切换": {"DIRECT", "HK-1", "JP-1"}},
	}
	plan.PreferExit()
	if len(plan.Selections) != 0 {
		t.Fatalf("PreferExit must not skip leading DIRECT when PreferredNode is empty, got %+v", plan.Selections)
	}
}

func TestDeployObeysLatestCatalogAndRollbackRestoresPrevious(t *testing.T) {
	journal := &memoryJournal{}
	engine := &fakeEngine{}
	planSeq := 0
	var nextSelections map[string]SelectionIntent
	planner := func(_ context.Context, _ int64) (Candidate, error) {
		planSeq++
		id := []string{"A", "B", "C"}[planSeq-1]
		return Candidate{
			PlanID:          id,
			PrimaryGroup:    "Main",
			SelectorOptions: map[string][]string{"Main": {"DIRECT", "HK", "JP"}},
			Selections:      nextSelections,
		}, nil
	}
	epoch := func(context.Context) (int64, error) { return 1, nil }
	coord, err := Open(t.Context(), journal, engine, epoch, planner, &fakePersister{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })

	runCmd := func(req Request) Receipt {
		t.Helper()
		if _, err := coord.Submit(t.Context(), req); err != nil {
			t.Fatalf("submit %s: %v", req.RequestID, err)
		}
		return result(t, coord, req)
	}

	// 1. Start with explicit Catalog selection Main=HK.
	nextSelections = map[string]SelectionIntent{"Main": {Member: "HK"}}
	r1 := runCmd(Request{ClientID: "c", RequestID: "1", CatalogEpoch: 1, Command: "start", Payload: Payload{ProfileID: 7}})
	if r1.Status != Succeeded || r1.Active == nil || r1.Active.Selections["Main"] != "HK" {
		t.Fatalf("start failed: %+v", r1)
	}

	// 2. Switch same profile after Catalog cleared Main selection:
	// must obey latest Catalog (empty Selections) rather than implicitly carrying over HK.
	nextSelections = map[string]SelectionIntent{}
	r2 := runCmd(Request{ClientID: "c", RequestID: "2", CatalogEpoch: 1, ExpectedGeneration: r1.Generation, Command: "switch", Payload: Payload{ProfileID: 7}})
	// The engine keeps a Selector's native default; MimoX replays no choice.
	if r2.Status != Succeeded || r2.Active == nil || r2.Active.Selections["Main"] != "" {
		t.Fatalf("switch carried over stale selection instead of obeying Catalog: %+v", r2.Active)
	}

	// 3. Re-select JP live, then trigger a failing switch (Activate fails on C):
	// rollback must restore previous deployment B's actual state (Main=JP).
	r3 := runCmd(Request{ClientID: "c", RequestID: "3", CatalogEpoch: 1, ExpectedGeneration: r2.Generation, Command: "select", Payload: Payload{Group: "Main", Member: "JP"}})
	if r3.Status != Succeeded || r3.Active == nil || r3.Active.Selections["Main"] != "JP" {
		t.Fatalf("live select failed: %+v", r3)
	}
	engine.activate = func(_ context.Context, d Deployment) error {
		if d.PlanID == "C" {
			return errors.New("boom on C")
		}
		return nil
	}
	nextSelections = map[string]SelectionIntent{"Main": {Member: "HK"}}
	r4 := runCmd(Request{ClientID: "c", RequestID: "4", CatalogEpoch: 1, ExpectedGeneration: r3.Generation, Command: "switch", Payload: Payload{ProfileID: 7}})
	if r4.Status != Failed || r4.Active == nil || r4.Active.ID != r3.Active.ID || r4.Active.Selections["Main"] != "JP" {
		t.Fatalf("rollback did not restore previous deployment state: %+v", r4)
	}
}
