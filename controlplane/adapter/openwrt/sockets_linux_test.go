package openwrt

import (
	"strings"
	"testing"
)

func TestSocketObservationScope(t *testing.T) {
	const valid = "PPid: 42\nUid: 100 100 100 100\n"
	if !childOf(valid, 42, 100) || childOf(valid, 43, 100) || childOf(valid, 42, 0) || childOf("PPid: 42\nUid: 100 0 0 0", 42, 100) {
		t.Fatal("observer must require direct children with identical user IDs")
	}
}

func TestBusyListenerSet(t *testing.T) {
	data := strings.Repeat("0: a b 01 c d e 4269 0 101\n", 5000) + "0: a b 0A c d e 0 0 100\n0: a b 0A c d e 4269 0 103\n"
	out := map[string]bool{}
	if !collectListeners(strings.NewReader(data), "4269", out) || len(out) != 1 || !out["103"] {
		t.Fatal(out)
	}
}
