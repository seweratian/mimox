package main

import "os"

// notifyHangup: Windows has no SIGHUP, so nothing asks for a reconcile.
func notifyHangup() (<-chan os.Signal, func()) { return nil, func() {} }
