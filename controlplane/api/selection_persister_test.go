package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func persisterDeployment(t *testing.T, s *Server, store *catalog.Store) session.Deployment {
	t.Helper()
	id := importFixtureProfile(t, s, "Sub")
	plan, err := s.settings.Plan(t.Context(), store, int64(id))
	if err != nil {
		t.Fatal(err)
	}
	return session.Deployment{ProfileID: int64(id), GroupOrder: plan.GroupOrder, Identity: plan.Identity}
}

func epochOf(t *testing.T, store *catalog.Store) session.Counter {
	t.Helper()
	epoch, err := store.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return session.Counter(epoch)
}

func TestSelectionPersisterResolvesStableMembers(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	for member, want := range map[string]string{
		"Beta":   `{"node":` + jsonInt(dep.Identity.NodeIDByName["Beta"]) + `}`,
		"Backup": `{"group":"Backup"}`,
		"DIRECT": `{"builtin":"DIRECT"}`,
		"Remote": `{"runtimeProxy":{"group":"Main","name":"Remote","providerKind":"proxy","provider":"sub-a"}}`,
	} {
		raw, err := p.Member(dep, "Main", member, []string{"sub-a"})
		if err != nil || string(raw) != want {
			t.Fatalf("%s = %s, %v; want %s", member, raw, err, want)
		}
		if err := p.Write(t.Context(), dep.ProfileID, "Main", epochOf(t, store), raw, false); err != nil {
			t.Fatalf("write %s: %v", member, err)
		}
	}
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }

// A node outside the profile, or bytes that are no member, are refused for
// good; deleting a stale choice succeeds.
func TestSelectionPersisterRejectsForeignNodeButDeletesStale(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	other := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	epoch := epochOf(t, store)
	foreign := json.RawMessage(`{"node":` + jsonInt(other.Identity.NodeIDByName["Beta"]) + `}`)
	for name, member := range map[string]json.RawMessage{"foreign node": foreign, "not JSON": json.RawMessage(`{`), "no member": json.RawMessage(`{}`)} {
		if err := p.Write(t.Context(), dep.ProfileID, "Main", epoch, member, false); !errors.Is(err, session.ErrSelectionRejected) {
			t.Fatalf("%s = %v", name, err)
		}
	}
	if err := p.Write(t.Context(), dep.ProfileID+100, "Main", epoch, json.RawMessage(`{"builtin":"DIRECT"}`), false); !errors.Is(err, session.ErrSelectionRejected) {
		t.Fatalf("missing profile = %v", err)
	}
	if err := p.Write(t.Context(), dep.ProfileID, "Gone", epoch, nil, false); err != nil {
		t.Fatalf("delete stale = %v", err)
	}
}

// A restore moves the epoch: a write named for the earlier one is refused.
func TestSelectionPersisterAfterEpochChange(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	epoch := epochOf(t, store)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error { return catalog.BumpEpoch(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
	if err := p.Write(t.Context(), dep.ProfileID, "Main", epoch, json.RawMessage(`{"builtin":"DIRECT"}`), false); !errors.Is(err, session.ErrEpochMismatch) {
		t.Fatalf("write across epochs = %v", err)
	}
	var detail struct {
		Selections map[string]selectionDetailView `json:"selections"`
	}
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(dep.ProfileID, 10), nil, http.StatusOK, &detail)
	if _, ok := detail.Selections["Main"]; ok {
		t.Fatalf("a refused write was stored: %+v", detail.Selections)
	}
}

// T10b: the persister's half of the RuntimeProxyRef identity. A proxy that
// exactly one of the group's providers holds records it; held by several,
// or when the providers could not be read, the provider stays unknown and
// the name decides.
func TestRuntimeMemberRecordsAProviderOnlyWhenUnambiguous(t *testing.T) {
	for _, tc := range []struct {
		sources []string
		want    catalog.RuntimeProxyRef
	}{
		{[]string{"a"}, catalog.RuntimeProxyRef{Group: "G", Name: "JP01", ProviderKind: "proxy", Provider: "a"}},
		{[]string{"a", "b"}, catalog.RuntimeProxyRef{Group: "G", Name: "JP01"}},
		{nil, catalog.RuntimeProxyRef{Group: "G", Name: "JP01"}},
	} {
		if got := runtimeMember(session.Deployment{}, "G", "JP01", tc.sources).RuntimeProxy; *got != tc.want {
			t.Fatalf("sources %v = %+v", tc.sources, got)
		}
	}
}
