//go:build mimox_openwrt

package stockengine

import "os"

func init() {
	gatewayLauncher = "/usr/libexec/mimox/mimox-netexec"
	verifyGatewayChild = func(p *os.Process, ports []int, gateway int, observe func(int) []string) error {
		if err := verifyAddress(p, "127.0.0.1", ports, observe); err != nil {
			return err
		}
		return verifyWildcard(p, gateway, observe)
	}
}
