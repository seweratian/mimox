package openwrt

import (
	"net"
	"os"
	"strconv"
	"strings"
)

func init() { observeSockets = childSockets }

// No PID or path from the caller. Inspect only direct children of the
// kernel-authenticated peer with the same real and effective uid. Pin each
// proc directory while reading it so PID reuse cannot redirect an fd lookup.
func childSockets(conn net.Conn) map[int][]string {
	cred, err := peerCred(conn)
	if err != nil || cred.Pid <= 1 {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	out := map[int][]string{}
	count := 0
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir, err := os.OpenRoot("/proc/" + entry.Name())
		if err != nil {
			continue
		}
		status, err := dir.ReadFile("status")
		if err == nil && childOf(string(status), int(cred.Pid), int(cred.Uid)) {
			fd, err := dir.Open("fd")
			if err == nil {
				names, _ := fd.Readdirnames(8192)
				fd.Close()
				for _, name := range names {
					target, err := dir.Readlink("fd/" + name)
					if err == nil && strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
						out[pid] = append(out[pid], target[8:len(target)-1])
						count++
						if count > 2048 {
							dir.Close()
							return nil
						}
					}
				}
			}
		}
		dir.Close()
	}
	return out
}
func childOf(status string, parent, uid int) bool {
	var child, same bool
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "PPid:" {
			child = fields[1] == strconv.Itoa(parent)
		}
		if len(fields) == 5 && fields[0] == "Uid:" {
			same = fields[1] == strconv.Itoa(uid) && fields[2] == fields[1] && fields[3] == fields[1] && fields[4] == fields[1]
		}
	}
	return child && same
}
