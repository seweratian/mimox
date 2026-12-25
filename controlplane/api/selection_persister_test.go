package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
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
		raw, runtime, err := p.Member(dep, "Main", member, []string{"sub-a"})
		if err != nil || string(raw) != want || runtime != (member == "Remote") {
			t.Fatalf("%s = %s, runtime %v, %v; want %s", member, raw, runtime, err, want)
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

// T1/T1b: after a refresh gives Beta a new NodeID and keeps the old one
// stale, a choice made on the deployment is stored as the node it froze,
// never moved to the new one; once that node is deleted, the write is
// refused for good.
func TestSelectionPersisterKeepsTheFrozenNodeAcrossARefresh(t *testing.T) {
	s, store := openPersistenceServer(t)
	url := "https://fixture.invalid/sub"
	id, _, err := store.CreateSubscription(t.Context(), catalog.ProfileSettings{Name: "Sub", URL: &url}, catalog.FetchResult{Body: []byte(twoNodeProfileYAML)}, catalog.RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan := func() session.Deployment {
		t.Helper()
		p, err := s.settings.Plan(t.Context(), store, id)
		if err != nil {
			t.Fatal(err)
		}
		return session.Deployment{ProfileID: id, GroupOrder: p.GroupOrder, Identity: p.Identity}
	}
	dep := plan()
	// A user patch keeps the old Beta as a stale node; a new type makes the
	// incoming Beta a different node with its own NodeID.
	if err := store.PatchNode(t.Context(), dep.Identity.NodeIDByName["Beta"], catalog.NodePatch{UserPatch: &catalog.Config{"udp": true}}); err != nil {
		t.Fatal(err)
	}
	renewed := strings.Replace(twoNodeProfileYAML, "{name: Beta, type: ss, server: 1.0.0.1, port: 443, cipher: aes-128-gcm, password: p}",
		"{name: Beta, type: trojan, server: 1.0.0.2, port: 8443, password: q}", 1)
	report, err := store.RefreshSubscription(t.Context(), id, catalogtest.Content(renewed), catalog.RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	frozen, fresh := dep.Identity.NodeIDByName["Beta"], report.Inserted[1]
	if fresh == 0 || frozen == fresh || !slices.Contains(report.IdentityPlan.Stale, frozen) {
		t.Fatalf("the refresh must insert a new Beta and keep %d stale: %+v", frozen, report.IdentityPlan)
	}
	p := NewSelectionPersister(store)
	raw, _, err := p.Member(dep, "Main", "Beta", nil)
	if err != nil || string(raw) != `{"node":`+jsonInt(frozen)+`}` {
		t.Fatalf("member = %s, %v; want the frozen node %d", raw, err, frozen)
	}
	if err := p.Write(t.Context(), id, "Main", epochOf(t, store), raw, false); err != nil {
		t.Fatalf("T1 write = %v", err)
	}
	var detail struct {
		Selections map[string]selectionDetailView `json:"selections"`
	}
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(id, 10), nil, http.StatusOK, &detail)
	if got := detail.Selections["Main"].Member.Node; got == nil || int64(*got) != frozen {
		t.Fatalf("stored %+v, want node %d", detail.Selections["Main"], frozen)
	}
	if err := store.DeleteNodes(t.Context(), frozen); err != nil {
		t.Fatal(err)
	}
	if err := p.Write(t.Context(), id, "Main", epochOf(t, store), raw, false); !errors.Is(err, session.ErrSelectionRejected) {
		t.Fatalf("T1b write = %v, want rejected", err)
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
