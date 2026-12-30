//go:build mimox_openwrt

package stockengine

import (
	"os"
	"sync"
)

func init() {
	gatewayLauncher = "/usr/libexec/mimox/mimox-netexec"
	verifyGatewayChild = func(p *os.Process, ports []int, gateway int, observe func(int) []string) error {
		// One peer-authenticated snapshot per ownership check. Never reuse
		// inodes across deployments, probes or coordinator observations.
		if observe != nil {
			fetch := observe
			once := sync.OnceValue(func() []string { return fetch(p.Pid) })
			observe = func(pid int) []string {
				if pid != p.Pid {
					return nil
				}
				return once()
			}
		}
		if err := verifyAddress(p, "127.0.0.1", ports, observe); err != nil {
			return err
		}
		return verifyWildcard(p, gateway, observe)
	}
}
