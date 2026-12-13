package stockengine

import (
	"errors"
	"os"
)

// Darwin uses the same per-deployment secret, stock listener readback, Xray
// SOCKS authentication and owned child liveness checks as the other hosts.
func ownsAddress(*os.Process, string, []int) error { return nil }

func ownsGatewayTCP(*os.Process, int) error {
	return errors.New("the router gateway inbound is only supported on Linux")
}
