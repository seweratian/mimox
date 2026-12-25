package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
)

func archiveStore(t *testing.T) *catalog.Store {
	t.Helper()
	dir := t.TempDir()
	s, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

// restore reads the archive and applies it, the two steps the API takes.
func restore(ctx context.Context, store *catalog.Store, data []byte, opts Options) (map[string]any, error) {
	prepared, err := PrepareRestore(data, opts.Passphrase)
	if err != nil {
		return nil, err
	}
	return prepared.Apply(ctx, store, opts)
}

func TestArchiveRestoresDartLayoutAndPreservesIDs(t *testing.T) {
	ctx := t.Context()
	from, to := archiveStore(t), archiveStore(t)
	const id = int64(7)
	const wideID = 9007199254740993
	const source = "proxies: []\n"
	if err := os.MkdirAll(filepath.Join(from.DataDir(), "raw"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from.DataDir(), "raw", "source.yaml"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(from.DataDir(), "mihomo", "providers"), 0700); err != nil {
		t.Fatal(err)
	}
	for p, v := range map[string]string{"providers/sample.yaml": "fixture-cache", "config.yaml": "do not export"} {
		if err := os.WriteFile(filepath.Join(from.DataDir(), "mihomo", filepath.FromSlash(p)), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	err := from.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO profiles(id,kind,name,auto_update) VALUES(?,'local_yaml','Fixture',0)`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_core,fp_full)
            VALUES(?,?,'subscription','ss','Fixture','core','full')`, int64(wideID), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profiles SET raw_rel_path='raw/source.yaml' WHERE id=?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO applied_configs(profile_id,created_at,content_hash,rel_path,status)
            VALUES(?,1,'fixture','run/fixture','last_good')`, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Passphrase: "synthetic", Settings: map[string]any{"webdav.pass": "drop", "fixture": true}}
	data, err := Export(ctx, from, opts)
	if err != nil {
		t.Fatal(err)
	}
	c, err := readBackup(data, opts.Passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if c.tables["applied_configs"] != nil || c.tables["profiles"][0]["rawRelPath"] != "raw/source.yaml" ||
		c.tables["nodes"][0]["id"] != json.Number("9007199254740993") || c.tables["profiles"][0]["autoUpdate"] != false {
		t.Fatal("exported rows differ from ZIP v1 schema")
	}
	if _, ok := c.files["mihomo/config.yaml"]; ok {
		t.Fatal("exported generated runtime config")
	}
	if _, err := restore(ctx, to, data, Options{Passphrase: "incorrect"}); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("wrong password: %v", err)
	}
	settings, err := restore(ctx, to, data, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(settings, map[string]any{"fixture": true}) {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	var restoredRaw string
	err = to.Read(ctx, func(tx *sql.Tx) error {
		var epoch int64
		if err := tx.QueryRowContext(ctx, "SELECT catalog_epoch FROM mimox_control_meta").Scan(&epoch); err != nil {
			return err
		}
		if epoch != 1 {
			t.Errorf("restore epoch %d, want 1", epoch)
		}
		return tx.QueryRowContext(ctx, "SELECT raw_rel_path FROM profiles WHERE id=?", id).Scan(&restoredRaw)
	})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{restoredRaw: source, "mihomo/providers/sample.yaml": "fixture-cache"} {
		bytes, err := os.ReadFile(filepath.Join(to.DataDir(), filepath.FromSlash(p)))
		if err != nil || string(bytes) != want {
			t.Fatalf("restore file %q: %q, %v", p, bytes, err)
		}
	}
	snap, err := to.Snapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].ID != wideID {
		t.Fatal("64-bit stored ID changed during restore")
	}
}

func TestRestoreRollsBackOnInvalidDatabaseReference(t *testing.T) {
	ctx := t.Context()
	dest := archiveStore(t)
	id := catalogtest.LocalYAML(t, dest, "Original")
	tables := fixtureTables()
	tables["profiles"] = []map[string]any{{"id": 1, "name": "Replacement", "kind": "local_yaml", "rawRelPath": "raw/fixture.yaml"}}
	tables["providers"] = []map[string]any{{"id": 1, "profileId": 999, "name": "Fixture", "kind": "rule", "specJson": "{}", "source": "subscription"}}
	data := legacyZIP(t, tables, []testMember{{"files/raw/fixture.yaml", "fixture"}})
	if _, err := restore(ctx, dest, data, Options{}); err == nil {
		t.Fatal("invalid foreign key permitted")
	}
	snap, err := dest.Snapshot(ctx, id)
	if err != nil || snap.Profile.Name != "Original" {
		t.Fatalf("old database not preserved: %v", err)
	}
	files, err := os.ReadDir(filepath.Join(dest.DataDir(), "raw"))
	if err != nil || len(files) != 1 { // the profile's own source
		t.Fatalf("raw restore staging leaked: %v, %v", files, err)
	}
}

func TestRestoreZIPProducedByDart(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "v3a", "data02")
	data, err := os.ReadFile(filepath.Join(fixture, "legacy.zip"))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := os.ReadFile(filepath.Join(fixture, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected struct{ RevisionBefore string }
	if err := json.Unmarshal(ref, &expected); err != nil {
		t.Fatal(err)
	}
	s := archiveStore(t)
	ctx := t.Context()
	settings, err := restore(ctx, s, data, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if settings["fixture"] != true {
		t.Fatal("legacy fixture preferences were not restored")
	}
	err = s.Read(ctx, func(tx *sql.Tx) error {
		revision, err := catalog.Revision(ctx, tx)
		if err == nil && revision != expected.RevisionBefore {
			t.Errorf("restored revision %s, Dart oracle %s", revision, expected.RevisionBefore)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRollsBackEarlierCacheReplacements(t *testing.T) {
	ctx := t.Context()
	s := archiveStore(t)
	id := catalogtest.LocalYAML(t, s, "Original")
	mihomo := filepath.Join(s.DataDir(), "mihomo")
	if err := os.MkdirAll(filepath.Join(mihomo, "z-cache"), 0700); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(mihomo, "a-cache")
	if err := os.WriteFile(cache, []byte("original cache"), 0600); err != nil {
		t.Fatal(err)
	}
	tables := fixtureTables()
	tables["profiles"] = []map[string]any{{"id": 1, "name": "Replacement", "kind": "local_yaml"}}
	payload := legacyZIP(t, tables, []testMember{
		{"files/mihomo/a-cache", "replacement cache"},
		{"files/mihomo/z-cache", "conflicts with directory"},
	})
	if _, err := restore(ctx, s, payload, Options{}); err == nil {
		t.Fatal("restored across a cache path conflict")
	}
	snap, err := s.Snapshot(ctx, id)
	if err != nil || snap.Profile.Name != "Original" {
		t.Fatalf("cache error changed the database: %v", err)
	}
	content, err := os.ReadFile(cache)
	if err != nil || string(content) != "original cache" {
		t.Fatalf("previous cache was lost: %v", err)
	}
}

func TestPrepareRestoreChecksTheLibraryAndItsSingleNode(t *testing.T) {
	lib := func(id int, solo any) map[string]any {
		return map[string]any{"id": id, "kind": "library", "name": "节点库", "soloNode": solo}
	}
	sub := map[string]any{"id": 2, "kind": "subscription", "name": "Sub"}
	node := func(id, owner int, source string) map[string]any {
		return map[string]any{"id": id, "ownerProfile": owner, "source": source, "type": "ss", "upstreamName": "n", "fpFull": "f", "fpCore": "c"}
	}
	cases := []struct {
		name     string
		profiles []map[string]any
		nodes    []map[string]any
		ok       bool
	}{
		{"own single node", []map[string]any{lib(1, 10), sub}, []map[string]any{node(10, 1, "user")}, true},
		{"two libraries", []map[string]any{lib(1, nil), lib(3, nil)}, nil, false},
		{"single node on a subscription", []map[string]any{lib(1, nil), {"id": 2, "kind": "subscription", "name": "Sub", "soloNode": 10}}, []map[string]any{node(10, 2, "subscription")}, false},
		{"missing single node", []map[string]any{lib(1, 11)}, []map[string]any{node(10, 1, "user")}, false},
		{"single node of another profile", []map[string]any{lib(1, 10), sub}, []map[string]any{node(10, 2, "user")}, false},
		{"single node not the user's", []map[string]any{lib(1, 10)}, []map[string]any{node(10, 1, "subscription")}, false},
	}
	for _, c := range cases {
		tables := fixtureTables()
		tables["profiles"] = c.profiles
		if c.nodes != nil {
			tables["nodes"] = c.nodes
		}
		_, err := PrepareRestore(legacyZIP(t, tables, nil), "")
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
