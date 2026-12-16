package shared

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeCache(t *testing.T, home, cache, body string, at time.Time) {
	t.Helper()
	path := filepath.Join(home, cache, "proxy", "sub.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func readCache(t *testing.T, home, cache string) (string, time.Time) {
	t.Helper()
	path := filepath.Join(home, cache, "proxy", "sub.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", time.Time{}
	}
	info, _ := os.Stat(path)
	return string(data), info.ModTime()
}

// A generation starts from the committed one with its file times; a late
// write into an older generation never reaches the committed one; a
// commit keeps only the new generation and the one it replaced.
func TestProviderCacheGenerations(t *testing.T) {
	home := t.TempDir()
	if err := SeedProviderCache(home, "providers/1/a"); err != nil {
		t.Fatal(err) // the first deployment of a profile starts empty
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeCache(t, home, "providers/1/a", "A", old)
	if err := CommitProviderCache(home, "providers/1/a"); err != nil {
		t.Fatal(err)
	}

	if err := SeedProviderCache(home, "providers/1/b"); err != nil {
		t.Fatal(err)
	}
	if body, at := readCache(t, home, "providers/1/b"); body != "A" || !at.Equal(old) {
		t.Fatalf("seeded generation = %q at %v, want A at %v", body, at, old)
	}
	writeCache(t, home, "providers/1/b", "B", time.Now())
	if err := CommitProviderCache(home, "providers/1/b"); err != nil {
		t.Fatal(err)
	}
	// Deployment A's download finishes late, into its own generation.
	writeCache(t, home, "providers/1/a", "late A", time.Now())
	// Another profile is a separate cache.
	writeCache(t, home, "providers/2/x", "other", time.Now())
	if err := CommitProviderCache(home, "providers/2/x"); err != nil {
		t.Fatal(err)
	}

	if err := SeedProviderCache(home, "providers/1/c"); err != nil {
		t.Fatal(err)
	}
	if body, _ := readCache(t, home, "providers/1/c"); body != "B" {
		t.Fatalf("the next start reads %q, want the committed B", body)
	}
	if err := CommitProviderCache(home, "providers/1/c"); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(home, "providers", "1"))
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 2 || dirs[0] != "b" || dirs[1] != "c" {
		t.Fatalf("generations kept = %v, want the committed and the one before", dirs)
	}
	if body, _ := readCache(t, home, "providers/2/x"); body != "other" {
		t.Fatal("a commit of profile 1 touched profile 2")
	}
}
