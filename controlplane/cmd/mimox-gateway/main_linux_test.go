package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestColdStartKeepsSocketReachableAndReceiptPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mimox")
	state := filepath.Join(dir, "gateway")
	socket := filepath.Join(dir, "gateway.sock")
	uid := uint32(os.Geteuid())
	if _, err := newServer(socket, state, uid); err != nil {
		t.Fatal(err)
	}
	l, err := listen(socket, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for path, want := range map[string]os.FileMode{dir: 0755, state: 0700, socket: 0600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %o, want %o", path, got, want)
		}
	}
}
