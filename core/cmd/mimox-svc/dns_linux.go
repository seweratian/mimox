package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"strings"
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

// claimDNS makes the TUN the resolver of every name in systemd-resolved, and
// for as long as wait puts that back when it is lost. sing-tun asks for it
// too, but once: the request fails where resolved has not seen the new link
// yet, and resolved clears the link again when systemd-networkd, having
// looked at it, leaves it unmanaged. Names then go to the old resolver as
// well. It ends without an error once the TUN is gone.
func claimDNS(up func() bool, wait time.Duration) error {
	for end := time.Now().Add(wait); up(); time.Sleep(250 * time.Millisecond) {
		err := holdDNS()
		if time.Now().Before(end) {
			continue
		}
		if err != nil {
			return fmt.Errorf("gave up after %s: %w", wait, err)
		}
		return nil
	}
	return nil
}

// holdDNS sets what is missing. The domain is set first, and resolved only
// ever clears all settings together: while the domain is there, so is the rest.
func holdDNS() error {
	out, err := run([]string{"resolvectl", "domain", tunName})
	if err != nil || strings.Contains(out, "~.") {
		return err
	}
	for _, args := range [][]string{{"domain", tunName, "~."}, {"default-route", tunName, "true"}, {"dns", tunName, tunDNS}} {
		if _, err := run(append([]string{"resolvectl"}, args...)); err != nil {
			return err
		}
	}
	return nil
}
