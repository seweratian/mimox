package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnregisterLeavesNoBootLink(t *testing.T) {
	real := run
	defer func() { run = real }()
	for _, installed := range []bool{true, false} {
		dir, disabled := t.TempDir(), false
		path, link := filepath.Join(dir, unitName), filepath.Join(dir, "multi-user.target.wants", unitName)
		if err := os.Mkdir(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		if installed {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		run = func([]string) (string, error) { disabled = true; return "", nil }
		for range 2 { // repeatable
			if err := unregister(path); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) || disabled != installed {
			t.Fatalf("unit file %t: link %v, disabled %t", installed, err, disabled)
		}
	}
}
