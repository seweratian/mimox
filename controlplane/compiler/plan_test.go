package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestCanonicalJSONPreservesNumberKindsAndKeyOrder(t *testing.T) {
	value := catalog.Config{"\uE000": int64(9007199254740993), "😀": float64(1), "<&": "\u2028", "tiny": 1e-7}
	got, err := CanonicalJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"<&\":\"\u2028\",\"tiny\":1e-7,\"😀\":1.0,\"\uE000\":9007199254740993}"
	if got != want {
		t.Errorf("canonical JSON %q, want %q", got, want)
	}
}

func TestReplayedProxyIdentityUsesExactIntegers(t *testing.T) {
	before := catalog.Config{"native": int64(9007199254740993), "port": 1080}
	match := catalog.Config{"native": json.Number("9007199254740993"), "port": json.Number("1080")}
	mismatch := catalog.Config{"native": json.Number("9007199254740992"), "port": json.Number("1080")}
	if !sameConfig(before, match) {
		t.Error("identical replay changed the stored proxy identity")
	}
	if sameConfig(before, mismatch) {
		t.Error("adjacent native integers must change the stored proxy identity")
	}
	if sameConfig(before, catalog.Config{"native": int64(9007199254740992), "port": 1080}) {
		t.Error("unequal int64 values compare equal")
	}
}

func TestPlanRebindingPreservesLiteralSlots(t *testing.T) {
	original := catalog.Config{"mixed-port": 7890, "extension": catalog.Config{slotKey: "managed.mixed-port", slotKey + "~": "literal"}}
	plan, err := ExtractPlan(original, nil)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := plan.Materialize(catalog.Config{"managed.mixed-port": 7891})
	if err != nil {
		t.Fatal(err)
	}
	if actual["mixed-port"] != 7891 || !canonicalEqual(actual["extension"], original["extension"]) {
		t.Fatalf("wrong materialized config: %v", actual)
	}
	moved, err := ExtractPlan(actual, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != plan.ID {
		t.Error("changing a bound port changed the plan ID")
	}
	if _, err := plan.Materialize(catalog.Config{}); err == nil {
		t.Error("accepted a missing runtime binding")
	}
}

// A number JSON cannot hold never reaches the plan.
func TestOverrideRefusesNonFiniteNumbers(t *testing.T) {
	for _, value := range []string{".inf", "-.inf", ".nan", "0xffffffffffffffff"} {
		result, err := Compile(t.Context(), catalog.Snapshot{Overrides: []catalog.Override{
			{ID: 1, Kind: "yaml_merge", Content: "x-opaque: [" + value + "]"},
		}}, Options{})
		if err != nil || result.Error == nil || !strings.Contains(*result.Error, "YAML 格式错误") {
			t.Errorf("%s: %v, %v", value, err, result.Error)
		}
	}
}
