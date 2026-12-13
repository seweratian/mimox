package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/archive"
)

// cacheFixture is restoreFixture with provider caches: the archive holds
// a.yaml and c.yaml, the live directory a newer a.yaml and a b.yaml the
// archive never saw.
func cacheFixture(t *testing.T) (srv *Server, cacheDir string, backup []byte, before int64) {
	t.Helper()
	write := func(name, body string) {
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	srv, _, backup, before = restoreFixture(t, func(dataDir string, exporting bool) {
		cacheDir = filepath.Join(dataDir, "mihomo")
		if exporting {
			write("a.yaml", "a from the backup")
			write("c.yaml", "c from the backup")
			return
		}
		write("a.yaml", "a live")
		write("b.yaml", "b live")
		if err := os.Remove(filepath.Join(cacheDir, "c.yaml")); err != nil {
			t.Fatal(err)
		}
	})
	return srv, cacheDir, backup, before
}

func readCaches(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range []string{"a.yaml", "b.yaml", "c.yaml"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			out[name] = string(data)
		}
	}
	return out
}

func leftovers(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func journalStage(t *testing.T, srv *Server) archive.RestoreStage {
	t.Helper()
	data, err := os.ReadFile(srv.settings.journalPath())
	if err != nil {
		t.Fatal(err)
	}
	var j restoreJournal
	if err := json.Unmarshal(data, &j); err != nil || j.Stage == nil {
		t.Fatalf("journal at the crash has no stage: %v", err)
	}
	return *j.Stage
}

// A restore killed while it moves provider caches, or after the catalog
// commit but before its cleanup, restarts with every cache, both staging
// directories and the settings on the side the catalog is on.
func TestRestoreCrashWhileMovingCachesRecoversTheFiles(t *testing.T) {
	previous := map[string]string{"a.yaml": "a live", "b.yaml": "b live"}
	restored := map[string]string{"a.yaml": "a from the backup", "b.yaml": "b live", "c.yaml": "c from the backup"}
	for _, c := range []struct {
		name, point string
		committed   bool
		unpublish   string // moved back to the stage after the crash
	}{
		{"a published, c not, no commit", "cache:a.yaml:published", false, ""},
		{"a saved but not published, no commit", "cache:a.yaml:saved", false, ""},
		{"committed, before cleanup", "committed", true, ""},
		{"committed, c still staged", "committed", true, "c.yaml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, cacheDir, backup, before := cacheFixture(t)
			restoreCrashPoint = func(point string) bool { return point == c.point }
			t.Cleanup(func() { restoreCrashPoint = nil })
			var crash Error
			call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, &crash)
			if crash.Code != "TestCrash" {
				t.Fatalf("restore did not stop at %s: %+v", c.point, crash)
			}
			restoreCrashPoint = nil
			stage := journalStage(t, srv)
			if !slices.Equal(stage.Caches, []string{"a.yaml", "c.yaml"}) || stage.RawPrefix == "" {
				t.Fatalf("journal stage %+v", stage)
			}
			if c.unpublish != "" {
				staged := filepath.Join(cacheDir, stage.CacheStage, "new", c.unpublish)
				if err := os.Rename(filepath.Join(cacheDir, c.unpublish), staged); err != nil {
					t.Fatal(err)
				}
			}
			rawDir := filepath.Join(srv.store.DataDir(), "raw")
			for run := 1; run <= 2; run++ { // the second start must change nothing
				settings, err := restart(t, srv, srv.store)
				if err != nil {
					t.Fatalf("recovery %d: %v", run, err)
				}
				want, port, profiles, epoch := previous, 23333, int64(2), before
				if c.committed {
					want, port, profiles, epoch = restored, 21212, 1, before+1
				}
				if got := readCaches(t, cacheDir); !mapsEqual(got, want) {
					t.Fatalf("recovery %d: caches %v, want %v", run, got, want)
				}
				if left := leftovers(t, cacheDir, ".mimox-restore-"); len(left) != 0 {
					t.Fatalf("recovery %d left %v", run, left)
				}
				raw := leftovers(t, rawDir, "restore-")
				if c.committed != (len(raw) == 1 && "raw/"+raw[0] == stage.RawPrefix) {
					t.Fatalf("recovery %d: raw stage %v (committed %v)", run, raw, c.committed)
				}
				assertRestoreState(t, srv.store, settings, port, profiles, epoch)
			}
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A journal whose stage names reach outside the restore directories is
// refused before anything is touched, and kept for a person to look at.
func TestRecoverRestoreRefusesAStageThatEscapes(t *testing.T) {
	for name, stage := range map[string]string{
		"raw prefix":    `{"rawPrefix":"raw/../../victim"}`,
		"cache stage":   `{"cacheStage":"../victim","caches":["a.yaml"]}`,
		"cache member":  `{"cacheStage":".mimox-restore-0123456789abcdef0123456789abcdef","caches":["../../victim/keep.txt"]}`,
		"absolute":      `{"cacheStage":".mimox-restore-0123456789abcdef0123456789abcdef","caches":["/etc/passwd"]}`,
		"orphan caches": `{"caches":["a.yaml"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, store := testAPI(t)
			dataDir := store.DataDir()
			victim := filepath.Join(filepath.Dir(dataDir), "victim")
			if err := os.MkdirAll(victim, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			epoch, err := store.Epoch(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			journal := `{"version":1,"beforeEpoch":` + itoa(epoch) + `,"beforeSettings":{},"targetSettings":{},"stage":` + stage + `}`
			if err := os.WriteFile(srv.settings.journalPath(), []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := restart(t, srv, store); err == nil {
				t.Fatal("recovery accepted a stage outside its directories")
			}
			if data, err := os.ReadFile(filepath.Join(victim, "keep.txt")); err != nil || string(data) != "keep" {
				t.Fatalf("a file outside the data directory was touched: %v", err)
			}
			if _, err := os.Stat(srv.settings.journalPath()); err != nil {
				t.Fatalf("the journal was not kept: %v", err)
			}
		})
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A restore whose rollback cannot put a cache back keeps the journal and
// refuses everything until a restart; once the obstacle is gone, the
// restart puts every cache back and clears the stage and the journal.
func TestRestoreRollbackFailureKeepsTheJournal(t *testing.T) {
	srv, cacheDir, backup, before := cacheFixture(t)
	block := func(name string) {
		if err := os.MkdirAll(filepath.Join(cacheDir, name, "obstacle"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Once a.yaml is published, a directory takes its place, so the
	// rollback cannot move the live a.yaml back, and another at c.yaml
	// fails the publish, so the restore rolls back.
	restoreCrashPoint = func(point string) bool {
		if point == "cache:a.yaml:published" {
			if err := os.Remove(filepath.Join(cacheDir, "a.yaml")); err != nil {
				t.Error(err)
			}
			block("a.yaml")
			block("c.yaml")
		}
		return false
	}
	t.Cleanup(func() { restoreCrashPoint = nil })
	var refused Error
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, &refused)
	restoreCrashPoint = nil
	if refused.Code != "RecoveryRequired" {
		t.Fatalf("import = %+v, want RecoveryRequired", refused)
	}
	stage := journalStage(t, srv)
	if _, err := os.Stat(filepath.Join(cacheDir, stage.CacheStage, "old", "a.yaml")); err != nil {
		t.Fatalf("the saved a.yaml is gone with the journal kept: %v", err)
	}
	if _, err := restart(t, srv, srv.store); err == nil {
		t.Fatal("a restart with the obstacle in place reported success")
	}
	journalStage(t, srv) // still there

	for _, name := range []string{"a.yaml", "c.yaml"} {
		if err := os.RemoveAll(filepath.Join(cacheDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := restart(t, srv, srv.store)
	if err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if got, want := readCaches(t, cacheDir), map[string]string{"a.yaml": "a live", "b.yaml": "b live"}; !mapsEqual(got, want) {
		t.Fatalf("caches %v, want %v", got, want)
	}
	if left := leftovers(t, cacheDir, ".mimox-restore-"); len(left) != 0 {
		t.Fatalf("recovery left %v", left)
	}
	if _, err := os.Lstat(srv.settings.journalPath()); !os.IsNotExist(err) {
		t.Fatalf("journal after recovery: %v", err)
	}
	assertRestoreState(t, srv.store, settings, 23333, 2, before)
}

type androidCacheRuntime struct {
	RuntimeReader
	dir string
}

func (a androidCacheRuntime) GeoDirectory() string { return a.dir }
func TestAndroidCacheRecovery(t *testing.T) {
	srv, store, _, _ := restoreFixture(t)
	dir := filepath.Join(store.DataDir(), "engine")
	srv.runtime = androidCacheRuntime{dir: dir}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "provider.yaml")
	write := func(v string) {
		if err := os.WriteFile(path, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("archive")
	backup := call(t, srv, "POST", "/v1/backup/export", BackupExportRequest{}, 200, nil)
	write("local")
	restoreCrashPoint = func(p string) bool { return p == "cache:provider.yaml:published" }
	t.Cleanup(func() { restoreCrashPoint = nil })
	call(t, srv, "POST", "/v1/backup/import", BackupImportRequest{Data: backup}, 503, nil)
	if _, err := restart(t, srv, store); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "local" {
		t.Fatalf("rollback: %q %v", b, err)
	}
}
