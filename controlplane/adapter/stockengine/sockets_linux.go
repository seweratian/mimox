//go:build mimox_openwrt

package stockengine

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func init() {
	gatewayLauncher = "/usr/libexec/mimox/mimox-netexec"
	verifyGatewayChild = func(p *os.Process, ports []int, gateway int, observe func(int) []string) error {
		// One peer-authenticated snapshot per ownership check. Never reuse
		// inodes across deployments, probes or coordinator observations.
		if observe != nil {
			if ids := observe(p.Pid); len(ids) > 0 {
				return verifyObserved(p.Pid, ids, ports, gateway)
			}
		}
		if err := verifyAddress(p, "127.0.0.1", ports, nil); err != nil {
			return err
		}
		return verifyWildcard(p, gateway, nil)
	}
}

// The authenticated helper has enumerated this child's descriptors. Match
// those inodes once against the child's own network namespace. An inherited
// listen socket in a different namespace cannot prove ownership here.
func verifyObserved(pid int, ids []string, ports []int, gateway int) error {
	sockets := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" && id != "0" {
			sockets[id] = true
		}
	}
	local, anyAddr := map[int]bool{}, map[int]bool{}
	for _, table := range []string{"tcp", "tcp6"} {
		f, err := os.Open(fmt.Sprintf("/proc/%d/net/%s", pid, table))
		if err != nil {
			return err
		}
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			if !bytes.Contains(scan.Bytes(), []byte(" 0A ")) {
				continue
			}
			fields := strings.Fields(scan.Text())
			if len(fields) < 10 || fields[3] != "0A" || !sockets[fields[9]] {
				continue
			}
			host, raw, ok := strings.Cut(fields[1], ":")
			port, e := strconv.ParseUint(raw, 16, 16)
			if !ok || e != nil {
				continue
			}
			if table == "tcp" && host == "0100007F" {
				local[int(port)] = true
			}
			if host == "00000000" || host == "00000000000000000000000000000000" {
				anyAddr[int(port)] = true
			}
		}
		f.Close()
		if err := scan.Err(); err != nil {
			return err
		}
		if err := requirePorts(local, ports); err != nil {
			return err
		}
		if anyAddr[gateway] {
			return nil
		}
	}
	return requirePorts(anyAddr, []int{gateway})
}
