package session

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

// T8: the shortest path, innermost first; of two paths of the same length
// the one through the earlier member wins; a diamond and a cycle end.
func TestPathToFindsTheShortestPath(t *testing.T) {
	members := map[string][]string{
		"Main":   {"DIRECT", "Asia", "Region"},
		"Asia":   {"Japan", "HK"},
		"Region": {"Japan", "US"},
		"Japan":  {"Main", "JP-1", "JP-2"},
	}
	for _, tc := range []struct {
		leaf string
		want []pathStep
	}{
		{"DIRECT", []pathStep{{"Main", "DIRECT"}}},
		{"US", []pathStep{{"Region", "US"}, {"Main", "Region"}}},
		// Japan is reached through Asia, the earlier member of Main.
		{"JP-2", []pathStep{{"Japan", "JP-2"}, {"Asia", "Japan"}, {"Main", "Asia"}}},
	} {
		got, ok := pathTo(members, "Main", tc.leaf)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("pathTo(%s) = %v %v, want %v", tc.leaf, got, ok, tc.want)
		}
	}
	// A direct member beats a deeper one of the same name.
	shallow := map[string][]string{"Main": {"Region", "JP"}, "Region": {"JP"}}
	if got, _ := pathTo(shallow, "Main", "JP"); !reflect.DeepEqual(got, []pathStep{{"Main", "JP"}}) {
		t.Errorf("shallow = %v", got)
	}
	for _, leaf := range []string{"SG", ""} {
		if got, ok := pathTo(members, "Main", leaf); ok {
			t.Errorf("pathTo(%q) = %v", leaf, got)
		}
	}
	if _, ok := pathTo(members, "Nowhere", "US"); ok {
		t.Error("a root that is not a group found a path")
	}
}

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

// T8b: a path select switches every group on the path, inner first, saves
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

// T8c: a group already on the right member is left alone.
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

// T8d: a node only a load balance group holds, or none at all, is not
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

// T8f: when a later group fails, the groups already changed stay changed,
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

// T8g: path is only taken by select.
func TestPathIsOnlyForSelect(t *testing.T) {
	c := openTx(t, &memoryJournal{}, pathEngine(), &fakePersister{})
	start := startTx(t, c)
	_, err := c.Submit(t.Context(), txCommand("unpin", "unpin", start.Generation, Payload{Group: "Auto", Path: true}))
	if err == nil {
		t.Fatal("unpin took a path")
	}
}
