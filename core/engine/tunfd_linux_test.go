package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// target names the file behind fd. A number alone proves nothing: a freed one
// is used again at once.
func target(fd int) string {
	path, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return "closed"
	}
	return path
}

// openCount counts the descriptors of this process for path.
func openCount(t *testing.T, path string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if p, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && p == path {
			n++
		}
	}
	return n
}

// openTemp opens a new file with flags and returns its descriptor and path.
func openTemp(t *testing.T, flags int) (int, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tun")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, flags|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	return fd, target(fd)
}

// Kotlin closes the TUN after every failed start, so the engine must neither
// have closed it nor keep a duplicate that holds the interface up.
func TestFailedStartLeavesTheTunToTheCaller(t *testing.T) {
	// An O_PATH descriptor passes tun.New and fails where the gVisor stack
	// starts, which is where mihomo closes what it was given.
	fd, path := openTemp(t, unix.O_PATH)
	defer unix.Close(fd)
	for name, config := range map[string]string{"config refused": "mode: [", "stack failed": "mode: direct\nlog-level: silent\n"} {
		err := Start(Options{HomeDir: t.TempDir(), TunFd: fd}, []byte(config))
		if err == nil {
			Stop()
			t.Fatalf("%s: started", name)
		}
		if name == "stack failed" && !errors.Is(err, ErrTun) {
			t.Fatalf("the fault was not reached: %v", err)
		}
		if got := target(fd); got != path {
			t.Errorf("%s: the caller's descriptor is now %s", name, got)
		}
		if n := openCount(t, path); n != 1 {
			t.Errorf("%s: %d descriptors for the TUN, want the caller's only", name, n)
		}
	}
}

func TestSettleTunAfterAFailedStart(t *testing.T) {
	given, path := openTemp(t, unix.O_RDWR)
	defer unix.Close(given)

	// Mihomo failed before it took the duplicate.
	kept, err := dupTun(given)
	if err != nil {
		t.Fatal(err)
	}
	settleTun(given, kept, false)
	if n := openCount(t, path); n != 1 || target(given) != path {
		t.Errorf("%d descriptors left, the caller's is %s", n, target(given))
	}

	// Mihomo closed the duplicate and its number went to another file.
	other, otherPath := openTemp(t, unix.O_RDWR)
	defer unix.Close(other)
	settleTun(given, other, false)
	if target(other) != otherPath || target(given) != path {
		t.Error("a file that is not the TUN was closed")
	}
}

// With descriptor 0 free the duplicate would take it, and mihomo reads 0 as
// "no TUN".
func TestTheDuplicateIsNeverZero(t *testing.T) {
	given, _ := openTemp(t, unix.O_RDWR)
	defer unix.Close(given)
	saved, err := dupTun(0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(saved)
	unix.Close(0)
	kept, err := dupTun(given)
	_ = unix.Dup3(saved, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if kept == 0 {
		t.Fatal("the duplicate is descriptor 0")
	}
	unix.Close(kept)
}
