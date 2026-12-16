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

func TestPhase2PreferExitPrimaryAndBorrowLibrarySemantics(t *testing.T) {
	t.Run("bound primary group with preferred node selects it", func(t *testing.T) {
		c := Candidate{
			PrimaryGroup:    "节点选择",
			PreferredNode:   "Own-JP",
			SelectorOptions: map[string][]string{"节点选择": {"自动选择", "Own-JP", "DIRECT"}},
		}
		c.PreferExit()
		want := map[string]SelectionIntent{"节点选择": {Member: "Own-JP"}}
		if !reflect.DeepEqual(c.Selections, want) {
			t.Fatalf("PreferExit = %v, want %v", c.Selections, want)
		}
	})

	t.Run("bound primary group without preferred node never skips DIRECT", func(t *testing.T) {
		c := Candidate{
			PrimaryGroup:    "手动切换",
			PreferredNode:   "",
			SelectorOptions: map[string][]string{"手动切换": {"DIRECT", "HK-01", "JP-01"}},
		}
		c.PreferExit()
		if len(c.Selections) != 0 {
			t.Fatalf("PreferExit must not skip DIRECT: got %v", c.Selections)
		}
	})

	// Without a primary group, the one Selector that holds the node
	// directly is used; several are never guessed between.
	t.Run("unbound borrow library uses the one direct holder", func(t *testing.T) {
		c := Candidate{PreferredNode: "Own-JP", SelectorOptions: map[string][]string{"国内直连": {"DIRECT", "代理出口"}, "代理出口": {"自动测速", "Own-JP", "DIRECT"}}}
		c.PreferExit()
		if want := map[string]SelectionIntent{"代理出口": {Member: "Own-JP"}}; !reflect.DeepEqual(c.Selections, want) || len(c.Warnings) != 0 {
			t.Fatalf("PreferExit = %v, warnings %+v", c.Selections, c.Warnings)
		}
	})
	t.Run("unbound borrow library warns between several holders", func(t *testing.T) {
		c := Candidate{PreferredNode: "Own-JP", SelectorOptions: map[string][]string{"出口A": {"DIRECT", "Own-JP"}, "出口B": {"DIRECT", "Own-JP"}}}
		c.PreferExit()
		want := []SelectionWarning{{Member: "Own-JP", Code: "PreferredNodeAmbiguous", Reason: "ambiguous"}}
		if len(c.Selections) != 0 || !reflect.DeepEqual(c.Warnings, want) {
			t.Fatalf("PreferExit = %v, warnings %+v", c.Selections, c.Warnings)
		}
	})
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
