//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// notifyHangup delivers SIGHUP, the reconcile request of the OpenWrt
// hotplug script and of `kill -HUP`, instead of letting it end the daemon.
// The one-slot buffer merges a burst into one reconcile.
func notifyHangup() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	return ch, func() { signal.Stop(ch) }
}
