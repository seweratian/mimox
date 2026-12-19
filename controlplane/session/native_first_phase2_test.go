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
