package engine

import (
	"net/netip"
	"path/filepath"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules/common"
)

// mappedProcess is a rule that never matches. It stands before the PROCESS
// rules and names the program of a connection for them and for the
// connection list, so that the service's config leaves mihomo's own lookup
// off (find-process-mode). It also finds an IPv4 connection made on an IPv6
// socket, as Go and Java programs make them. The system lists such a socket
// under IPv6 only, where mihomo does not look: without this the user core's
// own UDP would go back into the TUN.
type mappedProcess struct{ common.Base }

func (mappedProcess) RuleType() C.RuleType { return C.ProcessPath }
func (mappedProcess) Adapter() string      { return "" }
func (mappedProcess) Payload() string      { return "" }

func (mappedProcess) Match(m *C.Metadata, _ C.RuleMatchHelper) (bool, string) {
	if m.ProcessPath != "" || m.Type == C.INNER {
		return false, ""
	}
	network := m.NetWork.String()
	uid, path, err := findProcess(network, netip.AddrPortFrom(m.SrcIP, m.SrcPort))
	if err != nil && m.SrcIP.Is4() {
		uid, path, err = findProcess(network, netip.AddrPortFrom(netip.AddrFrom16(m.SrcIP.As16()), m.SrcPort))
	}
	if err == nil {
		m.Process, m.ProcessPath, m.Uid = filepath.Base(path), path, uid
	}
	return false, ""
}
