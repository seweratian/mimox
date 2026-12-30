//go:build linux && mimox_openwrt

package openwrt

import (
	"golang.org/x/sys/unix"
	"testing"
	"time"
)

func TestWatchInvalidation(t *testing.T) {
	fd, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd[1])
	s := routeSocket(fd[0])
	if !s.quiet() {
		t.Fatal("empty socket")
	}
	if _, err := unix.Write(fd[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	if s.quiet() || s.quiet() {
		t.Fatal("pending event lost")
	}
	s.close()
	if s.quiet() {
		t.Fatal("lost socket treated as quiet")
	}
}

func TestLiveGenerationNeedsQuietContinuousWatch(t *testing.T) {
	pair, e := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(pair[1])
	snap := tableSnapshot{generation: 13, checked: time.Now().Add(-time.Hour), state: tableState{present: true}}
	if snap.current(13) {
		t.Fatal("stale fallback")
	}
	snap.events = routeSocket(pair[0])
	defer snap.invalidate()
	if !snap.current(13) || snap.current(14) {
		t.Fatal("generation guard")
	}
	if _, e = unix.Write(pair[1], []byte("event")); e != nil {
		t.Fatal(e)
	}
	if snap.current(13) {
		t.Fatal("mutated nft state")
	}
	snap.invalidate()
	if snap.current(0) {
		t.Fatal("failed readback must never validate")
	}
}
