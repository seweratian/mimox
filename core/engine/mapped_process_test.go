package engine

import (
	"net"
	"net/netip"
	"os"
	"testing"

	C "github.com/metacubex/mihomo/constant"
)

func TestTheProgramOfIPv4OnAnIPv6SocketIsFound(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"udp", "udp4"} {
		socket, err := net.ListenPacket(network, "")
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		if _, err := socket.WriteTo([]byte("x"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}); err != nil {
			t.Fatal(err)
		}
		cfg, err := parse([]byte("rules: ['PROCESS-PATH," + self + ",REJECT', 'MATCH,DIRECT']"))
		if err != nil {
			t.Fatal(err)
		}
		applyManaged(cfg, Options{AllowConfigTun: true})
		m := &C.Metadata{NetWork: C.UDP, SrcIP: netip.MustParseAddr("127.0.0.1"), SrcPort: uint16(socket.LocalAddr().(*net.UDPAddr).Port)}
		target := ""
		for _, rule := range cfg.Rules {
			if ok, adapter := rule.Match(m, C.RuleMatchHelper{}); ok {
				target = adapter
				break
			}
		}
		if target != "REJECT" {
			t.Errorf("%s: went to %q, program %q", network, target, m.ProcessPath)
		}
	}
}
