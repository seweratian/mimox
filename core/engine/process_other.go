//go:build !windows

package engine

import (
	"net/netip"

	"github.com/metacubex/mihomo/component/process"
)

func findProcess(network string, src netip.AddrPort) (uint32, string, error) {
	return process.FindProcessName(network, src.Addr(), int(src.Port()))
}
