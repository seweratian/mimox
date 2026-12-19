package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"time"
)

// The engine's default name and resolver address of the TUN.
const tunName, tunDNS = "Meta", "198.18.0.2"

func init() {
	started = func() {
		// systemd-resolved writes this file while it runs.
		if _, err := os.Stat("/run/systemd/resolve/resolv.conf"); err != nil {
			return
		}
		up := func() bool { _, err := net.InterfaceByName(tunName); return err == nil }
		if err := claimDNS(up, 30*time.Second); err != nil {
			log.Println("systemd-resolved did not take the TUN as resolver; names may also go to the old one:", err)
		}
	}
}

// claimDNS makes the TUN the resolver of every name in systemd-resolved.
// sing-tun asks for that too, but once and in the background: where resolved
// has not seen the new link yet, the request is lost, and names go to the old
// resolver as well. It gives up after wait, or without an error once the TUN
// is gone, which takes the settings with it.
func claimDNS(up func() bool, wait time.Duration) error {
	end := time.Now().Add(wait)
	for _, args := range [][]string{{"domain", tunName, "~."}, {"default-route", tunName, "true"}, {"dns", tunName, tunDNS}} {
		for {
			_, err := run(append([]string{"resolvectl"}, args...))
			if err == nil {
				break
			}
			if !up() {
				return nil
			}
			if time.Now().After(end) {
				return fmt.Errorf("gave up after %s: %w", wait, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}
