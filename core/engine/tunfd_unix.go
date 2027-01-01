//go:build unix

package engine

import "golang.org/x/sys/unix"

// dupTun returns a second descriptor for the TUN behind fd, never 0:
// mihomo takes that for no TUN.
func dupTun(fd int) (int, error) {
	return unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 1)
}

// settleTun ends the hand-over of a TUN after mihomo tried to start with
// kept, the duplicate of given. When it started, given is closed, so that
// kept is the only one and stopping the core takes the interface down. When
// it did not, given stays the caller's, and kept is closed if mihomo has not:
// one left open would keep the interface up.
func settleTun(given, kept int, started bool) {
	if started {
		_ = unix.Close(given)
		return
	}
	// The number may already belong to another file.
	var a, b unix.Stat_t
	if unix.Fstat(given, &a) == nil && unix.Fstat(kept, &b) == nil &&
		a.Dev == b.Dev && a.Ino == b.Ino && a.Rdev == b.Rdev {
		_ = unix.Close(kept)
	}
}
