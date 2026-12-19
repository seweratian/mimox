package apps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// installed lists the app bundles; one is a folder with every helper in it.
func installed(ctx context.Context) []AppEntry {
	home, _ := os.UserHomeDir()
	var out []AppEntry
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), ".app"); ok && ctx.Err() == nil {
				out = append(out, AppEntry{Name: name, Dir: filepath.Join(dir, e.Name()), Source: "installed"})
			}
		}
	}
	return out
}

func running(ctx context.Context) []string {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range procs {
		if ctx.Err() != nil {
			break
		}
		// proc_pidpath(3) without cgo.
		buf := make([]byte, 1024)
		_, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, 2 /* pidinfo */, uintptr(p.Proc.P_pid), 11, /* pidpathinfo */
			0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if path := unix.ByteSliceToString(buf); errno == 0 && path != "" {
			out = append(out, path)
		}
	}
	return out
}
