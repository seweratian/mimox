//go:build !linux

package openwrt

import (
	"errors"
	"net"
)

// peerUID cannot identify a peer off Linux, so every peer is refused.
func peerUID(net.Conn) (uint32, error) {
	return 0, errors.New("the gateway helper runs on Linux only")
}
