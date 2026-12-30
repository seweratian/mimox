package stockengine

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux identifies the actual listener socket in the live child's fd table.
// /proc/<pid>/net scopes the lookup to the child's network namespace.
func ownsAddress(p *os.Process, host string, ports []int) error {
	return verifyAddress(p, host, ports, nil)
}
func verifyAddress(p *os.Process, host string, ports []int, observe func(int) []string) error {
	ip := net.ParseIP(host).To4()
	if ip == nil {
		return fmt.Errorf("invalid IPv4 listener address")
	}
	want := fmt.Sprintf("%08X", binary.NativeEndian.Uint32(ip))
	found, err := listeningPorts(p, "tcp", func(host string) bool {
		return host == want
	}, observe)
	if err != nil {
		return err
	}
	return requirePorts(found, ports)
}

// ownsGatewayTCP proves the child holds the wildcard gateway inbound, either
// IPv4-only or dual-stack.
func ownsGatewayTCP(p *os.Process, port int) error {
	return verifyWildcard(p, port, nil)
}
func verifyWildcard(p *os.Process, port int, observe func(int) []string) error {
	wildcard := func(host string) bool { return strings.Trim(host, "0") == "" }
	found, err := listeningPorts(p, "tcp", wildcard, observe)
	if err != nil {
		return err
	}
	if !found[port] {
		// Without an IPv6 table the port is simply not found.
		if six, err := listeningPorts(p, "tcp6", wildcard, observe); err == nil {
			found = six
		}
	}
	return requirePorts(found, []int{port})
}

// File capabilities may deny direct access to a child fd directory.

func listeningPorts(p *os.Process, table string, accept func(host string) bool, gatewaySockets func(int) []string) (map[int]bool, error) {
	base := filepath.Join("/proc", strconv.Itoa(p.Pid))
	fds, err := os.ReadDir(filepath.Join(base, "fd"))
	sockets := make(map[string]bool, len(fds))
	if err != nil {
		if os.IsPermission(err) && gatewaySockets != nil {
			for _, inode := range gatewaySockets(p.Pid) {
				sockets[inode] = true
			}
		}
		if len(sockets) == 0 {
			return nil, fmt.Errorf("inspect engine sockets: %w", err)
		}
	}
	needObservation := false
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(base, "fd", fd.Name()))
		if os.IsPermission(err) {
			needObservation = true
		}
		if err == nil {
			if inode, ok := strings.CutPrefix(target, "socket:["); ok {
				sockets[strings.TrimSuffix(inode, "]")] = true
			}
		}
	}
	// On an ambient capability exec, listing fd can succeed while each
	// symlink returns EACCES. Still require a confirmed matching socket inode.
	if needObservation && gatewaySockets != nil {
		for _, inode := range gatewaySockets(p.Pid) {
			sockets[inode] = true
		}
	}
	file, err := os.Open(filepath.Join(base, "net", table))
	if err != nil {
		return nil, fmt.Errorf("inspect Linux TCP listeners: %w", err)
	}
	defer file.Close()
	found := make(map[int]bool)
	rows := bufio.NewScanner(file)
	for rows.Scan() {
		columns := strings.Fields(rows.Text())
		if len(columns) < 10 || columns[3] != "0A" || !sockets[columns[9]] {
			continue
		}
		host, rawPort, ok := strings.Cut(columns[1], ":")
		if !ok || !accept(host) {
			continue
		}
		port, err := strconv.ParseUint(rawPort, 16, 16)
		if err == nil {
			found[int(port)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read Linux TCP listeners: %w", err)
	}
	return found, nil
}
