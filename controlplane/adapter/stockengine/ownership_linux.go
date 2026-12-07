package stockengine

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux identifies the actual listener socket in the live child's fd table.
// /proc/<pid>/net scopes the lookup to the child's network namespace.
func ownsTCP(p *os.Process, ports []int) error {
	base := filepath.Join("/proc", strconv.Itoa(p.Pid))
	fds, err := os.ReadDir(filepath.Join(base, "fd"))
	if err != nil {
		return fmt.Errorf("inspect engine sockets: %w", err)
	}
	sockets := make(map[string]bool, len(fds))
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(base, "fd", fd.Name()))
		if err == nil {
			if inode, ok := strings.CutPrefix(target, "socket:["); ok {
				sockets[strings.TrimSuffix(inode, "]")] = true
			}
		}
	}
	table, err := os.Open(filepath.Join(base, "net", "tcp"))
	if err != nil {
		return fmt.Errorf("inspect Linux TCP listeners: %w", err)
	}
	defer table.Close()
	found := make(map[int]bool, len(ports))
	rows := bufio.NewScanner(table)
	for rows.Scan() {
		columns := strings.Fields(rows.Text())
		if len(columns) < 10 || columns[3] != "0A" || !sockets[columns[9]] {
			continue
		}
		host, rawPort, ok := strings.Cut(columns[1], ":")
		if !ok || host != "0100007F" { // 127.0.0.1 in the IPv4 proc table
			continue
		}
		port, err := strconv.ParseUint(rawPort, 16, 16)
		if err == nil {
			found[int(port)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read Linux TCP listeners: %w", err)
	}
	return requirePorts(found, ports)
}
