//go:build linux && mimox_openwrt

// The procd setup grants this small entry point a single file capability.
// It never accepts an executable, shell command or environment from the caller.
package netexec

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const engine = "/usr/bin/mihomo"

func Activate(args []string) error {
	if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || len(args) != 4 || args[0] != "-d" || args[2] != "-f" ||
		!filepath.IsAbs(args[1]) || !filepath.IsAbs(args[3]) {
		return errors.New("invalid launch")
	}
	for _, parent := range []string{"/usr", "/usr/bin"} {
		var dir unix.Stat_t
		if unix.Lstat(parent, &dir) != nil || dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Uid != 0 || dir.Mode&022 != 0 {
			return errors.New("unsafe stock binary directory")
		}
	}
	fd, err := unix.Open(engine, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&06022 != 0 {
		return errors.New("unsafe stock binary")
	}
	if _, err = unix.Fgetxattr(fd, "security.capability", nil); err != unix.ENODATA && err != unix.ENOTSUP {
		return errors.New("stock engine must be unprivileged")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err = unix.Capget(&hdr, &caps[0]); err != nil {
		return err
	}
	capID := uintptr(unix.CAP_NET_RAW)
	if caps[0].Effective == 1<<unix.CAP_NET_ADMIN {
		capID = unix.CAP_NET_ADMIN
	}
	if caps[0].Effective != 1<<capID || caps[0].Permitted != 1<<capID || caps[1] != (unix.CapUserData{}) {
		return errors.New("unexpected capabilities")
	}
	caps[0].Inheritable = 1 << capID
	if err = unix.Capset(&hdr, &caps[0]); err != nil {
		return err
	}
	if err = unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_RAISE, capID, 0, 0); err != nil {
		return err
	}
	if err = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	// Keep the PID and parent-child relationship monitored by stockengine.
	return unix.Exec(engine, append([]string{engine}, args...), []string{"PATH=/usr/bin:/bin", "HOME=" + args[1], "TMPDIR=/tmp"})
}
