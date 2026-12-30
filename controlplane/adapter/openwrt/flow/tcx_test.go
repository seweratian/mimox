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
	l, err := Open()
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
