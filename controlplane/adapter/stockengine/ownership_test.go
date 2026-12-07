//go:build windows || linux

package stockengine

import (
	"context"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestOwnershipRejectsListenerFromDifferentProcess(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ports := []int{l.Addr().(*net.TCPAddr).Port}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	defer self.Release()
	if err := ownsTCP(self, ports); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOwnedChildFixture$")
	cmd.Env = append(os.Environ(), "MIMOX_TEST_OWNED_CHILD=1")
	unrelated, err := startChild(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := unrelated.stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	if err := ownsTCP(unrelated.cmd.Process, ports); err == nil {
		t.Fatal("credited a listener owned by a different process")
	}
}
