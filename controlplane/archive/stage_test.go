package archive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// OnStage hears the stage before any of it exists, so a journal written
// there never misses a directory; when it fails, nothing is created.
func TestOnStageRunsBeforeAnythingIsStaged(t *testing.T) {
	ctx := t.Context()
	s := archiveStore(t)
	if _, err := s.CreateProfile(ctx, catalog.ProfileSettings{Kind: "local_yaml", Name: "Original"}); err != nil {
		t.Fatal(err)
	}
	tables := fixtureTables()
	tables["profiles"] = []map[string]any{{"id": 1, "name": "Replacement", "kind": "local_yaml", "rawRelPath": "raw/source.yaml"}}
	payload := legacyZIP(t, tables, []testMember{
		{"files/raw/source.yaml", "proxies: []\n"},
		{"files/mihomo/a.yaml", "replacement cache"},
	})
	refused := errors.New("journal not written")
	var heard RestoreStage
	_, err := Restore(ctx, s, payload, Options{OnStage: func(st RestoreStage) error {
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
