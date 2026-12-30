//go:build linux && mimox_openwrt

package openwrt

import (
	"encoding/binary"
	"testing"
)

func TestGenerationReply(t *testing.T) {
	b := make([]byte, 28)
	order := binary.NativeEndian
	order.PutUint32(b, 28)
	order.PutUint16(b[4:], 0xa0f)
	order.PutUint32(b[8:], 1)
	order.PutUint16(b[20:], 8)
	order.PutUint16(b[22:], 1)
	binary.BigEndian.PutUint32(b[24:], 12345)
	if id, ok := parseGeneration(b); !ok || id != 12345 {
		t.Fatal(id)
	}
	for i := range b {
		if _, ok := parseGeneration(b[:i]); ok {
			t.Fatal("truncated")
		}
	}
	for _, i := range []int{0, 4, 8, 20, 22} {
		b[i]++
		if _, ok := parseGeneration(b); ok {
			t.Fatal(i)
		}
		b[i]--
	}
}
