package archive

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func createLegacyV6DB(t *testing.T, dir string, schemaVersion int) string {
	t.Helper()
	dbPath := filepath.Join(dir, "mimox.sqlite")
	// Use a temporary store in a sibling dir solely to extract the exact v6 DDL?
	// Even cleaner: open a standalone SQLite database with the exact legacy v6 tables
	// (without any V3 mimox_control_* tables) just like Flutter Drift v6.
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
	if _, err := db.Exec(`PRAGMA user_version = ` + string(rune('0'+schemaVersion))); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func sha256File(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestExportLegacySQLiteReadOnlyAndRestoresIntoV3(t *testing.T) {
	ctx := t.Context()
	legacyDir := t.TempDir()
	dbPath := createLegacyV6DB(t, legacyDir, 6)

	if err := os.MkdirAll(filepath.Join(legacyDir, "sources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "sources", "lender.yaml"), []byte("proxies: []\n"), 0600); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO profiles(id,kind,name,raw_rel_path,rule_source) VALUES(1,'local_yaml','Lender','sources/lender.yaml',NULL)`,
		`INSERT INTO profiles(id,kind,name,raw_rel_path,rule_source) VALUES(2,'subscription','MainSub','raw/missing.yaml','borrow:1')`,
		`INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core,mihomo_spec,favorite) VALUES(10,1,'subscription','socks5','NodeA','f1','c1','{"name":"NodeA","type":"socks5","server":"192.0.2.1","port":1080}',1)`,
		`INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core,mihomo_spec) VALUES(20,2,'subscription','socks5','NodeB','f2','c2','{"name":"NodeB","type":"socks5","server":"192.0.2.2","port":1080}')`,
		`INSERT INTO groups(id,profile_id,source,name,spec_json,members_json) VALUES(1,1,'upstream','Proxy','{"type":"select"}','[{"node":10},{"builtin":"DIRECT"}]')`,
		`INSERT INTO groups(id,profile_id,source,name,spec_json,members_json) VALUES(2,2,'upstream','Main','{"type":"select"}','[{"node":20},{"builtin":"DIRECT"}]')`,
		`INSERT INTO selections(profile_id,group_name,member,fixed) VALUES(2,'Main','{"node":20}',1)`,
		`INSERT INTO rules(id,profile_id,source,position,sort_order,raw,enabled) VALUES(1,1,'upstream','tail',0,'MATCH,Proxy',1)`,
		`INSERT INTO overrides(id,name,scope,profile_id,kind,content,enabled,priority) VALUES(1,'Extra','profile',2,'yaml_merge','log-level: info',1,10)`,
		`INSERT INTO borrow_group_map(profile_id,source_profile_id,group_name,mode,member_ids_json,user_set) VALUES(2,1,'Proxy','all_nodes',NULL,1)`,
		`INSERT INTO applied_configs(id,profile_id,created_at,content_hash,rel_path,status) VALUES(1,2,100,'abc','run/old.yaml','last_good')`,
	}
	for _, stmt := range seed {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed %s: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Freeze mtime in the past so any accidental write would noticeably change it.
	past := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(dbPath, past, past); err != nil {
		t.Fatal(err)
	}
	beforeHash := sha256File(t, dbPath)
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	zipBytes, err := ExportLegacySQLite(ctx, dbPath, legacyDir, Options{Settings: map[string]any{"webdav.pass": "secret"}})
	if err != nil {
		t.Fatalf("ExportLegacySQLite: %v", err)
	}

	afterHash := sha256File(t, dbPath)
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if beforeHash != afterHash {
		t.Fatal("legacy database contents changed during read-only export")
	}
	if !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatalf("legacy database mtime changed: %v -> %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	prepared, err := PrepareRestore(zipBytes, "")
	if err != nil {
		t.Fatalf("PrepareRestore: %v", err)
	}
	if _, leaked := prepared.Settings()["webdav.pass"]; leaked {
		t.Fatal("webdav.pass leaked into legacy export")
	}
	profiles, nodes, overrides, rules := prepared.Counts()
	if profiles != 2 || nodes != 2 || overrides != 1 || rules != 1 {
		t.Fatalf("counts = (%d,%d,%d,%d), want (2,2,1,1)", profiles, nodes, overrides, rules)
	}

	v3Store := archiveStore(t)
	if _, err := prepared.Apply(ctx, v3Store, Options{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	snap, err := v3Store.Snapshot(ctx, 2)
	if err != nil {
		t.Fatalf("Snapshot migrated profile: %v", err)
	}
	if snap.Profile.Name != "MainSub" || snap.Lender == nil || snap.Lender.ID != 1 || len(snap.Overrides) != 1 || snap.BorrowMap["Proxy"].Mode != "all_nodes" {
		t.Fatalf("unexpected migrated snapshot: %+v", snap)
	}
	detail, err := v3Store.Detail(ctx, 1)
	if err != nil {
		t.Fatalf("Detail lender: %v", err)
	}
	if len(detail.Nodes) != 1 || !detail.Nodes[0].Favorite {
		t.Fatalf("unexpected migrated lender detail: %+v", detail)
	}
	_ = catalog.Config{}
}

func TestExportLegacySQLiteRejectsWrongSchemaAndTraversal(t *testing.T) {
	ctx := t.Context()

	t.Run("missing file", func(t *testing.T) {
		_, err := ExportLegacySQLite(ctx, filepath.Join(t.TempDir(), "nope.sqlite"), "", Options{})
		if !errors.Is(err, ErrLegacyDBNotFound) {
			t.Fatalf("err = %v, want ErrLegacyDBNotFound", err)
		}
	})

	t.Run("non-v6 schema", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := createLegacyV6DB(t, dir, 5)
		_, err := ExportLegacySQLite(ctx, dbPath, dir, Options{})
		if !errors.Is(err, ErrUnsupportedLegacySchema) {
			t.Fatalf("err = %v, want ErrUnsupportedLegacySchema", err)
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		for _, evil := range []string{"../secret.txt", "raw/../secret.txt", "/etc/passwd", `raw\..\secret.txt`} {
			dir := t.TempDir()
			dbPath := createLegacyV6DB(t, dir, 6)
			db, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`INSERT INTO profiles(id,kind,name,raw_rel_path) VALUES(1,'local_yaml','Evil',?)`, evil)
			if err != nil {
				t.Fatal(err)
			}
			_ = db.Close()
			_, err = ExportLegacySQLite(ctx, dbPath, dir, Options{})
			if !errors.Is(err, ErrInvalidLegacyPath) {
				t.Errorf("evil path %q: err = %v, want ErrInvalidLegacyPath", evil, err)
			}
		}
	})
}
