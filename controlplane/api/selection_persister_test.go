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

// T29-A on the real catalog: an offline write between the snapshot and the
// save wins, and the runtime write is refused as superseded.
func TestSelectionPersisterRefusesAWriteOverANewerChoice(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	snap, err := p.PrepareSelect(t.Context(), dep, "Main", "Beta")
	if err != nil {
		t.Fatal(err)
	}
	direct := "DIRECT"
	if err := store.SetSelection(t.Context(), dep.ProfileID, "Main", catalog.Selection{Member: catalog.Member{Builtin: &direct}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PersistSelection(t.Context(), dep, "Main", snap, session.SelectionIntent{Member: "Beta"}); !errors.Is(err, session.ErrSelectionSuperseded) {
		t.Fatalf("persist over a newer choice = %v", err)
	}
	var detail struct {
		Selections map[string]selectionDetailView `json:"selections"`
	}
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(dep.ProfileID, 10), nil, http.StatusOK, &detail)
	if got := detail.Selections["Main"].Member.Builtin; got == nil || *got != "DIRECT" {
		t.Fatalf("the newer choice was overwritten: %+v", detail.Selections)
	}
}

func TestSelectionPersisterResolvesStableMembers(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	dep.Identity.GroupProviders = map[string][]string{"Main": {"sub-a"}}
	p := NewSelectionPersister(store)
	for member, want := range map[string]string{
		"Beta":   `{"node":` + jsonInt(dep.Identity.NodeIDByName["Beta"]) + `}`,
		"Backup": `{"group":"Backup"}`,
		"DIRECT": `{"builtin":"DIRECT"}`,
		"Remote": `{"runtimeProxy":{"group":"Main","name":"Remote","providerKind":"proxy","provider":"sub-a"}}`,
	} {
		snap, err := p.PrepareSelect(t.Context(), dep, "Main", member)
		if err != nil || string(snap.MemberJSON) != want {
			t.Fatalf("%s = %s, %v; want %s", member, snap.MemberJSON, err, want)
		}
		if _, err := p.PersistSelection(t.Context(), dep, "Main", snap, session.SelectionIntent{Member: member}); err != nil {
			t.Fatalf("persist %s: %v", member, err)
		}
	}
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }

// T29-C: a write of a node outside the profile is refused, while deleting a
// stale choice succeeds and leaves a tombstone version.
func TestSelectionPersisterRejectsForeignNodeButDeletesStale(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	other := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	snap, err := p.PrepareSelect(t.Context(), dep, "Main", "Beta")
	if err != nil {
		t.Fatal(err)
	}
	snap.MemberJSON = json.RawMessage(`{"node":` + jsonInt(other.Identity.NodeIDByName["Beta"]) + `}`)
	if _, err := p.PersistSelection(t.Context(), dep, "Main", snap, session.SelectionIntent{Member: "Beta"}); !errors.Is(err, session.ErrSelectionRejected) {
		t.Fatalf("foreign node = %v", err)
	}
	snap, err = p.PrepareUnpin(t.Context(), dep, "Gone")
	if err != nil {
		t.Fatal(err)
	}
	if version, err := p.DeleteSelection(t.Context(), dep, "Gone", snap); err != nil || version != snap.BaseSelectionVersion+1 {
		t.Fatalf("delete stale = %d, %v", version, err)
	}
}

// T29-B on the real catalog: a restore moves the epoch, so a runtime write
// read before it is refused and its pending entry is obsolete.
func TestSelectionPersisterAfterEpochChange(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	snap, err := p.PrepareSelect(t.Context(), dep, "Main", "Beta")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx *sql.Tx) error { return catalog.BumpEpoch(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PersistSelection(t.Context(), dep, "Main", snap, session.SelectionIntent{Member: "Beta"}); !errors.Is(err, session.ErrEpochMismatch) {
		t.Fatalf("persist across epochs = %v", err)
	}
	entry := session.PendingSelectionEntry{ProfileID: dep.ProfileID, Group: "Main", CatalogEpoch: snap.CatalogEpoch, CatalogRevision: snap.CatalogRevision,
		BaseSelectionVersion: snap.BaseSelectionVersion, MemberJSON: snap.MemberJSON, Intent: session.SelectionIntent{Member: "Beta"}}
	if status, err := p.ApplyPending(t.Context(), entry); err != nil || status != session.PendingObsolete {
		t.Fatalf("pending across epochs = %v, %v", status, err)
	}
	snap, _ = p.PrepareSelect(t.Context(), dep, "Main", "Beta")
	entry.CatalogEpoch, entry.BaseSelectionVersion = snap.CatalogEpoch, snap.BaseSelectionVersion
	if status, err := p.ApplyPending(t.Context(), entry); err != nil || status != session.PendingApplied {
		t.Fatalf("pending = %v, %v", status, err)
	}
	if status, err := p.ApplyPending(t.Context(), entry); err != nil || status != session.PendingAlreadyApplied {
		t.Fatalf("pending replay = %v, %v", status, err)
	}
}

// The persister's half of the RuntimeProxyRef identity: a proxy chosen in
// a group that draws from one provider records it; in a group that draws
// from several the provider stays unknown and the name decides.
func TestRuntimeMemberRecordsAProviderOnlyWhenUnambiguous(t *testing.T) {
	dep := session.Deployment{Identity: session.DeploymentIdentity{GroupProviders: map[string][]string{"One": {"a"}, "Two": {"a", "b"}}}}
	if got := runtimeMember(dep, "One", "JP01").RuntimeProxy; *got != (catalog.RuntimeProxyRef{Group: "One", Name: "JP01", ProviderKind: "proxy", Provider: "a"}) {
		t.Fatalf("one provider = %+v", got)
	}
	if got := runtimeMember(dep, "Two", "JP01").RuntimeProxy; *got != (catalog.RuntimeProxyRef{Group: "Two", Name: "JP01"}) {
		t.Fatalf("two providers = %+v", got)
	}
}

// The pending contract: only Delete clears a choice. A non-delete entry
// without member JSON, or with JSON that is no member, is obsolete and
// leaves the saved choice as it is; a real choice and a real delete apply.
func TestApplyPendingDeletesOnlyWhenAsked(t *testing.T) {
	s, store := openPersistenceServer(t)
	dep := persisterDeployment(t, s, store)
	p := NewSelectionPersister(store)
	saved := func() *catalog.Selection {
		t.Helper()
		snap, err := store.Snapshot(t.Context(), dep.ProfileID)
		if err != nil {
			t.Fatal(err)
		}
		if sel, ok := snap.Selections["Main"]; ok {
			return &sel
		}
		return nil
	}
	pending := func(member json.RawMessage, del bool) session.PendingSelectionEntry {
		t.Helper()
		snap, err := p.PrepareUnpin(t.Context(), dep, "Main")
		if err != nil {
			t.Fatal(err)
		}
		return session.PendingSelectionEntry{ProfileID: dep.ProfileID, Group: "Main", CatalogEpoch: snap.CatalogEpoch, CatalogRevision: snap.CatalogRevision,
			BaseSelectionVersion: snap.BaseSelectionVersion, MemberJSON: member, Intent: session.SelectionIntent{Member: "DIRECT"}, Delete: del}
	}

	if status, err := p.ApplyPending(t.Context(), pending(json.RawMessage(`{"builtin":"DIRECT"}`), false)); err != nil || status != session.PendingApplied {
		t.Fatalf("a choice = %v, %v", status, err)
	}
	for name, member := range map[string]json.RawMessage{"no member": nil, "empty": {}, "not JSON": json.RawMessage(`{`), "no member field": json.RawMessage(`{}`)} {
		if status, err := p.ApplyPending(t.Context(), pending(member, false)); err != nil || status != session.PendingObsolete {
			t.Fatalf("%s = %v, %v", name, status, err)
		}
		if got := saved(); got == nil || got.Member.Builtin == nil || *got.Member.Builtin != "DIRECT" {
			t.Fatalf("%s changed the saved choice to %+v", name, got)
		}
	}
	if status, err := p.ApplyPending(t.Context(), pending(nil, true)); err != nil || status != session.PendingApplied {
		t.Fatalf("a delete = %v, %v", status, err)
	}
	if got := saved(); got != nil {
		t.Fatalf("the delete left %+v", got)
	}
}
