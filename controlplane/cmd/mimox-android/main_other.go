//go:build !(android && cgo)

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "mimox-android is the Android control plane library; build it with build_android.ps1")
	os.Exit(2)
}
