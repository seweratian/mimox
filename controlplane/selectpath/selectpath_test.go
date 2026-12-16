package selectpath

import (
	"reflect"
	"testing"
)

// T8: the shortest path, innermost first; of two paths of the same length
// the one through the earlier member wins; a diamond and a cycle end.
func TestShortestFindsTheShortestPath(t *testing.T) {
	groups := map[string][]string{
		"Main":   {"DIRECT", "Asia", "Region"},
		"Asia":   {"Japan", "HK"},
		"Region": {"Japan", "US"},
		"Japan":  {"Main", "JP-1", "JP-2"},
	}
	for _, tc := range []struct {
		leaf string
		want []Step
	}{
		{"DIRECT", []Step{{"Main", "DIRECT"}}},
		{"US", []Step{{"Region", "US"}, {"Main", "Region"}}},
		// Japan is reached through Asia, the earlier member of Main.
		{"JP-2", []Step{{"Japan", "JP-2"}, {"Asia", "Japan"}, {"Main", "Asia"}}},
	} {
		got, ok := Shortest(groups, "Main", tc.leaf)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Shortest(%s) = %v %v, want %v", tc.leaf, got, ok, tc.want)
		}
	}
	// A direct member beats a deeper one of the same name.
	shallow := map[string][]string{"Main": {"Region", "JP"}, "Region": {"JP"}}
	if got, _ := Shortest(shallow, "Main", "JP"); !reflect.DeepEqual(got, []Step{{"Main", "JP"}}) {
		t.Errorf("shallow = %v", got)
	}
	for _, leaf := range []string{"SG", ""} {
		if got, ok := Shortest(groups, "Main", leaf); ok {
			t.Errorf("Shortest(%q) = %v", leaf, got)
		}
	}
	if _, ok := Shortest(groups, "Nowhere", "US"); ok {
		t.Error("a root that is not a group found a path")
	}
}
