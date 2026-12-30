//go:build linux && mimox_openwrt

package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func init() { routeDigest = dumpDigest }

// Only compare against a previously verified ip-full readback under a
// continuous subscription. Any ambiguity requires the original validation.
// Destructive operations never use this comparison.
func dumpDigest(ctx context.Context, p routePolicy) string {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 100000}) != nil {
		return ""
	}
	h := sha256.New()
	buf := make([]byte, 32768)
	deadline := time.Now().Add(300 * time.Millisecond)
	var seq uint32
	for _, af := range []byte{unix.AF_INET, unix.AF_INET6} {
		if af == unix.AF_INET && !p.V4 || af == unix.AF_INET6 && !p.V6 {
			continue
		}
		for _, typ := range []uint16{unix.RTM_GETRULE, unix.RTM_GETROUTE} {
			seq++
			var req [28]byte
			be := binary.NativeEndian
			be.PutUint32(req[:], 28)
			be.PutUint16(req[4:], typ)
			be.PutUint16(req[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
			be.PutUint32(req[8:], seq)
			req[16] = af
			if unix.Sendto(fd, req[:], 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
				return ""
			}
			h.Write(req[:])
			done := false
			for !done {
				if ctx.Err() != nil || time.Now().After(deadline) {
					return ""
				}
				n, _, flags, from, e := unix.Recvmsg(fd, buf, nil, 0)
				src, ok := from.(*unix.SockaddrNetlink)
				if e != nil || !ok || src.Pid != 0 || flags&unix.MSG_TRUNC != 0 || n < 16 {
					return ""
				}
				msgs, e := syscall.ParseNetlinkMessage(buf[:n])
				if e != nil {
					return ""
				}
				for _, m := range msgs {
					if done || m.Header.Seq != seq || m.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
						return ""
					}
					if m.Header.Type == unix.NLMSG_DONE {
						if len(m.Data) != 4 || be.Uint32(m.Data) != 0 {
							return ""
						}
						done = true
						continue
					}
					if m.Header.Type != typ-2 || len(m.Data) < 12 || m.Data[0] != af {
						return ""
					}
					var length [4]byte
					be.PutUint32(length[:], m.Header.Len)
					h.Write(length[:])
					h.Write(m.Data)
				}
			}
		}
	}
	return string(h.Sum(nil))
}
