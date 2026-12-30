package openwrt

import "testing"

func TestSocketObservationScope(t *testing.T) {
	const valid = "PPid: 42\nUid: 100 100 100 100\n"
	if !childOf(valid, 42, 100) || childOf(valid, 43, 100) || childOf(valid, 42, 0) || childOf("PPid: 42\nUid: 100 0 0 0", 42, 100) {
		t.Fatal("observer must require direct children with identical user IDs")
	}
}
