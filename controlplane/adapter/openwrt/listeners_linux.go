//go:build linux && mimox_openwrt

package openwrt

import (
	"net"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func init() { nativeListeners = childListeners }

// Only at bind time. Neither a PID nor a descriptor is accepted on the wire.
// Pin the process before checking its parent and credentials. Recheck each
// duplicated socket itself rather than trusting a /proc link across fd reuse.
func childListeners(conn net.Conn) (map[uint32]int, func()) {
	out := map[uint32]int{}
	closeAll := func() {
		for _, fd := range out {
			unix.Close(fd)
		}
	}
	cred, err := peerCred(conn)
	if err != nil || cred.Pid <= 1 || cred.Uid == 0 {
		return out, closeAll
	}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir, err := os.OpenRoot("/proc/" + e.Name())
		if err != nil {
			continue
		}
		status, err := dir.ReadFile("status")
		if err == nil && childOf(string(status), int(cred.Pid), int(cred.Uid)) {
			collectTransparent(dir, pid, cred, out)
		}
		dir.Close()
	}
	return out, closeAll
}

func collectTransparent(dir *os.Root, pid int, cred *unix.Ucred, out map[uint32]int) {
	proc, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return
	}
	defer unix.Close(proc)
	status, err := dir.ReadFile("status")
	if err != nil || !childOf(string(status), int(cred.Pid), int(cred.Uid)) {
		return
	}
	d, err := dir.Open("fd")
	if err != nil {
		return
	}
	defer d.Close()
	names, _ := d.Readdirnames(1024)
	for _, name := range names {
		n, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		target, err := dir.Readlink("fd/" + name)
		if err != nil || !strings.HasPrefix(target, "socket:[") {
			continue
		}
		fd, err := unix.PidfdGetfd(proc, n, 0)
		if err != nil {
			continue
		}
		key, ok := listenerKey(fd, cred.Uid)
		if _, exists := out[key]; ok && !exists {
			out[key] = fd
		} else {
			unix.Close(fd)
		}
	}
}

func listenerKey(fd int, uid uint32) (uint32, bool) {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != uid || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return 0, false
	}
	proto, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil || (proto != unix.IPPROTO_UDP && proto != unix.IPPROTO_TCP) {
		return 0, false
	}
	if _, err = unix.Getpeername(fd); err != unix.ENOTCONN {
		return 0, false
	}
	addr, err := unix.Getsockname(fd)
	if err != nil {
		return 0, false
	}
	var port, base int
	var transparent int
	switch a := addr.(type) {
	case *unix.SockaddrInet4:
		if a.Addr != [4]byte{127, 0, 0, 1} {
			return 0, false
		}
		port = a.Port
		transparent, err = unix.GetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_TRANSPARENT)
	case *unix.SockaddrInet6:
		if a.Addr != [16]byte{15: 1} {
			return 0, false
		}
		port, base = a.Port, 8
		transparent, err = unix.GetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_TRANSPARENT)
	default:
		return 0, false
	}
	if err != nil || transparent != 1 || port < 19880 || port > 19887 {
		return 0, false
	}
	if proto == unix.IPPROTO_TCP {
		listening, e := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
		if e != nil || listening != 1 {
			return 0, false
		}
		base += 16
	}
	return uint32(port - 19880 + base), true
}
