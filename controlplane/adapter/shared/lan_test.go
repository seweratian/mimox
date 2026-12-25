package shared

import (
	"net"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestCheckLAN(t *testing.T) {
	taken, err := net.Listen("tcp4", net.JoinHostPort(Loopback, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	d := session.Deployment{LANAddress: Loopback, MixedPort: taken.Addr().(*net.TCPAddr).Port}
	if got := session.ReasonOf(CheckLAN(t.Context(), d)); got != session.ReasonPortInUse {
		t.Fatalf("a taken port gave %q", got)
	}
	d.LANAddress = "10.255.255.254"
	if err := CheckLAN(t.Context(), d); err != nil {
		t.Fatalf("an address a network change took away: %v", err)
	}
}
