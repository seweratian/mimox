//go:build linux && mimox_openwrt

package openwrt

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func init() { readNFTProof = kernelTableProof }

// A proof is local to this helper and this boot. Keep kernel handles and
// message boundaries. Any difference, unsupported operation or incomplete
// dump goes back to nft's canonical JSON and the normal receipt checks.
type tableReader struct {
	fd     int
	seq    uint32
	buf    []byte
	h      hash.Hash
	sets   []string
	tables int
	budget int
}

func kernelTableProof(ctx context.Context) string {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_NETFILTER)
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	if unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 100000}) != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	r := tableReader{fd: fd, buf: make([]byte, 65536), h: sha256.New(), budget: 4 << 20}
	for _, op := range []uint16{unix.NFT_MSG_GETTABLE, unix.NFT_MSG_GETCHAIN, unix.NFT_MSG_GETRULE, unix.NFT_MSG_GETSET, unix.NFT_MSG_GETOBJ, unix.NFT_MSG_GETFLOWTABLE} {
		if !r.dump(ctx, op, "") {
			return ""
		}
	}
	if r.tables != 1 {
		return ""
	}
	for _, name := range r.sets {
		if !r.dump(ctx, unix.NFT_MSG_GETSETELEM, name) {
			return ""
		}
	}
	return string(r.h.Sum(nil))
}

func nftString(buf []byte, tag uint16, s string) []byte {
	n := 5 + len(s)
	start := len(buf)
	buf = append(buf, make([]byte, (n+3)&^3)...)
	binary.NativeEndian.PutUint16(buf[start:], uint16(n))
	binary.NativeEndian.PutUint16(buf[start+2:], tag)
	copy(buf[start+4:], s)
	return buf
}

func (r *tableReader) dump(ctx context.Context, op uint16, set string) bool {
	r.seq++
	order := binary.NativeEndian
	req := make([]byte, 20)
	req[16] = unix.NFPROTO_INET
	// The table-name attribute is 1 for rules, sets and set elements.
	if op == unix.NFT_MSG_GETRULE || op == unix.NFT_MSG_GETSET || op == unix.NFT_MSG_GETSETELEM {
		req = nftString(req, 1, TableName)
	}
	if set != "" {
		req = nftString(req, unix.NFTA_SET_ELEM_LIST_SET, set)
	}
	order.PutUint32(req, uint32(len(req)))
	kind := uint16(unix.NFNL_SUBSYS_NFTABLES<<8) | op
	order.PutUint16(req[4:], kind)
	order.PutUint16(req[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	order.PutUint32(req[8:], r.seq)
	if unix.Sendto(r.fd, req, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}) != nil {
		return false
	}
	r.h.Write(req)
	for ctx.Err() == nil {
		n, _, flags, from, e := unix.Recvmsg(r.fd, r.buf, nil, 0)
		src, ok := from.(*unix.SockaddrNetlink)
		if e != nil || !ok || src.Pid != 0 || src.Groups != 0 || flags&unix.MSG_TRUNC != 0 || n < 16 || n > r.budget {
			return false
		}
		r.budget -= n
		msgs, e := syscall.ParseNetlinkMessage(r.buf[:n])
		if e != nil {
			return false
		}
		for _, m := range msgs {
			if m.Header.Seq != r.seq || m.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
				return false
			}
			n -= (int(m.Header.Len) + 3) &^ 3
			if m.Header.Type == unix.NLMSG_DONE {
				return n == 0 && len(m.Data) == 4 && order.Uint32(m.Data) == 0
			}
			if m.Header.Type != kind-1 || !r.record(op, set, m.Data) {
				return false
			}
		}
		if n != 0 {
			return false
		}
	}
	return false
}

func (r *tableReader) record(op uint16, set string, b []byte) bool {
	if len(b) < 4 || b[0] != unix.NFPROTO_INET || b[1] != 0 {
		return false
	}
	// All supported objects identify their table with attribute 1.
	// The family-wide generation in nfgenmsg.res_id changes on unrelated
	// transactions. Exclude it, keeping every byte of the actual attributes.
	var table, name string
	for a := b[4:]; len(a) > 0; {
		if len(a) < 4 {
			return false
		}
		n := int(binary.NativeEndian.Uint16(a))
		tag := binary.NativeEndian.Uint16(a[2:])
		next := (n + 3) &^ 3
		if n < 4 || next > len(a) {
			return false
		}
		if tag == 1 || tag == 2 && (op == unix.NFT_MSG_GETSET || op == unix.NFT_MSG_GETSETELEM) {
			if n < 6 || n > 260 || a[n-1] != 0 {
				return false
			}
			v := string(a[4 : n-1])
			if tag == 1 {
				if table != "" {
					return false
				}
				table = v
			} else {
				if name != "" {
					return false
				}
				name = v
			}
		}
		a = a[next:]
	}
	if table == "" {
		return false
	}
	if table != TableName {
		return op != unix.NFT_MSG_GETSETELEM
	}
	switch op {
	case unix.NFT_MSG_GETTABLE:
		r.tables++
	case unix.NFT_MSG_GETSET:
		if name == "" || len(r.sets) >= 128 {
			return false
		}
		r.sets = append(r.sets, name)
	case unix.NFT_MSG_GETSETELEM:
		if name != set {
			return false
		}
	}
	var size [4]byte
	binary.NativeEndian.PutUint32(size[:], uint32(len(b)))
	r.h.Write(size[:])
	r.h.Write(b[4:])
	return true
}
