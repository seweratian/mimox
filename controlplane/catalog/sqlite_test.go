package catalog

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReadOnly(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "v3a", "subscription", "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frozen catalog #%.db")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Load(t.Context(), path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Profile.ID != 1 {
		t.Fatalf("loaded profile %d", snapshot.Profile.ID)
	}
	if _, err := Load(t.Context(), path, -1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected missing profile error, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, raw) {
		t.Fatal("read changed the catalog bytes")
	}

	missing := filepath.Join(t.TempDir(), "missing.db")
	if _, err := Load(t.Context(), missing, 1); err == nil {
		t.Fatal("loaded a nonexistent database")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening a nonexistent database created it: %v", err)
	}
}

func TestLoadRejectsOlderSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v5.db")
	db, err := sql.Open(sqliteDriver, path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), "PRAGMA user_version=5")
	closeErr := db.Close()
	if err = errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), path, 1); err == nil || !strings.Contains(err.Error(), "catalog schema 5: expected 6") {
		t.Fatalf("expected schema version refusal, got %v", err)
	}
}

func TestBorrowIDUsesDecimalUnlessHex(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int64
	}{{"08", 8}, {"010", 10}, {"0x10", 16}} {
		if got, err := borrowID(tc.input); err != nil || got != tc.want {
			t.Errorf("borrow source %q = %d, %v; want %d", tc.input, got, err, tc.want)
		}
	}
}
