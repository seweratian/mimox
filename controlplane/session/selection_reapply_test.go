package session

import "testing"

func TestReapplyKeepsOnlyValidSelectorChoices(t *testing.T) {
	plan := Candidate{SelectorOptions: map[string][]string{"Main": {"DIRECT", "us", "vir jp"}, "Removed": {"us"}, "Saved": {"us", "vir jp"}}, Selections: map[string]string{"Saved": "us"}}
	plan.preserveSelections(map[string]string{"Main": "vir jp", "Removed": "gone", "Saved": "vir jp", "Missing": "us"})
	if len(plan.Selections) != 2 || plan.Selections["Main"] != "vir jp" || plan.Selections["Saved"] != "us" {
		t.Fatal(plan.Selections)
	}
}
