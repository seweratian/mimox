package stockengine

import "os"

// Darwin uses the same per-deployment secret, stock listener readback, Xray
// SOCKS authentication and owned child liveness checks as the other hosts.
func ownsTCP(*os.Process, []int) error { return nil }
