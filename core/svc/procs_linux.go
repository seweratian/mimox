package svc

import (
	"os"
	"strconv"
	"strings"
)

// SocketPath is the service's socket; its owner is the installing user.
const SocketPath = "/run/mimox-svc.sock"

// ProcessSnapshot lists running processes with parent, start time and full
// path.
func ProcessSnapshot() ([]Proc, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, e := range entries {
		pid, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // it ended meanwhile
		}
		path, err := os.Readlink("/proc/" + e.Name() + "/exe")
		if err != nil {
			continue // a kernel thread
		}
		// The program name, in parentheses, may hold spaces and ")".
		// After it: state, ppid, …; start time is field 22 of the file.
		fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		if len(fields) < 20 {
			continue
		}
		ppid, _ := strconv.ParseUint(fields[1], 10, 32)
		created, _ := strconv.ParseInt(fields[19], 10, 64)
		out = append(out, Proc{PID: uint32(pid), PPID: uint32(ppid), Created: created, Path: strings.TrimSuffix(path, " (deleted)")})
	}
	return out, nil
}
