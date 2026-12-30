package engine

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedReadIsNeverOlderThanItsCaller(t *testing.T) {
	var clock, reads atomic.Int64
	var s sharedRead[int64]
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			asked := clock.Add(1)
			began := s.get(func() int64 {
				reads.Add(1)
				at := clock.Add(1)
				time.Sleep(time.Millisecond)
				return at
			})
			if began < asked {
				t.Errorf("asked at %d, got a read begun at %d", asked, began)
			}
		})
	}
	wg.Wait()
	if n := reads.Load(); n > 100 {
		t.Errorf("%d reads for 200 callers", n)
	}
}

func TestFindProcessNamesEachConnection(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"127.0.0.1:0", "[::1]:0"} {
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Logf("no %s: %v", address, err)
			continue
		}
		defer l.Close()
		var wg sync.WaitGroup
		for range 50 {
			c, err := net.Dial("tcp", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			wg.Go(func() {
				_, path, err := findProcess("tcp", c.LocalAddr().(*net.TCPAddr).AddrPort())
				if err != nil || path != self {
					t.Errorf("%s: %q, %v", c.LocalAddr(), path, err)
				}
			})
		}
		wg.Wait()
	}
}
