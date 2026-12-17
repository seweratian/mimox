package session

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func pathEngine() *fakeEngine {
	return &fakeEngine{
		types: map[string]string{"Auto": "URLTest", "Balance": "LoadBalance"},
		members: map[string][]string{
			"Main":    {"DIRECT", "Region", "Auto", "Balance"},
			"Region":  {"US", "JP"},
			"Auto":    {"HK", "SG"},
			"Balance": {"KR"},
		},
	}
}

// T8: a path select switches every group on the path, inner first, saves
// each and reports them; an automatic group on the path is pinned.
func TestPathSelectSwitchesEveryGroupOnThePath(t *testing.T) {
	f, p := pathEngine(), &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "jp", start.Generation, Payload{Group: "Main", Member: "JP", Path: true}))
	if got.Status != Succeeded || !slices.Equal(got.Changed, []string{"Region", "Main"}) || got.Active.Selections["Main"] != "Region" || got.Active.Selections["Region"] != "JP" {
		t.Fatalf("path select = %+v %+v", got, got.Failure)
	}
	if want := []string{"1:Region=JP", "1:Main=Region"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
	got = execute(t, c, txCommand("select", "sg", got.Generation, Payload{Group: "Main", Member: "SG", Path: true}))
	if saved, _ := p.savedOf(1, "Auto"); got.Status != Succeeded || saved != (SelectionIntent{Member: "SG", Fixed: true}) || !slices.Equal(got.Changed, []string{"Auto", "Main"}) {
		t.Fatalf("pinned %+v, receipt %+v", saved, got)
	}
}

// T8b/T12c: a node that is a direct member of the primary group, even when
// a region group holds it too, takes a single PUT on the primary group.
func TestPathSelectOfADirectMemberIsOnePut(t *testing.T) {
	var puts []string
	f := &fakeEngine{members: map[string][]string{"Main": {"DIRECT", "Region", "JP"}, "Region": {"JP"}},
		selectFault: func(group string) (bool, error) { puts = append(puts, group); return true, nil }}
	c := openTx(t, &memoryJournal{}, f, &fakePersister{})
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "jp", start.Generation, Payload{Group: "Main", Member: "JP", Path: true}))
	if got.Status != Succeeded || !slices.Equal(puts, []string{"Main"}) || !slices.Equal(got.Changed, []string{"Main"}) {
		t.Fatalf("puts %v, receipt %+v %+v", puts, got, got.Failure)
	}
}

// T8: a group already on the right member is left alone.
func TestPathSelectSkipsGroupsAlreadySet(t *testing.T) {
	f, p := pathEngine(), &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	got := execute(t, c, txCommand("select", "region", start.Generation, Payload{Group: "Region", Member: "JP"}))
	got = execute(t, c, txCommand("select", "jp", got.Generation, Payload{Group: "Main", Member: "JP", Path: true}))
	if got.Status != Succeeded || !slices.Equal(got.Changed, []string{"Main"}) {
		t.Fatalf("path select = %+v %+v", got, got.Failure)
	}
}

// A node only a load balance group holds, or none at all, is not
// reachable, and nothing changes.
func TestPathSelectRefusesWhatItCannotReach(t *testing.T) {
	f, p := pathEngine(), &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	for _, leaf := range []string{"KR", "Mars"} {
		got := execute(t, c, txCommand("select", leaf, start.Generation, Payload{Group: "Main", Member: leaf, Path: true}))
		if got.Status != Failed || got.Failure.Code != "NotReachable" || len(got.Changed) != 0 || len(p.writes) != 0 {
			t.Fatalf("%s = %+v %+v", leaf, got, got.Failure)
		}
		start = got
	}
}

// T8d: when a later group fails, the groups already changed stay changed,
// are saved and reported, and nothing is rolled back.
func TestPathSelectKeepsWhatChangedBeforeAFailure(t *testing.T) {
	f, p := pathEngine(), &fakePersister{}
	c := openTx(t, &memoryJournal{}, f, p)
	start := startTx(t, c)
	f.selectFault = func(group string) (bool, error) {
		if group == "Main" {
			return false, errors.New("engine refused")
		}
		return true, nil
	}
	got := execute(t, c, txCommand("select", "jp", start.Generation, Payload{Group: "Main", Member: "JP", Path: true}))
	if got.Status != Failed || !slices.Equal(got.Changed, []string{"Region"}) || got.Active.Selections["Region"] != "JP" {
		t.Fatalf("partial path = %+v %+v", got, got.Failure)
	}
	if want := []string{"1:Region=JP"}; !slices.Equal(p.writes, want) {
		t.Fatalf("writes = %v, want %v", p.writes, want)
	}
}

// A path is only taken by select.
func TestPathIsOnlyForSelect(t *testing.T) {
	c := openTx(t, &memoryJournal{}, pathEngine(), &fakePersister{})
	start := startTx(t, c)
	_, err := c.Submit(t.Context(), txCommand("unpin", "unpin", start.Generation, Payload{Group: "Auto", Path: true}))
	if err == nil {
		t.Fatal("unpin took a path")
	}
}

// T9b: the globe's path through these groups, the url-test group on it
// pinned. compiler.TestPreferredExitTakesTheGlobesPath gives the preferred
// node the same groups and expects the same choices.
func TestGlobePathPinsTheAutoGroups(t *testing.T) {
	selectors := map[string][]string{"Main": {"DIRECT", "Asia", "Region"}, "Asia": {"Fast", "HK"}, "Region": {"Japan", "US"}}
	autos := map[string][]string{"Fast": {"JP-1", "HK-1"}, "Japan": {"JP-1"}}
	obs := Observation{Groups: map[string]ObservedGroup{}}
	for name, all := range selectors {
		obs.Groups[name] = ObservedGroup{Type: "Selector", All: all}
	}
	for name, all := range autos {
		obs.Groups[name] = ObservedGroup{Type: "URLTest", All: all}
	}
	steps, _, err := selectionSteps(obs, Request{Command: "select", Payload: Payload{Group: "Main", Member: "JP-1", Path: true}})
	if err != nil {
		t.Fatal(err)
	}
	globe := map[string]SelectionIntent{}
	for _, step := range steps {
		globe[step.Group] = SelectionIntent{Member: step.Member, Fixed: obs.Groups[step.Group].Type != "Selector"}
	}
	want := map[string]SelectionIntent{"Fast": {Member: "JP-1", Fixed: true}, "Asia": {Member: "Fast"}, "Main": {Member: "Asia"}}
	if !reflect.DeepEqual(globe, want) {
		t.Fatalf("globe = %v, want %v", globe, want)
	}
}
