package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"slices"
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

// holdDNS sets what is missing. Only finding all of it there is a success:
// a setting that was accepted may be cleared right after.
func holdDNS() error {
	var missing []string
	for _, s := range []struct{ name, value, shown string }{
		{"domain", "~.", "~."}, {"default-route", "true", "yes"}, {"dns", tunDNS, tunDNS},
	} {
		out, err := run([]string{"resolvectl", s.name, tunName})
		if err != nil {
			return err
		}
		if slices.Contains(strings.Fields(out), s.shown) {
			continue
		}
		missing = append(missing, s.name)
		if _, err := run([]string{"resolvectl", s.name, tunName, s.value}); err != nil {
			return err
		}
	}
	if missing != nil {
		return fmt.Errorf("%s did not stay set", strings.Join(missing, ", "))
	}
	return nil
}
