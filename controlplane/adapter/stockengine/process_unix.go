//go:build linux || darwin

package stockengine

import (
	"os"
	"syscall"
)

func attachChild(*os.Process) (func() error, error) {
	return func() error { return nil }, nil
}

func gracefulStop(p *os.Process) error { return p.Signal(syscall.SIGTERM) }
func forceStop(p *os.Process) error    { return p.Kill() }
