package archive

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLegacySealVector(t *testing.T) {
	// Captured by Seal in the frozen core/tools/seal.go using synthetic inputs.
	const legacy = "4d494d4f58424b310000000200004c0001540a0b9d03ab09212d95d785e94e74de9c89216eaa45e1afac8a41f79c5c43f5d8dc4a3d4c4dc31ce706ce7adcaaf0cc1e7b9e5cd3ad02a8067bb74f92747f2e"
	encrypted, err := hex.DecodeString(legacy)
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("legacy compatibility")
	got, err := Open(encrypted, "synthetic-password")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("legacy unseal: %q, %v", got, err)
	}
	if _, err := Open(encrypted, "wrong"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	encrypted[len(encrypted)-1] ^= 1
	if _, err := Open(encrypted, "synthetic-password"); !errors.Is(err, ErrBadPassphrase) {
		t.Fatalf("changed ciphertext: %v", err)
	}
}

func TestReadRejectsUnsafeArchives(t *testing.T) {
	vectors := []struct {
		name    string
		members []testMember
	}{
		{"dot-dot", []testMember{{"files/raw/../../escape", "x"}}},
		{"absolute", []testMember{{"/absolute", "x"}}},
		{"backslash", []testMember{{"files/raw/back\\slash", "x"}}},
		{"alternate stream", []testMember{{"files/raw/normal:stream", "x"}}},
		{"device", []testMember{{"files/raw/com1.txt", "x"}}},
		{"nested device", []testMember{{"files/raw/LPT2/normal", "x"}}},
		{"trailing space", []testMember{{"files/raw/dir /normal", "x"}}},
		{"same name twice", []testMember{{"files/raw/item", "x"}, {"files/raw/item", "x"}}},
		{"file and child", []testMember{{"files/raw/item/child", "x"}, {"files/raw/item", "x"}}},
		{"duplicate root entry", []testMember{{"manifest.json", "{}"}}},
	}
	for _, vector := range vectors {
		t.Run(vector.name, func(t *testing.T) {
			if _, err := readBackup(zipTest(t, vector.members...), ""); err == nil {
				t.Fatal("accepted an unsafe ZIP")
			}
		})
	}
}

func TestReadChecksManifestAndRawReference(t *testing.T) {
	t.Run("missing source", func(t *testing.T) {
		payload := fixtureTables()
		payload["profiles"] = []map[string]any{{"id": int64(1), "rawRelPath": "raw/missing.txt"}}
		if _, err := readBackup(legacyZIP(t, payload, nil), ""); err == nil {
			t.Fatal("accepted a missing raw source")
		}
	})
	t.Run("bad digest", func(t *testing.T) {
		data := zipTest(t, testMember{"files/raw/sample.txt", "changed"})
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		var entries []testMember
		for _, f := range zr.File {
			src, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			bytes, err := io.ReadAll(src)
			if closeErr := src.Close(); err != nil || closeErr != nil {
				t.Fatal(errors.Join(err, closeErr))
			}
			if f.Name == "manifest.json" {
				bytes = []byte(`{"app":"MimoX","format":1,"schema":6,"members":{}}`)
			}
			entries = append(entries, testMember{f.Name, string(bytes)})
		}
		if _, err := readBackup(makeZIP(t, entries...), ""); err == nil || !strings.Contains(err.Error(), "manifest") {
			t.Fatalf("accepted an incomplete manifest: %v", err)
		}
	})
}

type testMember struct{ path, contents string }

func fixtureTables() map[string][]map[string]any {
	tables := make(map[string][]map[string]any)
	for _, table := range portableTables {
		tables[table] = []map[string]any{}
	}
	return tables
}

func zipTest(t *testing.T, more ...testMember) []byte {
	t.Helper()
	return legacyZIP(t, fixtureTables(), more)
}

func legacyZIP(t *testing.T, tables map[string][]map[string]any, more []testMember) []byte {
	t.Helper()
	db, err := json.Marshal(tables)
	if err != nil {
		t.Fatal(err)
	}
	return makeZIP(t, append([]testMember{
		{"manifest.json", `{"app":"MimoX","format":1,"schema":6}`},
		{"db.json", string(db)},
		{"settings.json", `{"synthetic":true}`},
	}, more...)...)
}

func makeZIP(t *testing.T, members ...testMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, member := range members {
		f, err := zw.Create(member.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, member.contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
