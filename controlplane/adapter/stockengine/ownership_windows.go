package stockengine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"unsafe"
)

var getExtendedTCPTable = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func ownsAddress(p *os.Process, host string, ports []int) error {
	const (
		afInet            = 2
		ownerPIDListeners = 3
		insufficient      = 122
		rowSize           = 24
	)
	ip := net.ParseIP(host).To4()
	var size uint32
	_, _, _ = getExtendedTCPTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, ownerPIDListeners, 0)
	for i := 0; i < 4 && size >= 4 && size <= 8<<20; i++ {
		table := make([]byte, int(size))
		result, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)),
			0, afInet, ownerPIDListeners, 0)
		if result == insufficient {
			continue
		}
		if result != 0 {
			return fmt.Errorf("inspect Windows TCP listeners: %w", syscall.Errno(result))
		}
		found := make(map[int]bool, len(ports))
		count := int(binary.LittleEndian.Uint32(table[:4]))
		if count > (len(table)-4)/rowSize {
			return errors.New("invalid Windows TCP listener table")
		}
		for i := 0; i < count; i++ {
			offset := 4 + i*rowSize
			row := table[offset : offset+rowSize]
			if int(binary.LittleEndian.Uint32(row[20:24])) == p.Pid && bytes.Equal(row[4:8], ip) {
				found[int(binary.BigEndian.Uint16(row[8:10]))] = true
			}
		}
		return requirePorts(found, ports)
	}
	return errors.New("Windows TCP listener table unavailable")
}

func ownsGatewayTCP(*os.Process, int) error {
	return errors.New("the router gateway inbound is only supported on Linux")
}
