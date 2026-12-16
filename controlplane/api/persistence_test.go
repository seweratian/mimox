package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

type recordingDriver struct {
	testDriver
}

func (d *recordingDriver) Activate(_ context.Context, p session.Deployment) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p.Selections = maps.Clone(p.Selections)
	if p.Selections == nil {
		p.Selections = map[string]string{}
	}
	d.active = p
	return nil
}

func (d *recordingDriver) Select(_ context.Context, group, member string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active.Selections == nil {
		d.active.Selections = map[string]string{}
	}
	d.active.Selections[group] = member
	return nil
}

func openPersistenceServer(t *testing.T) (*Server, *catalog.Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	settings, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	coord, err := session.Open(t.Context(), &memoryJournal{}, &recordingDriver{}, store.Epoch, func(ctx context.Context, id int64) (session.Candidate, error) {
		return settings.Plan(ctx, store, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := coord.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return New(store, coord, settings, "test-token"), store
}

const twoNodeProfileYAML = `proxies:
  - {name: Alpha, type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: p}
  - {name: Beta, type: ss, server: 1.0.0.1, port: 443, cipher: aes-128-gcm, password: p}
proxy-groups:
  - {name: Main, type: select, proxies: [Alpha, Beta, Backup, DIRECT]}
  - {name: Backup, type: select, proxies: [Beta, Alpha]}
rules:
  - MATCH,Main
`

func importFixtureProfile(t *testing.T, s *Server, name string) ID {
	t.Helper()
	var created Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: name, Content: []byte(twoNodeProfileYAML)}, http.StatusCreated, &created)
	return created.ID
}

func submitAndWait(t *testing.T, s *Server, req session.Request) session.Receipt {
	t.Helper()
	var snap session.Snapshot
	call(t, s, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snap)
	req.CatalogEpoch = snap.CatalogEpoch
	req.ExpectedGeneration = snap.Generation
	call(t, s, http.MethodPost, "/v1/session/submit", req, http.StatusAccepted, nil)
	receipt := getTerminal(t, s, req)
	if receipt.Status != session.Succeeded {
		t.Fatalf("%s failed: %+v", req.Command, receipt)
	}
	return receipt
}

func TestLastProfilePersistsAcrossDeploySwitchSettingsAndDelete(t *testing.T) {
	s, _ := openPersistenceServer(t)
	subA := importFixtureProfile(t, s, "SubA")
	subB := importFixtureProfile(t, s, "SubB")

	// Validate PUT /v1/settings for lastProfileId.
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"lastProfileId":"0"}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"lastProfileId":42}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPut, "/v1/settings", map[string]any{"lastProfileId": subB}, http.StatusOK, nil)

	reopened, err := OpenSettings(filepath.Dir(s.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.snapshot().managed.LastProfileID; got == nil || *got != subB {
		t.Fatalf("after PUT settings, lastProfileId = %v, want %d", got, subB)
	}

	// Start SubA -> lastProfileId follows deployed profile.
	submitAndWait(t, s, session.Request{
		ClientID: "test", RequestID: "start-a", Command: "start",
		Payload: session.Payload{ProfileID: subA},
	})
	reopened, err = OpenSettings(filepath.Dir(s.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.snapshot().managed.LastProfileID; got == nil || *got != subA {
		t.Fatalf("after start SubA, lastProfileId = %v, want %d", got, subA)
	}

	// Switch to SubB -> lastProfileId updates to SubB and survives stop.
	submitAndWait(t, s, session.Request{
		ClientID: "test", RequestID: "switch-b", Command: "switch",
		Payload: session.Payload{ProfileID: subB},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "test", RequestID: "stop-1", Command: "stop",
	})
	reopened, err = OpenSettings(filepath.Dir(s.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.snapshot().managed.LastProfileID; got == nil || *got != subB {
		t.Fatalf("after switch+stop SubB, lastProfileId = %v, want %d", got, subB)
	}

	// Backup export + decode preserves lastProfileId.
	exported, err := reopened.snapshot().export()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := decodePreferences(exported)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.managed.LastProfileID; got == nil || *got != subB {
		t.Fatalf("after backup round-trip, lastProfileId = %v, want %d", got, subB)
	}

	// Deleting SubB clears lastProfileId.
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: subB}, http.StatusOK, nil)
	reopened, err = OpenSettings(filepath.Dir(s.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.snapshot().managed.LastProfileID; got != nil {
		t.Fatalf("after deleting SubB, lastProfileId = %v, want nil", got)
	}
}

func TestRuntimeSelectPersistsToCatalogAcrossRestart(t *testing.T) {
	s, store := openPersistenceServer(t)
	sub := importFixtureProfile(t, s, "Sub")

	// Start the profile, then switch live nodes via session.submit("select")
	// ONLY (never calling /v1/selections/set directly).
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "start-1", Command: "start",
		Payload: session.Payload{ProfileID: sub},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "select-node", Command: "select",
		Payload: session.Payload{Group: "Main", Member: "Beta"},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "stop-1", Command: "stop",
	})

	// Next compile/plan and preview must remember Beta.
	plan, err := s.settings.Plan(t.Context(), store, int64(sub))
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Selections["Main"]; got != "Beta" {
		t.Fatalf("recompiled plan selection Main = %q, want Beta", got)
	}
	var pv previewView
	call(t, s, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: sub}, http.StatusOK, &pv)
	if got := pv.Selections["Main"].Member; got != "Beta" {
		t.Fatalf("preview selection Main = %q, want Beta", got)
	}
	var mainCurrent string
	for _, g := range pv.PolicyGroups {
		if g.Name == "Main" {
			mainCurrent = g.Current
		}
	}
	if mainCurrent != "Beta" {
		t.Fatalf("preview policyGroup Main.current = %q, want Beta", mainCurrent)
	}

	// Verify selecting a group member and a builtin also persists, and an
	// existing Fixed=true flag is preserved when re-selecting the group.
	err = store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE selections SET fixed=1 WHERE profile_id=? AND group_name='Main'`, int64(sub))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "start-2", Command: "start",
		Payload: session.Payload{ProfileID: sub},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "select-group", Command: "select",
		Payload: session.Payload{Group: "Main", Member: "Backup"},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "select-builtin", Command: "select",
		Payload: session.Payload{Group: "Backup", Member: "Alpha"},
	})
	submitAndWait(t, s, session.Request{
		ClientID: "tile", RequestID: "stop-2", Command: "stop",
	})

	var detail struct {
		Selections map[string]selectionDetailView `json:"selections"`
	}
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(int64(sub), 10), nil, http.StatusOK, &detail)
	mainSel := detail.Selections["Main"]
	if mainSel.Member.Group == nil || *mainSel.Member.Group != "Backup" || !mainSel.Fixed {
		t.Fatalf("Main selection = %+v, want group=Backup fixed=true", mainSel)
	}
	backupSel := detail.Selections["Backup"]
	if backupSel.Member.Node == nil {
		t.Fatalf("Backup selection = %+v, want node ID", backupSel)
	}
}
