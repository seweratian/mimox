package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// schema6 writes the empty catalog 3.0.x creates and runs more in it.
func schema6(t *testing.T, more string) (dir, path string) {
	t.Helper()
	ddl, err := os.ReadFile(filepath.Join("testdata", "schema_v6.sql"))
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	path = filepath.Join(dir, "catalog.db")
	db, err := sql.Open(sqliteDriver, storeDSN(path, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(ddl) + "\nPRAGMA user_version = 6;\n" + more); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func schemaText(t *testing.T, s *Store) []string {
	t.Helper()
	var out []string
	if err := s.Read(t.Context(), func(tx *sql.Tx) error {
		return each(t.Context(), tx, "schema", `SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL`, nil, func(r *sql.Rows) error {
			var text string
			if err := r.Scan(&text); err != nil {
				return err
			}
			out = append(out, text)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestMigratedSchemaIsTheNewSchema(t *testing.T) {
	dir, path := schema6(t, "CREATE TABLE mimox_selection_versions (x);")
	s, err := OpenStore(t.Context(), path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, want := schemaText(t, s), schemaText(t, openTestStore(t))
	if !slices.Equal(got, want) {
		t.Errorf("migrated:\n%s\nnew:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An import 3.0.x never finished goes, and its borrower gets the default
// rules; a subscription that has not been fetched yet stays.
func TestMigrationDropsEmptyImports(t *testing.T) {
	dir, path := schema6(t, `INSERT INTO profiles(id,kind,name,rule_source,last_updated_at) VALUES
		(1,'local_yaml','empty',NULL,NULL),(2,'local_yaml','borrower','borrow:1',1),(3,'subscription','new',NULL,NULL);`)
	s, err := OpenStore(t.Context(), path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := profileIDs(t, s); !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("profiles = %v", got)
	}
	snap, err := s.Snapshot(t.Context(), 2)
	if err != nil || snap.Profile.RuleSource == nil || *snap.Profile.RuleSource != "template:bypass_cn" {
		t.Fatalf("borrower: %v %v", snap.Profile.RuleSource, err)
	}
}

func TestFailedMigrationLeavesSchema6(t *testing.T) {
	// A node patch that is no JSON object stops the last step.
	dir, path := schema6(t, `INSERT INTO profiles(id,kind,name) VALUES(1,'library','L');
INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core,mihomo_spec,user_patch) VALUES(1,'user','ss','n','f','c','{}','"dialer-proxy"');`)
	if s, err := OpenStore(t.Context(), path, dir); err == nil {
		s.Close()
		t.Fatal("migrated a damaged catalog")
	}
	for _, name := range []string{"catalog.db", "catalog.v6.db"} {
		db, err := sql.Open(sqliteDriver, storeDSN(filepath.Join(dir, name), "ro"))
		if err != nil {
			t.Fatal(err)
		}
		var version, count int
		err = errors.Join(db.QueryRow("PRAGMA user_version").Scan(&version), db.QueryRow("SELECT count(caps) FROM nodes").Scan(&count), db.Close())
		if err != nil || version != 6 || count != 1 {
			t.Errorf("%s: schema %d, %d nodes, %v", name, version, count, err)
		}
	}
}

func TestOpenStoreRefusesOtherSchemas(t *testing.T) {
	for _, version := range []string{"5", "8"} {
		dir, path := schema6(t, "PRAGMA user_version = "+version+";")
		if s, err := OpenStore(context.Background(), path, dir); err == nil {
			s.Close()
			t.Errorf("opened schema %s", version)
		}
		if files, _ := filepath.Glob(filepath.Join(dir, "*.v*")); len(files) != 0 {
			t.Errorf("schema %s left %v", version, files)
		}
	}
}
