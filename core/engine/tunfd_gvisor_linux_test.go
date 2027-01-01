//go:build with_gvisor

package engine

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestStartedEngineOwnsTheTunUntilStop(t *testing.T) {
	// The stack reads packets from a pipe as it does from a TUN.
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	path := target(p[0])
	before := openCount(t, path) // both ends share the name
	if err := Start(Options{HomeDir: t.TempDir(), TunFd: p[0]}, []byte("mode: direct\nlog-level: silent\n")); err != nil {
		t.Fatal(err)
	}
	if n := openCount(t, path); n != before {
		t.Errorf("%d descriptors while running, want %d", n, before)
	}
	Stop()
	if n := openCount(t, path); n != before-1 {
		t.Errorf("%d descriptors after the stop, want only the writing end", n)
	}
	unix.Close(p[1])
}
