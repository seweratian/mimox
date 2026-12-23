package stockengine

import (
	"net"
	"strconv"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestAnOccupiedPortIsNamed(t *testing.T) {
	taken, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mixed := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	d := session.Deployment{MixedPort: mixed, ControllerAddr: net.JoinHostPort("127.0.0.1", strconv.Itoa(taken.Addr().(*net.TCPAddr).Port))}
	if got := session.ReasonOf(portsFree(t.Context(), d, nil, 0)); got != session.ReasonPortInUse {
		t.Fatalf("reason %q, want %q", got, session.ReasonPortInUse)
	}
}
