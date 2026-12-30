package flow

import (
	"os"
	"testing"
)

func TestLive(t *testing.T) {
	if os.Getenv("MIMOX_TCX_TEST") != "1" {
		t.Skip("isolated router only")
	}
	if os.Getenv("MIMOX_CREATOR_TEST") != "" {
		cl, e := BindScope(nil, []string{"mxbench"}, Scope{Native: true, LAN: []string{"192.168.1.0/24", "fd00::/16"}})
		if e != nil {
			t.Fatal(e)
		}
		if !cl.Native() {
			cl.Close()
			t.Fatal("native path unavailable")
		}
		cl.Close()
	}
	l, err := BindScope(nil, nil, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = l.Update(Schedule{Lease: 10}); err != nil {
		t.Fatal(err)
	}
}
func TestLimits(t *testing.T) {
	s := Schedule{Lease: 10}
	if !s.Valid() {
		t.Fatal()
	}
	s.TCP[33] = 9
	if s.Valid() {
		t.Fatal()
	}
}

func TestAppPool(t *testing.T) {
	var a [128]uint8
	for i := 0; i < 64; i++ {
		a[i] = uint8(i%4 + 1)
		a[i+64] = 2
	}
	out := appBuckets(a, 5)
	for i := 0; i < 64; i++ {
		if out[i] != 1 && out[i] != 3 || out[64+i] != 2 {
			t.Fatal(out)
		}
	}
	if appBuckets(a, 0) != a || appBuckets(a, 128) != a {
		t.Fatal("unavailable app pool must defer")
	}
}
