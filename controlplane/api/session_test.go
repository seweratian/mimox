package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestV1PreservesWideEpochAndGenerationThroughReceipts(t *testing.T) {
	const initial = 9007199254740993
	srv, store := testAPI(t)
	err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE mimox_control_meta SET catalog_epoch=?", int64(initial))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	setCoordinator(t, srv, store, &testDriver{}, session.State{Generation: initial})
	var snapshot session.Snapshot
	inspect := call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	for _, field := range [][]byte{[]byte(`"catalogEpoch":"9007199254740993"`), []byte(`"generation":"9007199254740993"`), []byte(`"eventSeq":"0"`)} {
		if !bytes.Contains(inspect, field) {
			t.Fatalf("missing %s in %s", field, inspect)
		}
	}
	var accepted session.Receipt
	request := session.Request{ClientID: "client", RequestID: "stop", CatalogEpoch: initial, ExpectedGeneration: initial, Command: "stop"}
	wire := call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, &accepted)
	if !bytes.Contains(wire, []byte(`"generation":"9007199254740994"`)) {
		t.Fatalf("accepted generation lost precision: %s", wire)
	}
	receipt := getTerminal(t, srv, request)
	if receipt.Status != session.Succeeded || receipt.Generation != initial+1 {
		t.Fatalf("unexpected terminal receipt: %+v", receipt)
	}
	var replay session.Receipt
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusOK, &replay)
	if replay.Generation != receipt.Generation || replay.Status != receipt.Status {
		t.Fatalf("replay differs: %+v", replay)
	}
	var events []session.Event
	call(t, srv, http.MethodGet, "/v1/session/watch?instanceId="+url.QueryEscape(snapshot.InstanceID)+"&after=0", nil, http.StatusOK, &events)
	if len(events) != 2 || events[0].EventSeq != 1 || events[1].EventSeq != 2 {
		t.Fatalf("watch events: %+v", events)
	}
	var rejected Error
	call(t, srv, http.MethodGet, "/v1/session/watch?instanceId="+url.QueryEscape(snapshot.InstanceID)+"&after=9007199254740993", nil, http.StatusConflict, &rejected)
	if rejected.Code != "SnapshotRequired" {
		t.Fatalf("wrong rejection for valid wide cursor: %+v", rejected)
	}
	raw, err := json.Marshal(session.Cursor{InstanceID: snapshot.InstanceID, EventSeq: initial})
	if err != nil || !bytes.Contains(raw, []byte(`"eventSeq":"9007199254740993"`)) {
		t.Fatalf("wide event sequence: %s %v", raw, err)
	}
}

func TestV1RestoresSettingsAndInvalidatesPreRestoreCommands(t *testing.T) {
	srv, store := testAPI(t)
	driver := &testDriver{}
	setCoordinator(t, srv, store, driver, session.State{})
	fixture := `proxies:
  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
proxy-groups:
  - {name: Group, type: select, proxies: [Fixture, DIRECT]}
rules: ["MATCH,Group"]
`
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "sample", Content: []byte(fixture)}, http.StatusCreated, &profile)
	initial, err := decodePreferences(catalog.Config{"managed": catalog.Config{"mixedPort": 21212}, "test.url": "http://fixture.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.settings.replace(initial); err != nil {
		t.Fatal(err)
	}
	var snapshot session.Snapshot
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	request := session.Request{ClientID: "client", RequestID: "start", CatalogEpoch: snapshot.CatalogEpoch,
		ExpectedGeneration: snapshot.Generation, Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	if receipt := getTerminal(t, srv, request); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
	archive := call(t, srv, http.MethodPost, "/v1/backup/export", BackupExportRequest{Passphrase: "fixture-pass"}, http.StatusOK, nil)
	if !bytes.HasPrefix(archive, []byte("MIMOXBK1")) {
		t.Fatal("backup export was not encrypted")
	}
	changed, err := decodePreferences(catalog.Config{"managed": catalog.Config{"mixedPort": 23333}})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.settings.replace(changed); err != nil {
		t.Fatal(err)
	}
	var rejected Error
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: archive, Passphrase: "wrong"}, http.StatusUnprocessableEntity, &rejected)
	if rejected.Code != "BadPassphrase" {
		t.Fatalf("wrong password result: %+v", rejected)
	}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	if snapshot.Status != session.Active || snapshot.CatalogEpoch != 0 {
		t.Fatalf("bad password affected session: %+v", snapshot)
	}
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: archive, Passphrase: "fixture-pass"}, http.StatusOK, nil)
	snapshot = session.Snapshot{}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	if snapshot.Status != session.Idle || snapshot.CatalogEpoch != 1 || snapshot.Active != nil {
		t.Fatalf("restore did not stop and advance epoch: %+v", snapshot)
	}
	fromDisk, err := OpenSettings(filepath.Dir(srv.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if actual := fromDisk.snapshot(); actual.managed.MixedPort != 21212 || actual.raw["test.url"] != "http://fixture.invalid" {
		t.Fatal("restore did not persist archived settings")
	}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusConflict, &rejected)
	if rejected.Code != "StaleEpoch" {
		t.Fatalf("old command remained admissible: %+v", rejected)
	}
}

func setCoordinator(t *testing.T, srv *Server, store *catalog.Store, driver session.EngineAdapter, initial session.State) {
	t.Helper()
	state := &memoryJournal{state: initial}
	c, err := session.Open(t.Context(), state, driver, store.Epoch, func(ctx context.Context, id int64) (session.Candidate, error) {
		return srv.settings.Plan(ctx, store, id)
	}, NewSelectionPersister(store))
	if err != nil {
		t.Fatal(err)
	}
	srv.coordinator = c
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := c.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
}

func getTerminal(t *testing.T, srv *Server, req session.Request) session.Receipt {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var receipt session.Receipt
		call(t, srv, http.MethodPost, "/v1/session/result", ResultRequest{
			ClientID: req.ClientID, RequestID: req.RequestID, CatalogEpoch: req.CatalogEpoch,
		}, http.StatusOK, &receipt)
		if receipt.Status != session.Accepted {
			return receipt
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("accepted operation did not settle")
	return session.Receipt{}
}

func call(t *testing.T, srv *Server, method, path string, payload any, status int, out any) []byte {
	t.Helper()
	var data []byte
	if payload != nil {
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if rec.Code != status {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Body.Bytes()
}

type memoryJournal struct {
	mu    sync.Mutex
	state session.State
}

func (m *memoryJournal) Load(context.Context) (session.State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, nil
}
func (m *memoryJournal) Save(_ context.Context, state session.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	var copy session.State
	if err := json.Unmarshal(data, &copy); err != nil {
		return err
	}
	m.state = copy
	return nil
}

// testDriver runs Selector groups: those in groups, and any group a
// deployment replays a choice for.
type testDriver struct {
	mu     sync.Mutex
	active session.Deployment
	groups map[string][]string
}

func (d *testDriver) Prepare(_ context.Context, c session.Candidate) (session.Deployment, error) {
	return session.Deployment{ID: rand.Text(), PlanID: c.PlanID, MixedPort: 12000}, nil
}
func (d *testDriver) Activate(_ context.Context, p session.Deployment) (session.ActivateResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p.Selections = maps.Clone(p.Selections)
	if p.Selections == nil {
		p.Selections = map[string]session.SelectionIntent{}
	}
	d.active = p
	return session.ActivateResult{AppliedSelections: maps.Clone(p.Selections)}, nil
}
func (d *testDriver) Observe(context.Context) (session.Observation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	groups := map[string]session.ObservedGroup{}
	for name, members := range d.groups {
		groups[name] = session.ObservedGroup{Type: "Selector", Now: members[0], All: members}
	}
	for name, intent := range d.active.Selections {
		g := groups[name]
		g.Type, g.Now = "Selector", intent.Member
		if !slices.Contains(g.All, intent.Member) {
			g.All = append(slices.Clone(g.All), intent.Member)
		}
		groups[name] = g
	}
	return session.Observation{Running: d.active.ID != "", DeploymentID: d.active.ID, Groups: groups}, nil
}
func (d *testDriver) Select(_ context.Context, group, member string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active.Selections[group] = session.SelectionIntent{Member: member}
	return nil
}
func (d *testDriver) Unpin(context.Context, string) error                        { return nil }
func (*testDriver) ProviderMembers(context.Context) (map[string][]string, error) { return nil, nil }
func (d *testDriver) ReconcileProviders(_ context.Context, p session.Deployment) (session.ActivateResult, error) {
	return session.ActivateResult{Warnings: p.SelectionWarnings}, nil
}
func (d *testDriver) Stop(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active = session.Deployment{}
	return nil
}

func TestV1RestoreRevertsSettingsWhenCatalogRejectsRows(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	current, err := decodePreferences(catalog.Config{"net.mixedPort": 23456})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.settings.replace(current); err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateProfile(t.Context(), catalog.ProfileSettings{Kind: "local_yaml", Name: "original"})
	if err != nil {
		t.Fatal(err)
	}
	// This is valid ZIP v1, but the foreign key fails in the SQLite restore
	// transaction after the portable settings have been staged.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entries := map[string]string{
		"manifest.json": `{"app":"MimoX","format":1,"schema":6,"created":"2026-01-01T00:00:00Z"}`,
		"settings.json": `{"net.mixedPort":45555}`,
		"db.json": `{
            "profiles": [], "nodes": [], "groups": [], "group_additions": [],
            "selections": [], "rules": [], "providers": [], "overrides": [],
            "borrow_group_map": [], "library_picks": [{"nodeId":999}],
            "proxifier_rules": []
        }`,
	}
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var rejection Error
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: buf.Bytes()}, http.StatusUnprocessableEntity, &rejection)
	if rejection.Code != "RestoreFailed" {
		t.Fatalf("unexpected restore status: %+v", rejection)
	}
	onDisk, err := OpenSettings(filepath.Dir(srv.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.snapshot().managed.MixedPort != 23456 || srv.settings.snapshot().managed.MixedPort != 23456 {
		t.Fatal("failed restore changed preferences")
	}
	existing, err := store.Profiles(t.Context())
	if err != nil || len(existing) != 1 || existing[0].ID != id || existing[0].Name != "original" {
		t.Fatalf("failed restore changed catalog: %+v %v", existing, err)
	}
	epoch, err := store.Epoch(t.Context())
	if err != nil || epoch != 0 {
		t.Fatalf("failed restore advanced epoch: %d %v", epoch, err)
	}
}
