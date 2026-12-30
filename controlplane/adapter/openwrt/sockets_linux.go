package openwrt

import (
	"bufio"
	"golang.org/x/sys/unix"
	"io"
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
	// Only LISTEN inodes can establish ownership. Active UDP associations
	// and established TCP connections must never exhaust the reply budget.
	listeners := map[string]bool{}
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, e := os.Open(file)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return nil
		}
		ok := collectListeners(f, strconv.Itoa(int(cred.Uid)), listeners)
		f.Close()
		if !ok {
			return nil
		}
	}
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
				// Use the already pinned fd directory. Resolve only numeric
				// entries from this same kernel directory, never follow a link.
				var buf [64]byte
				for _, name := range names {
					if _, e := strconv.ParseUint(name, 10, 32); e != nil {
						continue
					}
					n, err := unix.Readlinkat(int(fd.Fd()), name, buf[:])
					if err != nil || n >= len(buf) {
						continue
					}
					target := string(buf[:n])
					if strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
						inode := target[8 : len(target)-1]
						if !listeners[inode] {
							continue
						}
						out[pid] = append(out[pid], inode)
						count++
						if count > 2048 {
							fd.Close()
							dir.Close()
							return nil
						}
					}
				}
				fd.Close()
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

func collectListeners(reader io.Reader, uid string, out map[string]bool) bool {
	scan := bufio.NewScanner(reader)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) >= 10 && fields[3] == "0A" && fields[7] == uid && fields[9] != "0" {
			out[fields[9]] = true
			if len(out) > 2048 {
				return false
			}
		}
	}
	return scan.Err() == nil
}
