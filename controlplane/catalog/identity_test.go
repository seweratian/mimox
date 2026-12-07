package catalog

import (
	"reflect"
	"testing"
)

func TestPlanUpdateUsesOnlyUniqueKeysAtEachStep(t *testing.T) {
	upstream := "stable"
	old := []StoredIdentity{
		{ID: 1, Name: "previous", Type: "ss", UpstreamID: &upstream, Fingerprint: Fingerprint{"old", "old"}},
		{ID: 2, Name: "renamed", Type: "ss", Fingerprint: Fingerprint{"two-core", "two-full"}},
		{ID: 3, Name: "unchanged", Type: "ss", Fingerprint: Fingerprint{"three-core", "three-full"}},
		{ID: 4, Name: "old-and-renamed", Type: "ss", Fingerprint: Fingerprint{"four-core", "four-full"}},
		{ID: 5, Name: "ambiguous", Type: "ss", Fingerprint: Fingerprint{"duplicate-core", "five-full"}, HasUserData: true},
		{ID: 6, Name: "unreferenced", Type: "ss", Fingerprint: Fingerprint{"six-core", "six-full"}},
		{ID: 7, Name: "selected", Type: "ss", Fingerprint: Fingerprint{"seven-core", "seven-full"}, HasUserData: true},
	}
	incoming := []IncomingIdentity{
		{Name: "new", Type: "ss", UpstreamID: &upstream, Fingerprint: Fingerprint{"new", "new"}},
		{Name: "replacement", Type: "ss", Fingerprint: Fingerprint{"two-core", "two-full"}},
		{Name: "unchanged", Type: "ss", Fingerprint: Fingerprint{"fresh-core", "fresh-full"}},
		{Name: "new-name", Type: "ss", Fingerprint: Fingerprint{"four-core", "moved-transport"}},
		{Name: "ambiguous-1", Type: "ss", Fingerprint: Fingerprint{"duplicate-core", "first-full"}},
		{Name: "ambiguous-2", Type: "ss", Fingerprint: Fingerprint{"duplicate-core", "second-full"}},
		{Name: "replacement", Type: "ss", Fingerprint: Fingerprint{"two-core", "two-full"}},
	}
	want := IdentityPlan{
		Matched: map[int]NodeMatch{
			0: {1, "upstreamId"}, 1: {2, "fullFingerprint"},
			2: {3, "name"}, 3: {4, "coreFingerprint"},
		},
		Inserts: []int{4, 5}, Duplicates: []int{6},
		Deletes: []int64{6}, Stale: []int64{5, 7}, NeedsReview: []int64{5},
	}
	want.matchOrder = []int{0, 1, 2, 3}
	if got := PlanUpdate(old, incoming); !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %#v, want %#v", got, want)
	}
}
