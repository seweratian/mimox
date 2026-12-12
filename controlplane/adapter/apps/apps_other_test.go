//go:build !windows

package apps

import "testing"

func TestUnsupported(t *testing.T) {
	result, err := Scan(t.Context(), ScanOptions{})
	if err != nil || result.Supported || result.Apps == nil {
		t.Fatal(result, err)
	}
}
