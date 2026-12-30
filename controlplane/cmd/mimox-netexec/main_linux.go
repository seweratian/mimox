//go:build linux && mimox_openwrt

package main

import (
	"github.com/seweratian/mimox/controlplane/adapter/openwrt/netexec"
	"os"
)

func main() {
	if err := netexec.Activate(os.Args[1:]); err != nil {
		println("mimox-netexec:", err.Error())
		os.Exit(1)
	}
}
