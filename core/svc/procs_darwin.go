package svc

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// SocketPath is the service's socket; its owner is the installing user.
const SocketPath = "/var/run/mimox-svc.sock"

// ProcessSnapshot lists running processes with parent, start time and full
// path.
func ProcessSnapshot() ([]Proc, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, p := range all {
		path := executablePath(p.Proc.P_pid)
		if path == "" {
			continue // the kernel, or it ended meanwhile
		}
		out = append(out, Proc{
			PID: uint32(p.Proc.P_pid), PPID: uint32(p.Eproc.Ppid),
			Created: p.Proc.P_starttime.Nano(), Path: path,
		})
	}
	return out, nil
}

// executablePath is proc_pidpath(3) without cgo, as mihomo's process
// matching does it.
func executablePath(pid int32) string {
	const (
		callPidInfo  = 2  // PROC_INFO_CALL_PIDINFO
		pidPathInfo  = 11 // PROC_PIDPATHINFO
		pathInfoSize = 1024
	)
	buf := make([]byte, pathInfoSize)
	_, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, callPidInfo, uintptr(pid), pidPathInfo, 0,
		uintptr(unsafe.Pointer(&buf[0])), pathInfoSize)
	if errno != 0 {
		return ""
	}
	return unix.ByteSliceToString(buf)
}
