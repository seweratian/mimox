//go:build linux || darwin

package apps

import (
	"os"
	"slices"
	"testing"
)

func TestRunningListsThisProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result, err := Scan(t.Context(), ScanOptions{Kind: "running"})
	if err != nil || !result.Supported {
		t.Fatal(result, err)
	}
	if !slices.ContainsFunc(result.Apps, func(a AppEntry) bool {
		if a.Source != "running" {
			return false
		}
		// macOS reports /private/var for /var.
		x, _ := os.Stat(a.Exe)
		y, _ := os.Stat(self)
		return x != nil && os.SameFile(x, y)
	}) {
		t.Fatalf("%s is not among %d programs", self, len(result.Apps))
	}
}
