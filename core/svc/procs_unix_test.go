//go:build linux || darwin

package svc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProcessSnapshotFindsThisProcess(t *testing.T) {
	procs, err := ProcessSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range procs {
		if p.PID != uint32(os.Getpid()) {
			continue
		}
		if p.PPID != uint32(os.Getppid()) || p.Created == 0 || filepath.Base(p.Path) != filepath.Base(self) {
			t.Fatalf("%+v", p)
		}
		return
	}
	t.Fatal("this process is not in the list")
}
