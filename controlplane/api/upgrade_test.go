package api

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// The data directory, archive and plans of a real 3.0.0 (generate.go.txt
// beside them wrote them at that tag).
var upgradeFixture = filepath.Join("..", "..", "testdata", "upgrade", "v3.0.0")

// upgradedAPI opens dir as a daemon start does.
func upgradedAPI(t *testing.T, dir string) (*Server, *catalog.Store) {
	t.Helper()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	settings, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecoverRestore(t.Context(), store, settings); err != nil {
		t.Fatal(err)
	}
	return New(store, nil, settings, "test-token"), store
}

func oldDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(upgradeFixture)); err != nil {
		t.Fatal(err)
	}
	return dir
}

// checkUpgraded compares srv with what 3.0.0 compiled and showed.
func checkUpgraded(t *testing.T, srv *Server, store *catalog.Store) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(upgradeFixture, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		Plans map[ID]string
		Views map[string]any
	}
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	if len(expected.Plans) != 3 {
		t.Fatalf("%d recorded plans", len(expected.Plans))
	}
	for id, plan := range expected.Plans {
		res, err := srv.settings.compile(t.Context(), store, int64(id))
		if err != nil || res.PlanID == nil {
			t.Errorf("profile %d: %v %v", id, res.Error, err)
			continue
		}
		// The ID also names the engines, which have moved on since 3.0.0.
		encoded, err := compiler.CanonicalJSON(catalog.Config{"format": compiler.PlanFormatVersion, "generator": compiler.GeneratorVersion,
			"backend": "mihomo/v1.19.34+xray-core/v1.260327.0", "plan": res.Plan})
		if err != nil {
			t.Fatal(err)
		}
		if now := fmt.Sprintf("%x", sha256.Sum256([]byte(encoded))); now != plan {
			t.Errorf("profile %d: plan %s, 3.0.0 had %s", id, now, plan)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(expected.Views)) {
		var got any
		call(t, srv, "GET", path, nil, 200, &got)
		sameWhereRecorded(t, path, got, expected.Views[path])
	}
	m := srv.settings.snapshot().managed
	if m.MixedPort != 17890 || !m.AllowLan || *m.LanUser != "u" || *m.LanPassword != "synthetic" || m.LANAddress != "192.168.1.2" ||
		m.TunMtu != 1400 || m.DelayTimeoutMS != 4000 || m.Sniffer || m.Advanced["unified-delay"] != true || len(m.NodePlaces) != 1 {
		t.Errorf("settings: %+v", m)
	}
	if in := srv.settings.snapshot().inbounds; in != (session.Inbounds{Mixed: 17890, SOCKS: 17891, User: "u", Password: "synthetic", Address: "192.168.1.2"}) {
		t.Errorf("inbounds: %+v", in)
	}
	rules, err := store.ProcessRules(t.Context())
	if err != nil || len(rules) != 3 {
		t.Fatal(rules, err)
	}
	for i, want := range []catalog.ProcessRule{
		{Name: "forced", Action: "force_group", Enabled: true}, {Name: "tcp only", Action: "direct"}, {Name: "plain", Action: "follow_rules", Enabled: true, Children: true},
	} {
		if r := rules[i]; r.Name != want.Name || r.Action != want.Action || r.Enabled != want.Enabled || r.Children != want.Children {
			t.Errorf("process rule %+v, want %+v", r, want)
		}
	}
}

// sameWhereRecorded lets a view have gained fields since 3.0.0, and nothing else.
func sameWhereRecorded(t *testing.T, at string, got, want any) {
	t.Helper()
	switch want := want.(type) {
	case map[string]any:
		object, _ := got.(map[string]any)
		for key, value := range want {
			if _, ok := object[key]; !ok {
				t.Errorf("%s.%s is gone", at, key)
				continue
			}
			sameWhereRecorded(t, at+"."+key, object[key], value)
		}
	case []any:
		list, _ := got.([]any)
		if len(list) != len(want) {
			t.Errorf("%s has %d items, had %d", at, len(list), len(want))
			return
		}
		for i := range want {
			sameWhereRecorded(t, at, list[i], want[i])
		}
	default:
		if got != want {
			t.Errorf("%s = %v, was %v", at, got, want)
		}
	}
}

func schemaVersionOf(t *testing.T, path string) (version, retired int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='applied_configs'").Scan(&retired); err != nil {
		t.Fatal(err)
	}
	return version, retired
}

func TestUpgradeFromV300(t *testing.T) {
	dir := oldDataDir(t)
	for range 2 { // the second start finds nothing to migrate
		srv, store := upgradedAPI(t, dir)
		checkUpgraded(t, srv, store)
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if version, retired := schemaVersionOf(t, filepath.Join(dir, "catalog.db")); version != 7 || retired != 0 {
		t.Errorf("catalog is at schema %d with %d retired tables", version, retired)
	}
	if version, retired := schemaVersionOf(t, filepath.Join(dir, "catalog.v6.db")); version != 6 || retired != 1 {
		t.Errorf("the copy for 3.0.0 is at schema %d with %d retired tables", version, retired)
	}
}

// Going back to 3.0.x as the data contract describes it finds every source,
// though the upgraded catalog has dropped its own.
func TestRollbackCopyKeepsTheSources(t *testing.T) {
	dir := oldDataDir(t)
	// One source lies where restoring an archive puts it.
	const flat, nested = "raw/local-5a6153c2ff7e1e4f3ee8b2e2dbf3058a.txt", "raw/restore-00000000000000000000000000000000/a.txt"
	if err := os.Mkdir(filepath.Join(dir, filepath.Dir(nested)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, flat), filepath.Join(dir, nested)); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec("UPDATE profiles SET raw_rel_path=? WHERE raw_rel_path=?", nested, flat)
	if err := errors.Join(err, old.Close()); err != nil {
		t.Fatal(err)
	}
	// An upgrade that stopped half way left a part of the copy.
	if err := os.MkdirAll(filepath.Join(dir, "catalog.v6.raw", "stale"), 0700); err != nil {
		t.Fatal(err)
	}

	srv, store := upgradedAPI(t, dir)
	var list []struct{ ID ID }
	call(t, srv, "GET", "/v1/profiles", nil, 200, &list)
	for _, p := range list {
		if err := store.DeleteProfile(t.Context(), int64(p.ID)); err != nil && !errors.Is(err, catalog.ErrLibraryProtected) {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	kept, err := sql.Open("sqlite", filepath.Join(dir, "catalog.v6.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	rows, err := kept.Query("SELECT raw_rel_path FROM profiles WHERE raw_rel_path IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sources := 0
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		sources++
		original := path
		if path == nested {
			original = flat
		} else if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Errorf("the upgraded catalog kept %s, so this proves nothing: %v", path, err)
		}
		want, err := os.ReadFile(filepath.Join(upgradeFixture, original))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "catalog.v6.raw", strings.TrimPrefix(path, "raw/")))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("the copy of %s: %v", path, err)
		}
	}
	if err := rows.Err(); err != nil || sources != 2 {
		t.Errorf("%d sources, %v", sources, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "catalog.v6.raw", "stale")); !os.IsNotExist(err) {
		t.Errorf("the interrupted copy is still there: %v", err)
	}
}

func TestRestoreArchiveOfV300(t *testing.T) {
	backup, err := os.ReadFile(filepath.Join(upgradeFixture, "backup.zip"))
	if err != nil {
		t.Fatal(err)
	}
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	call(t, srv, "POST", "/v1/backup/import", BackupImportRequest{Data: backup}, 200, nil)
	checkUpgraded(t, srv, store)

	// An archive written now holds the same.
	again := call(t, srv, "POST", "/v1/backup/export", BackupExportRequest{}, 200, nil)
	next, nextStore := testAPI(t)
	setCoordinator(t, next, nextStore, &testDriver{}, session.State{})
	call(t, next, "POST", "/v1/backup/import", BackupImportRequest{Data: again}, 200, nil)
	checkUpgraded(t, next, nextStore)
}

// 3.0.0 was killed in a restore and the next start is this version: its
// journal, with settings of the old form, settles either way.
func TestUpgradeFinishesARestoreOfV300(t *testing.T) {
	const journal = `{"version":1,"beforeEpoch":%EPOCH%,"beforeSettings":{"managed":{"mixedPort":17001},"net.inboundsV1":true,"net.fixedMixedPortV1":true},"targetSettings":{"net.mixedPort":17002,"adv.json":"{}"}}`
	for epoch, port := range map[string]int{"0": 17001, "-1": 17002} { // the catalog is at epoch 0
		dir := oldDataDir(t)
		data := []byte(strings.Replace(journal, "%EPOCH%", epoch, 1))
		if err := os.WriteFile(filepath.Join(dir, restoreJournalName), data, 0600); err != nil {
			t.Fatal(err)
		}
		srv, _ := upgradedAPI(t, dir)
		if got := srv.settings.snapshot().managed.MixedPort; got != port {
			t.Errorf("epoch %s: port %d, want %d", epoch, got, port)
		}
		if _, err := os.Stat(filepath.Join(dir, restoreJournalName)); !os.IsNotExist(err) {
			t.Errorf("the journal is still there: %v", err)
		}
	}
}
