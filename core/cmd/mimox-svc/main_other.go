//go:build !windows && !linux && !darwin

// Command mimox-svc runs on Windows, Linux and macOS.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "mimox-svc: not available on this system")
	os.Exit(1)
}
