//go:build linux && mimox_openwrt

package openwrt

import (
	"encoding/binary"
	"golang.org/x/sys/unix"
)

func init() { readGeneration = nftGeneration }

// A fixed, read-only request on a fresh socket in the helper's own network
// namespace. No netlink parameters or descriptors cross the helper API.
func nftGeneration() (uint32, bool) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_NETFILTER)
	if err != nil {
		return 0, false
	}
	defer unix.Close(fd)
	if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 100000}) != nil {
		return 0, false
	}
	var req [20]byte
	order := binary.NativeEndian
	order.PutUint32(req[:], 20)
	order.PutUint16(req[4:], unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_GETGEN)
	order.PutUint16(req[6:], unix.NLM_F_REQUEST)
	order.PutUint32(req[8:], 1)
	if unix.Sendto(fd, req[:], 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return 0, false
	}
	var buf [512]byte
	n, from, err := unix.Recvfrom(fd, buf[:], 0)
	peer, ok := from.(*unix.SockaddrNetlink)
	if err != nil || !ok || peer.Pid != 0 || peer.Groups != 0 || n >= len(buf) {
		return 0, false
	}
	return parseGeneration(buf[:n])
}

func parseGeneration(b []byte) (uint32, bool) {
	order := binary.NativeEndian
	if len(b) < 28 || int(order.Uint32(b)) != len(b) || order.Uint32(b[8:]) != 1 ||
		order.Uint16(b[4:]) != unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_NEWGEN {
		return 0, false
	}
	var id uint32
	for b = b[20:]; len(b) > 0; {
		if len(b) < 4 {
			return 0, false
		}
		size := int(order.Uint16(b))
		next := (size + 3) &^ 3
		if size < 4 || next > len(b) {
			return 0, false
		}
		if order.Uint16(b[2:]) == unix.NFTA_GEN_ID {
			if size != 8 || id != 0 {
				return 0, false
			}
			id = binary.BigEndian.Uint32(b[4:])
		}
		b = b[next:]
	}
	return id, id != 0
}
