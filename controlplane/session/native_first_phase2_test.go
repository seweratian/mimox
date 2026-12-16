package session

import (
	"reflect"
	"testing"
)

func TestPhase2OrderProxyGroups(t *testing.T) {
	groups := []ProxyGroup{
		{Name: "GLOBAL", Type: "Selector"},
		{Name: "B-Group", Type: "URLTest"},
		{Name: "A-Group", Type: "Selector"},
		{Name: "Extra-Runtime", Type: "Selector"},
		{Name: "Z-Group", Type: "LoadBalance"},
	}
	order := []string{"Z-Group", "A-Group", "B-Group"}
	got := OrderProxyGroups(groups, order)
	want := []string{"Z-Group", "A-Group", "B-Group", "Extra-Runtime", "GLOBAL"}
	names := make([]string, 0, len(got))
	for _, g := range got {
		names = append(names, g.Name)
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("OrderProxyGroups = %v, want %v", names, want)
	}

	// User-declared GLOBAL keeps its declared position instead of being pushed to the end.
	userGlobalOrder := []string{"GLOBAL", "Z-Group", "A-Group", "B-Group"}
	got2 := OrderProxyGroups(groups, userGlobalOrder)
	want2 := []string{"GLOBAL", "Z-Group", "A-Group", "B-Group", "Extra-Runtime"}
	names2 := make([]string, 0, len(got2))
	for _, g := range got2 {
		names2 = append(names2, g.Name)
	}
	if !reflect.DeepEqual(names2, want2) {
		t.Fatalf("OrderProxyGroups (declared GLOBAL) = %v, want %v", names2, want2)
	}
}

// PreferExit applies what the compiler chose for the preferred node over
// the saved choices, or only its warning; with nothing chosen it leaves
// every saved choice, a leading DIRECT included, as it is.
func TestPhase2PreferExitAppliesTheCompilersChoices(t *testing.T) {
	c := Candidate{PreferredNode: "JP", Selections: map[string]SelectionIntent{"Video": {Member: "DIRECT"}, "Main": {Member: "DIRECT"}},
		PreferredSelections: map[string]SelectionIntent{"Region": {Member: "JP"}, "Main": {Member: "Region"}}}
	c.PreferExit()
	want := map[string]SelectionIntent{"Video": {Member: "DIRECT"}, "Region": {Member: "JP"}, "Main": {Member: "Region"}}
	if !reflect.DeepEqual(c.Selections, want) || len(c.Warnings) != 0 {
		t.Fatalf("PreferExit = %v, warnings %+v", c.Selections, c.Warnings)
	}
	warning := SelectionWarning{Group: "Main", Member: "SG", Code: "PreferredNodeUnapplied", Reason: "not_reachable"}
	c = Candidate{PreferredNode: "SG", PreferredWarning: &warning, Selections: map[string]SelectionIntent{"Main": {Member: "DIRECT"}}}
	c.PreferExit()
	if !reflect.DeepEqual(c.Selections, map[string]SelectionIntent{"Main": {Member: "DIRECT"}}) || !reflect.DeepEqual(c.Warnings, []SelectionWarning{warning}) {
		t.Fatalf("unapplied PreferExit = %v, warnings %+v", c.Selections, c.Warnings)
	}
	c = Candidate{PrimaryGroup: "手动切换"}
	c.PreferExit()
	if len(c.Selections) != 0 || len(c.Warnings) != 0 {
		t.Fatalf("PreferExit with nothing chosen = %v %+v", c.Selections, c.Warnings)
	}
}

func TestPhase2CopyDeploymentDeepClonesGroupOrder(t *testing.T) {
	orig := &Deployment{
		ID:         "d1",
		GroupOrder: []string{"Z", "A"},
	}
	clone := copyDeployment(orig)
	clone.GroupOrder[0] = "MUTATED"
	if orig.GroupOrder[0] != "Z" {
		t.Fatalf("copyDeployment shared GroupOrder backing array: %v", orig.GroupOrder)
	}
}
