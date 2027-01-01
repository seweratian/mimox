package engine

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/metacubex/mihomo/component/process"
	C "github.com/metacubex/mihomo/constant"
)

// lookup is the helper mihomo's tunnel gives its rules for m.
func lookup(m *C.Metadata) C.RuleMatchHelper {
	return C.RuleMatchHelper{FindProcess: func() {
		if _, path, err := process.FindProcessName(m.NetWork.String(), m.SrcIP, int(m.SrcPort)); err == nil {
			m.ProcessPath = path
		}
	}}
}

func TestTheProgramOfIPv4OnAnIPv6SocketIsFound(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// macOS names the file itself, and its temporary directory is a link.
	// Windows names it as it was started, which may be by a short name.
	if runtime.GOOS == "darwin" {
		if self, err = filepath.EvalSymlinks(self); err != nil {
			t.Fatal(err)
		}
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
			if ok, adapter := rule.Match(m, lookup(m)); ok {
				target = adapter
				break
			}
		}
		if target != "REJECT" {
			t.Errorf("%s: went to %q, program %q", network, target, m.ProcessPath)
		}
	}
}
