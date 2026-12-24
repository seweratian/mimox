package archive

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
)

// OnStage hears the stage before any of it exists, so a journal written
// there never misses a directory; when it fails, nothing is created.
func TestOnStageRunsBeforeAnythingIsStaged(t *testing.T) {
	ctx := t.Context()
	s := archiveStore(t)
	catalogtest.LocalYAML(t, s, "Original")
	tables := fixtureTables()
	tables["profiles"] = []map[string]any{{"id": 1, "name": "Replacement", "kind": "local_yaml", "rawRelPath": "raw/source.yaml"}}
	payload := legacyZIP(t, tables, []testMember{
		{"files/raw/source.yaml", "proxies: []\n"},
		{"files/mihomo/a.yaml", "replacement cache"},
	})
	refused := errors.New("journal not written")
	var heard RestoreStage
	_, err := restore(ctx, s, payload, Options{OnStage: func(st RestoreStage) error {
		heard = st
		for _, dir := range []string{filepath.Join(s.DataDir(), filepath.FromSlash(st.RawPrefix)), filepath.Join(s.DataDir(), "mihomo", st.CacheStage)} {
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s existed before it was recorded: %v", dir, err)
			}
		}
		return refused
	}})
	if !errors.Is(err, refused) || heard.RawPrefix == "" || heard.CacheStage == "" || len(heard.Caches) != 1 {
		t.Fatalf("restore = %v, stage %+v", err, heard)
	}
	for _, dir := range []string{filepath.Join(s.DataDir(), filepath.FromSlash(heard.RawPrefix)), filepath.Join(s.DataDir(), "mihomo", heard.CacheStage)} {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind by a refused restore: %v", dir, err)
		}
	}
}

// A rollback that a crash ends after it moved a saved cache back, but
// before the stage went, is run again from the same stage: the cache it put
// back stays, and the cache the restore added goes.
func TestRollbackCutShortByASecondCrashKeepsTheOriginal(t *testing.T) {
	ctx := t.Context()
	s := archiveStore(t)
	cache := filepath.Join(s.DataDir(), "mihomo")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "a.yaml"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := legacyZIP(t, fixtureTables(), []testMember{
		{"files/mihomo/a.yaml", "new"},
		{"files/mihomo/c.yaml", "added"},
	})
	var st RestoreStage
	killed := filepath.Join(t.TempDir(), "killed") // the first crash
	if _, err := restore(ctx, s, payload, Options{
		OnStage: func(stage RestoreStage) error { st = stage; return nil },
		OnStep: func(step string) {
			if step == "cache:c.yaml:published" {
				if err := os.CopyFS(killed, os.DirFS(s.DataDir())); err != nil {
					t.Error(err)
				}
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	cache = filepath.Join(killed, "mihomo")
	// The first rollback moved old/a.yaml back, then the process died.
	if err := os.Rename(filepath.Join(cache, st.CacheStage, "old", "a.yaml"), filepath.Join(cache, "a.yaml")); err != nil {
		t.Fatal(err)
	}
	for run := 1; run <= 2; run++ {
		if err := RecoverStage(killed, "", st, false); err != nil {
			t.Fatalf("recovery %d: %v", run, err)
		}
		if data, err := os.ReadFile(filepath.Join(cache, "a.yaml")); err != nil || string(data) != "old" {
			t.Fatalf("recovery %d: a.yaml %q, %v; want the original", run, data, err)
		}
		for _, gone := range []string{"c.yaml", st.CacheStage} {
			if _, err := os.Lstat(filepath.Join(cache, gone)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("recovery %d left %s: %v", run, gone, err)
			}
		}
	}
}

// A stage that names one cache twice is refused before anything is touched.
func TestRecoverStageRefusesACacheListedTwice(t *testing.T) {
	st := RestoreStage{CacheStage: ".mimox-restore-0123456789abcdef0123456789abcdef", Caches: []string{"a.yaml", "b.yaml", "a.yaml"}}
	if err := RecoverStage(t.TempDir(), "", st, false); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("recover = %v, want the duplicate refused", err)
	}
}
