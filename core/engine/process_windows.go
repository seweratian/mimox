package engine

import (
	"encoding/binary"
	"net/netip"
	"unsafe"

	"github.com/metacubex/mihomo/component/process"
	"golang.org/x/sys/windows"
)

var (
	iphlpapi    = windows.NewLazySystemDLL("iphlpapi.dll")
	getTCPTable = iphlpapi.NewProc("GetExtendedTcpTable")
	getUDPTable = iphlpapi.NewProc("GetExtendedUdpTable")
)

// socketTable is one of Windows' tables of sockets with their programs, and
// where a row has what is looked for. Windows cannot be asked for one
// socket, and reading a table takes about 1 ms per 2000 sockets, one read at
// a time: mihomo reads it once per connection, so many at once wait for each
// other. Here they share a read.
type socketTable struct {
	proc             *windows.LazyProc
	class            uintptr
	family           uintptr
	row              int
	ip, ipLen        int
	port, pid, state int // state: -1 for UDP
	sharedRead[[]byte]
}

var (
	tcp4 = &socketTable{proc: getTCPTable, class: 4, family: windows.AF_INET, row: 24, ip: 4, ipLen: 4, port: 8, pid: 20, state: 0}
	tcp6 = &socketTable{proc: getTCPTable, class: 4, family: windows.AF_INET6, row: 56, ip: 0, ipLen: 16, port: 20, pid: 52, state: 48}
	udp4 = &socketTable{proc: getUDPTable, class: 1, family: windows.AF_INET, row: 12, ip: 0, ipLen: 4, port: 4, pid: 8, state: -1}
	udp6 = &socketTable{proc: getUDPTable, class: 1, family: windows.AF_INET6, row: 28, ip: 0, ipLen: 16, port: 20, pid: 24, state: -1}
)

// findProcess names the program behind src as mihomo does: an established
// TCP socket, or a UDP socket on that address or on any.
func findProcess(network string, src netip.AddrPort) (uint32, string, error) {
	var t *socketTable
	switch v6 := src.Addr().Is6(); {
	case network == process.TCP && v6:
		t = tcp6
	case network == process.TCP:
		t = tcp4
	case network == process.UDP && v6:
		t = udp6
	case network == process.UDP:
		t = udp4
	default:
		return 0, "", process.ErrInvalidNetwork
	}
	pid, ok := t.owner(t.get(t.read), src)
	if !ok {
		return 0, "", process.ErrNotFound
	}
	path, err := programPath(pid)
	return 0, path, err
}

func (t *socketTable) read() []byte {
	for size := uint32(64 << 10); ; {
		buf := make([]byte, size)
		r, _, _ := t.proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, t.family, t.class, 0)
		switch windows.Errno(r) {
		case windows.ERROR_SUCCESS:
			return buf[:size]
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += size / 8 // it may grow until the next call
		default:
			return nil
		}
	}
}

func (t *socketTable) owner(b []byte, src netip.AddrPort) (uint32, bool) {
	const established = 5
	if len(b) < 4 {
		return 0, false
	}
	ip := src.Addr().Unmap()
	n := binary.LittleEndian.Uint32(b)
	for b = b[4:]; n > 0 && len(b) >= t.row; n, b = n-1, b[t.row:] {
		if binary.BigEndian.Uint16(b[t.port:]) != src.Port() ||
			t.state >= 0 && binary.LittleEndian.Uint32(b[t.state:]) != established {
			continue
		}
		local, _ := netip.AddrFromSlice(b[t.ip : t.ip+t.ipLen])
		if local = local.Unmap(); local == ip || t.state < 0 && local.IsUnspecified() {
			return binary.LittleEndian.Uint32(b[t.pid:]), true
		}
	}
	return 0, false
}

func programPath(pid uint32) (string, error) {
	switch pid { // as mihomo names them
	case 0:
		return ":System Idle Process", nil
	case 4:
		return ":System", nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
