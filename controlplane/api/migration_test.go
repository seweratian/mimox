package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func seedLegacyDBForAPI(t *testing.T, dir string, version int) string {
	t.Helper()
	dbPath := filepath.Join(dir, "mimox.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ddl := `
CREATE TABLE "profiles" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "kind" TEXT NOT NULL, "name" TEXT NOT NULL, "url" TEXT NULL, "user_agent" TEXT NULL, "update_interval_min" INTEGER NULL, "auto_update" INTEGER NOT NULL DEFAULT 1 CHECK ("auto_update" IN (0, 1)), "use_proxy_update" INTEGER NOT NULL DEFAULT 0 CHECK ("use_proxy_update" IN (0, 1)), "last_updated_at" INTEGER NULL, "last_error" TEXT NULL, "source_format" TEXT NULL, "raw_rel_path" TEXT NULL, "base_extra_json" TEXT NOT NULL DEFAULT '{}', "info_upload" INTEGER NULL, "info_download" INTEGER NULL, "info_total" INTEGER NULL, "info_expire" INTEGER NULL, "web_page_url" TEXT NULL, "rule_source" TEXT NULL, "primary_group" TEXT NULL, "sort_order" INTEGER NOT NULL DEFAULT 0, "is_active" INTEGER NOT NULL DEFAULT 0 CHECK ("is_active" IN (0, 1)), "solo_node" INTEGER NULL);
CREATE TABLE "nodes" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "owner_profile" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "type" TEXT NOT NULL, "upstream_name" TEXT NOT NULL, "upstream_id" TEXT NULL, "fp_full" TEXT NOT NULL, "fp_core" TEXT NOT NULL, "mihomo_spec" TEXT NULL, "xray_outbound" TEXT NULL, "source_raw" TEXT NULL, "caps" INTEGER NOT NULL DEFAULT 0, "engine" TEXT NOT NULL DEFAULT 'mihomo', "user_patch" TEXT NULL, "remark" TEXT NULL, "favorite" INTEGER NOT NULL DEFAULT 0 CHECK ("favorite" IN (0, 1)), "hidden" INTEGER NOT NULL DEFAULT 0 CHECK ("hidden" IN (0, 1)), "stale" INTEGER NOT NULL DEFAULT 0 CHECK ("stale" IN (0, 1)), "needs_review" INTEGER NOT NULL DEFAULT 0 CHECK ("needs_review" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0, "last_delay_ms" INTEGER NULL, "last_tested_at" INTEGER NULL);
CREATE TABLE "groups" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "name" TEXT NOT NULL, "spec_json" TEXT NOT NULL, "members_json" TEXT NOT NULL, "hidden" INTEGER NOT NULL DEFAULT 0 CHECK ("hidden" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0);
CREATE TABLE "group_additions" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "member" TEXT NOT NULL, "position" TEXT NOT NULL DEFAULT 'tail', "orphaned" INTEGER NOT NULL DEFAULT 0 CHECK ("orphaned" IN (0, 1)));
CREATE TABLE "selections" ("profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "member" TEXT NOT NULL, "fixed" INTEGER NOT NULL DEFAULT 0 CHECK ("fixed" IN (0, 1)), PRIMARY KEY ("profile_id", "group_name"));
CREATE TABLE "rules" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "source" TEXT NOT NULL, "position" TEXT NOT NULL, "sort_order" INTEGER NOT NULL, "raw" TEXT NOT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)));
CREATE TABLE "providers" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "kind" TEXT NOT NULL, "name" TEXT NOT NULL, "spec_json" TEXT NOT NULL, "source" TEXT NOT NULL, "cache_rel_path" TEXT NULL);
CREATE TABLE "overrides" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL, "scope" TEXT NOT NULL, "profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE CASCADE, "kind" TEXT NOT NULL, "content" TEXT NOT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)), "priority" INTEGER NOT NULL DEFAULT 0);
CREATE TABLE "borrow_group_map" ("profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "source_profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "group_name" TEXT NOT NULL, "mode" TEXT NOT NULL, "member_ids_json" TEXT NULL, "user_set" INTEGER NOT NULL DEFAULT 0 CHECK ("user_set" IN (0, 1)), PRIMARY KEY ("profile_id", "group_name"));
CREATE TABLE "applied_configs" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "profile_id" INTEGER NOT NULL REFERENCES profiles (id) ON DELETE CASCADE, "created_at" INTEGER NOT NULL, "content_hash" TEXT NOT NULL, "rel_path" TEXT NOT NULL, "status" TEXT NOT NULL, "error" TEXT NULL);
CREATE TABLE "library_picks" ("node_id" INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE, "sort_order" INTEGER NOT NULL DEFAULT 0, PRIMARY KEY ("node_id"));
CREATE TABLE "proxifier_rules" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL DEFAULT '', "match_kind" TEXT NOT NULL, "pattern" TEXT NOT NULL, "children" INTEGER NOT NULL DEFAULT 0 CHECK ("children" IN (0, 1)), "protocols" TEXT NOT NULL DEFAULT 'tcp,udp', "action" TEXT NOT NULL, "target_profile_id" INTEGER NULL REFERENCES profiles (id) ON DELETE SET NULL, "target_group" TEXT NULL, "enabled" INTEGER NOT NULL DEFAULT 1 CHECK ("enabled" IN (0, 1)), "sort_order" INTEGER NOT NULL DEFAULT 0);
`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = ` + string(rune('0'+version))); err != nil {
		t.Fatal(err)
	}
	if version == 6 {
		stmts := []string{
			`INSERT INTO profiles(id,kind,name) VALUES(1,'local_yaml','LegacyProfile')`,
			`INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core,mihomo_spec) VALUES(10,1,'subscription','socks5','LegacyNode','f','c','{"name":"LegacyNode","type":"socks5","server":"192.0.2.1","port":1080}')`,
			`INSERT INTO groups(id,profile_id,source,name,spec_json,members_json) VALUES(1,1,'upstream','Main','{"type":"select"}','[{"node":10},{"builtin":"DIRECT"}]')`,
			`INSERT INTO rules(id,profile_id,source,position,sort_order,raw,enabled) VALUES(1,1,'upstream','tail',0,'MATCH,Main',1)`,
			`INSERT INTO overrides(id,name,scope,profile_id,kind,content,enabled,priority) VALUES(1,'Ov','profile',1,'yaml_merge','log-level: warning',1,1)`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dbPath
}

func TestMigrationLegacyEndpoint(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})

	legacyDir := t.TempDir()
	dbPath := seedLegacyDBForAPI(t, legacyDir, 6)
	past := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(dbPath, past, past); err != nil {
		t.Fatal(err)
	}
	origBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	origHash := sha256.Sum256(origBytes)

	// Start a session first to verify SessionActive conflict protection.
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Current", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	startReq := session.Request{ClientID: "mig", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", startReq, http.StatusAccepted, nil)
	ready := getTerminal(t, srv, startReq)
	if ready.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", ready)
	}

	var reject Error
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath}, http.StatusConflict, &reject)
	if reject.Code != "SessionActive" {
		t.Fatalf("active session migration = %+v, want SessionActive", reject)
	}

	// Stop the session, then migrate cleanly.
	stopReq := session.Request{ClientID: "mig", RequestID: "stop", Command: "stop", ExpectedGeneration: ready.Generation}
	call(t, srv, http.MethodPost, "/v1/session/submit", stopReq, http.StatusAccepted, nil)
	if stopped := getTerminal(t, srv, stopReq); stopped.Status != session.Succeeded {
		t.Fatalf("stop failed: %+v", stopped)
	}

	// The catalog already holds "Current": overwriting it needs a confirmed replace.
	var notEmpty struct {
		Code     string `json:"code"`
		Profiles ID     `json:"profiles"`
	}
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir}, http.StatusConflict, &notEmpty)
	if notEmpty.Code != "CatalogNotEmpty" || notEmpty.Profiles != 1 {
		t.Fatalf("migration over a non-empty catalog = %+v", notEmpty)
	}
	if profiles, _ := store.Profiles(t.Context()); len(profiles) != 1 || profiles[0].Name != "Current" {
		t.Fatalf("refused migration changed the catalog: %+v", profiles)
	}

	var res LegacyMigrationResponse
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir, Replace: true}, http.StatusOK, &res)
	if res.CatalogEpoch <= 0 || res.Profiles != 1 || res.Nodes != 1 || res.Overrides != 1 || res.Rules != 1 {
		t.Fatalf("unexpected migration response: %+v", res)
	}
	if !strings.HasPrefix(res.BackupPath, "backups/pre-migration-") || !strings.HasSuffix(res.BackupPath, ".zip") {
		t.Fatalf("backup path = %q", res.BackupPath)
	}
	backup, err := os.ReadFile(filepath.Join(store.DataDir(), filepath.FromSlash(res.BackupPath)))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := archive.PrepareRestore(backup, "")
	if err != nil {
		t.Fatalf("backup is not a restorable archive: %v", err)
	}
	if profiles, _, _, _ := saved.Counts(); profiles != 1 {
		t.Fatalf("backup holds %d profiles, want the replaced one", profiles)
	}
	if profiles, _ := store.Profiles(t.Context()); len(profiles) != 1 || profiles[0].Name != "LegacyProfile" {
		t.Fatalf("catalog after replace = %+v", profiles)
	}

	// Verify the legacy database file was never modified.
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(afterBytes) != origHash {
		t.Fatal("legacy database modified during API migration")
	}

	// Verify migrated profile compiles via /v1/compile/preview.
	var preview struct {
		PlanID string `json:"planId"`
	}
	call(t, srv, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: 1}, http.StatusOK, &preview)
	if preview.PlanID == "" {
		t.Fatal("migrated profile did not produce a compile plan")
	}

	// Verify wrong schema & missing file error mapping.
	badDB := seedLegacyDBForAPI(t, t.TempDir(), 5)
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: badDB}, http.StatusUnprocessableEntity, &reject)
	if reject.Code != "UnsupportedSchema" {
		t.Fatalf("wrong schema = %+v, want UnsupportedSchema", reject)
	}
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: filepath.Join(t.TempDir(), "missing.sqlite")}, http.StatusNotFound, &reject)
	if reject.Code != "LegacyDatabaseNotFound" {
		t.Fatalf("missing db = %+v, want LegacyDatabaseNotFound", reject)
	}

	// Verify hello advertises migration.legacy.
	var hello struct {
		Operations []string `json:"operations"`
	}
	call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &hello)
	found := false
	for _, op := range hello.Operations {
		if op == "migration.legacy" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("hello missing migration.legacy")
	}
}

func TestMigrationIntoAnEmptyCatalogNeedsNoReplaceOrBackup(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	legacyDir := t.TempDir()
	dbPath := seedLegacyDBForAPI(t, legacyDir, 6)
	var res LegacyMigrationResponse
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir}, http.StatusOK, &res)
	if res.Profiles != 1 || res.BackupPath != "" {
		t.Fatalf("migration into an empty catalog = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(store.DataDir(), "backups")); !os.IsNotExist(err) {
		t.Fatalf("an empty catalog was backed up: %v", err)
	}
}

// A background refresh that finishes its download while a migration sits
// between its backup and its restore must not commit: it waits at the
// shared gate, then finds the restored catalog epoch and stops cleanly.
func TestRefreshCannotCommitBetweenMigrationBackupAndRestore(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	fetched := make(chan struct{}, 4)
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies:\n  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
			"proxy-groups:\n  - {name: Group, type: select, proxies: [Fixture]}\nrules: [\"MATCH,Group\"]\n"))
		fetched <- struct{}{}
	}))
	defer subscription.Close()
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL}, http.StatusCreated, &profile)
	<-fetched

	legacyDir := t.TempDir()
	dbPath := seedLegacyDBForAPI(t, legacyDir, 6)
	paused, resume := make(chan struct{}), make(chan struct{})
	srv.afterMigrationBackup = func() {
		close(paused)
		<-resume
	}
	migrated := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		body, _ := json.Marshal(LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir, Replace: true})
		r := httptest.NewRequest(http.MethodPost, "/v1/migration/legacy", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer test-token")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		migrated <- rec
	}()
	<-paused // backup written, restore not started

	waitingOnGate := make(chan struct{})
	var once sync.Once
	srv.onGateWait = func() { once.Do(func() { close(waitingOnGate) }) }
	refreshed := make(chan error, 1)
	go func() {
		_, err := srv.Refresh(context.Background(), int64(profile.ID), nil)
		refreshed <- err
	}()
	select {
	case <-waitingOnGate: // downloaded and parsed, queued behind the migration
	case err := <-refreshed:
		t.Fatalf("refresh ended without waiting on the migration's gate: %v", err)
	}
	select {
	case err := <-refreshed:
		t.Fatalf("refresh finished while the migration held the catalog: %v", err)
	default:
	}

	close(resume)
	rec := <-migrated
	if rec.Code != http.StatusOK {
		t.Fatalf("migration = %d %s", rec.Code, rec.Body.String())
	}
	if err := <-refreshed; !errors.Is(err, catalog.ErrStaleEpoch) {
		t.Fatalf("refresh after the restore = %v, want ErrStaleEpoch", err)
	}
	var res LegacyMigrationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if profiles, _ := store.Profiles(t.Context()); len(profiles) != 1 || profiles[0].Name != "LegacyProfile" {
		t.Fatalf("catalog after migration = %+v", profiles)
	}
	backup, err := os.ReadFile(filepath.Join(store.DataDir(), filepath.FromSlash(res.BackupPath)))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := archive.PrepareRestore(backup, "")
	if err != nil {
		t.Fatal(err)
	}
	if profiles, nodes, _, _ := saved.Counts(); profiles != 1 || nodes != 1 {
		t.Fatalf("backup holds %d profiles and %d nodes, want the imported subscription", profiles, nodes)
	}
}

// A provider without a profile is portable data too: it must not be
// dropped by a migration that was not confirmed.
func TestMigrationTreatsAStandaloneProviderAsData(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO providers(kind,name,spec_json,source) VALUES('rule','Shared','{"type":"http"}','user')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyDir := t.TempDir()
	dbPath := seedLegacyDBForAPI(t, legacyDir, 6)
	var notEmpty struct {
		Code      string `json:"code"`
		Profiles  ID     `json:"profiles"`
		Providers ID     `json:"providers"`
	}
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir}, http.StatusConflict, &notEmpty)
	if notEmpty.Code != "CatalogNotEmpty" || notEmpty.Profiles != 0 || notEmpty.Providers != 1 {
		t.Fatalf("migration over a standalone provider = %+v", notEmpty)
	}
	var res LegacyMigrationResponse
	call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir, Replace: true}, http.StatusOK, &res)
	backup, err := os.ReadFile(filepath.Join(store.DataDir(), filepath.FromSlash(res.BackupPath)))
	if err != nil {
		t.Fatalf("replace without a backup: %+v, %v", res, err)
	}
	if _, err := archive.PrepareRestore(backup, ""); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(backup), int64(len(backup)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		found = found || bytes.Contains(data, []byte(`"Shared"`))
	}
	if !found {
		t.Fatal("backup misses the standalone provider")
	}
}

// An empty node library holds nothing to lose, so it does not block a
// migration; anything the user put in it does.
func TestMigrationOverAnEmptyLibrary(t *testing.T) {
	for _, withOverride := range []bool{true, false} {
		srv, store := testAPI(t)
		setCoordinator(t, srv, store, &testDriver{}, session.State{})
		lib, err := store.EnsureLibrary(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if withOverride {
			call(t, srv, http.MethodPost, "/v1/overrides/upsert", map[string]any{"profileId": ID(lib), "name": "mine", "kind": "yaml_merge", "content": "log-level: warning"}, http.StatusOK, nil)
		}
		legacyDir := t.TempDir()
		dbPath := seedLegacyDBForAPI(t, legacyDir, 6)
		if withOverride {
			var notEmpty struct {
				Code      string `json:"code"`
				Profiles  ID     `json:"profiles"`
				Overrides ID     `json:"overrides"`
			}
			call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir}, http.StatusConflict, &notEmpty)
			if notEmpty.Code != "CatalogNotEmpty" || notEmpty.Profiles != 1 || notEmpty.Overrides != 1 {
				t.Fatalf("migration over a library with an override = %+v", notEmpty)
			}
			continue
		}
		var res LegacyMigrationResponse
		call(t, srv, http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: dbPath, LegacyDataDir: legacyDir}, http.StatusOK, &res)
		if res.Profiles != 1 || res.BackupPath != "" {
			t.Fatalf("migration over an empty library = %+v", res)
		}
	}
}
