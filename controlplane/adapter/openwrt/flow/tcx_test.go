package flow

import (
	"os"
	"testing"
)

func TestLive(t *testing.T) {
	if os.Getenv("MIMOX_TCX_TEST") != "1" {
		t.Skip("isolated router only")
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
