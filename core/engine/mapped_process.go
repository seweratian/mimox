package engine

import (
	"net/netip"
	"path/filepath"

	"github.com/metacubex/mihomo/component/process"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/rules/common"
)

// mappedProcess is a rule that never matches. It stands before the PROCESS
// rules and names the program of an IPv4 connection made on an IPv6 socket,
// as Go and Java programs make them. Linux lists such a socket under IPv6
// only, where mihomo does not look: without this the user core's own UDP
// would go back into the TUN.
type mappedProcess struct{ common.Base }

func (mappedProcess) RuleType() C.RuleType { return C.ProcessPath }
func (mappedProcess) Adapter() string      { return "" }
func (mappedProcess) Payload() string      { return "" }

func (mappedProcess) Match(m *C.Metadata, helper C.RuleMatchHelper) (bool, string) {
	if helper.FindProcess != nil {
		helper.FindProcess()
	}
	if m.ProcessPath == "" && m.SrcIP.Is4() {
		if uid, path, err := process.FindProcessName(m.NetWork.String(), netip.AddrFrom16(m.SrcIP.As16()), int(m.SrcPort)); err == nil {
			m.Process, m.ProcessPath, m.Uid = filepath.Base(path), path, uid
		}
	}
	return false, ""
}
