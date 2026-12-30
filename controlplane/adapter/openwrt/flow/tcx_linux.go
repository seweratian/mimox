//go:build linux && mimox_openwrt && (amd64 || arm64)

package flow

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// These ABI prefixes are the same on the two little-endian SDK targets.
// File descriptors are never pinned. Closing the link (including process
// exit) detaches only our classifier and frees its anonymous maps.
type link struct {
	masks   [16]uint8
	native  bool
	filters uint32
	fds     []int
	policy  int
}

func bpf(op int, attr unsafe.Pointer, n uintptr) (int, error) {
	r, _, e := unix.Syscall(unix.SYS_BPF, uintptr(op), uintptr(attr), n)
	if e != 0 {
		return -1, fmt.Errorf("bpf %d: %w", op, e)
	}
	return int(r), nil
}

func makeMap(kind, key, value, count uint32) (int, error) {
	a := [5]uint32{kind, key, value, count, 0}
	if kind == unix.BPF_MAP_TYPE_LPM_TRIE {
		a[4] = unix.BPF_F_NO_PREALLOC
	}
	return bpf(unix.BPF_MAP_CREATE, unsafe.Pointer(&a), unsafe.Sizeof(a))
}

func load(policy, flows, acl, sockets int, process, native bool) (int, error) {
	ins := slices.Clone(hintCode[:])
	if acl >= 0 {
		if native {
			ins = slices.Clone(code[:])
			if sockets >= 0 {
				ins = slices.Clone(listenerCode[:])
			}
		} else {
			ins = slices.Clone(scopeCode[:])
		}
	}
	kind, hook := uint32(unix.BPF_PROG_TYPE_SCHED_CLS), uint32(unix.BPF_TCX_INGRESS)
	if process {
		ins = slices.Clone(sockCode[:])
		kind = unix.BPF_PROG_TYPE_CGROUP_SOCK
		hook = unix.BPF_CGROUP_INET_SOCK_CREATE
	}
	var refs int
	for i := 0; i+1 < len(ins); i++ {
		if byte(ins[i]) != 0x18 {
			continue
		}
		v := ins[i]>>32 | (ins[i+1] & 0xffffffff00000000)
		var fd int
		switch v {
		case 0x4d58000500000005:
			fd = sockets
		case 0x4d58000400000004:
			fd = acl
			refs |= 4
		case 0x4d58000100000001:
			fd = policy
			refs |= 1
		case 0x4d58000200000002, 0x4d58000300000003:
			fd = flows
			refs |= 2
		default:
			continue
		}
		ins[i] = (ins[i] & 0xfff) | 0x1000 | (uint64(fd) << 32)
		ins[i+1] = 0
	}
	if acl < 0 && refs != 3 || acl >= 0 && refs != 7 {
		return -1, errors.New("missing classifier map references")
	}
	license := [4]byte{'G', 'P', 'L', 0}
	log := make([]byte, 65536)
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(&ins[0])
	pin.Pin(&license)
	pin.Pin(&log[0])
	a := struct {
		Kind, Count      uint32
		Program, License uint64
		Level, Size      uint32
		Log              uint64
		Version, Flags   uint32
		Name             [16]byte
		Ifindex, Attach  uint32
	}{Kind: kind, Count: uint32(len(ins)), Program: uint64(uintptr(unsafe.Pointer(&ins[0]))), License: uint64(uintptr(unsafe.Pointer(&license))), Level: 1, Size: uint32(len(log)), Log: uint64(uintptr(unsafe.Pointer(&log[0]))), Attach: hook}
	copy(a.Name[:], "mimox_lan")
	fd, err := bpf(unix.BPF_PROG_LOAD, unsafe.Pointer(&a), unsafe.Sizeof(a))
	if err != nil {
		return -1, fmt.Errorf("load classifier: %w: %s", err, unix.ByteSliceToString(log))
	}
	return fd, nil
}

func init() {
	attach = func(ids []int, names []string, scope Scope) (Link, error) {
		if len(ids) == 0 {
			dev, e := net.InterfaceByName("br-lan")
			if e != nil {
				return nil, e
			}
			ids = []int{dev.Index}
		}
		p, err := makeMap(unix.BPF_MAP_TYPE_ARRAY, 4, 5392, 1)
		if err != nil {
			return nil, err
		}
		l := &link{policy: p}
		acl := -1
		if len(scope.LAN) > 0 {
			fd, flags, e := rules(scope)
			if e == nil {
				acl = fd
				l.native = scope.Native
				l.filters = flags
				defer unix.Close(fd)
			}
		}
		keep := false
		defer func() {
			if !keep {
				l.Close()
			}
		}()
		f, err := makeMap(unix.BPF_MAP_TYPE_LRU_HASH, 52, 16, 16384)
		if err != nil {
			return nil, err
		}
		defer unix.Close(f)
		listeners := -1
		if l.native && len(scope.Listeners) > 0 {
			if m, e := makeMap(unix.BPF_MAP_TYPE_SOCKMAP, 4, 4, 32); e == nil {
				defer unix.Close(m)
				for idx, socket := range scope.Listeners {
					if idx >= 32 {
						continue
					}
					key, value := idx, uint32(socket)
					var pin runtime.Pinner
					pin.Pin(&key)
					pin.Pin(&value)
					attr := [4]uint64{uint64(m), uint64(uintptr(unsafe.Pointer(&key))), uint64(uintptr(unsafe.Pointer(&value))), 0}
					_, e = bpf(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&attr), unsafe.Sizeof(attr))
					pin.Unpin()
					if e == nil {
						listeners = m
					}
				}
			}
		}
		prog, err := load(p, f, acl, listeners, false, l.native)
		if err != nil && listeners >= 0 {
			prog, err = load(p, f, acl, -1, false, true)
		}
		if err != nil && l.Native() {
			l.native = false
			prog, err = load(p, f, acl, -1, false, false)
		}
		if err != nil {
			return nil, err
		}
		defer unix.Close(prog)
		if len(names) > 0 {
			dev, e := net.InterfaceByName("lo")
			if e != nil {
				return nil, e
			}
			ids = append(slices.Clone(ids), dev.Index)
		}
		for _, id := range ids {
			if err = l.bind(prog, id, unix.BPF_TCX_INGRESS); err != nil {
				return nil, err
			}
		}
		if len(names) > 0 {
			if err = l.creators(names); err != nil {
				return nil, err
			}
		}
		keep = true
		return l, nil
	}
}
func (l *link) bind(prog, id int, hook uint32) error {
	a := [8]uint32{uint32(prog), uint32(id), hook}
	fd, e := bpf(unix.BPF_LINK_CREATE, unsafe.Pointer(&a), unsafe.Sizeof(a))
	if e == nil {
		l.fds = append(l.fds, fd)
	}
	return e
}
func (l *link) creators(names []string) error {
	m, e := makeMap(unix.BPF_MAP_TYPE_HASH, 16, 4, 16)
	if e != nil {
		return e
	}
	defer unix.Close(m)
	if len(names) > 16 {
		return errors.New("too many process selectors")
	}
	for i, name := range names {
		var key [16]byte
		comm, slot, fixed := strings.Cut(name, "=")
		copy(key[:], comm)
		one := uint32(i + 1)
		if fixed {
			for _, ch := range slot {
				if ch < '1' || ch > '8' {
					return errors.New("invalid slot")
				}
				l.masks[i] |= 1 << (ch - '1')
			}
		}
		var pin runtime.Pinner
		pin.Pin(&key)
		pin.Pin(&one)
		a := [4]uint64{uint64(m), uint64(uintptr(unsafe.Pointer(&key))), uint64(uintptr(unsafe.Pointer(&one))), 0}
		_, e = bpf(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&a), unsafe.Sizeof(a))
		pin.Unpin()
		if e != nil {
			return e
		}
	}
	prog, e := load(l.policy, m, -1, -1, true, false)
	if e != nil {
		return e
	}
	defer unix.Close(prog)
	d, e := unix.Open("/sys/fs/cgroup", unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if e != nil {
		return e
	}
	defer unix.Close(d)
	return l.bind(prog, d, unix.BPF_CGROUP_INET_SOCK_CREATE)
}
func (l *link) Native() bool { return l.native }
func (l *link) Close() {
	for _, fd := range l.fds {
		unix.Close(fd)
	}
	unix.Close(l.policy)
}
func (l *link) Update(s Schedule) error {
	if !s.Valid() {
		return errors.New("invalid schedule")
	}
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return err
	}
	value := struct {
		Until    int64
		UDP, TCP [128]uint8
		Filters  uint32
		Pad      uint32
		Apps     [16][2][128]uint8
		Expires  [128]uint64
	}{Until: ts.Nano() + int64(s.Lease)*1e9, UDP: s.UDP, TCP: s.TCP, Filters: l.filters}
	wall := time.Now().UnixMilli()
	for i, until := range s.Pins {
		if left := until - wall; until > wall && left > 0 && left <= 120000 {
			value.Expires[i] = uint64(ts.Nano() + left*1000000)
		}
	}
	for i, mask := range l.masks {
		value.Apps[i][0] = appBuckets(s.UDP, mask)
		value.Apps[i][1] = appBuckets(s.TCP, mask)
	}
	var key uint32
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(&key)
	pin.Pin(&value)
	a := [4]uint64{uint64(l.policy), uint64(uintptr(unsafe.Pointer(&key))), uint64(uintptr(unsafe.Pointer(&value))), 0}
	_, err := bpf(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&a), unsafe.Sizeof(a))
	return err
}

// Only normalized gateway values are materialized. Build an immutable trie
// before attaching links. If creation fails the caller retains nft steering.
func rules(scope Scope) (int, uint32, error) {
	fd, err := makeMap(unix.BPF_MAP_TYPE_LPM_TRIE, 24, 4, 2048)
	if err != nil {
		return -1, 0, err
	}
	keep := false
	defer func() {
		if !keep {
			unix.Close(fd)
		}
	}()
	value := uint32(1)
	insert := func(tag, bits int, data []byte) error {
		var key [24]byte
		binary.LittleEndian.PutUint32(key[:], uint32(32+bits))
		binary.LittleEndian.PutUint32(key[4:], uint32(tag))
		copy(key[8:], data)
		var pin runtime.Pinner
		defer pin.Unpin()
		pin.Pin(&key)
		pin.Pin(&value)
		a := [4]uint64{uint64(fd), uint64(uintptr(unsafe.Pointer(&key))), uint64(uintptr(unsafe.Pointer(&value))), 0}
		_, e := bpf(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&a), unsafe.Sizeof(a))
		return e
	}
	var flags uint32
	for i, raw := range scope.Pins {
		addr, err := netip.ParseAddr(raw)
		if err != nil || i >= 128 {
			return -1, 0, errors.New("bad DNS pin")
		}
		tag := 13
		if addr.Is6() {
			tag++
		}
		value = uint32(i)
		if e := insert(tag, addr.BitLen(), addr.AsSlice()); e != nil {
			return -1, 0, e
		}
		flags |= 128
	}
	value = 1
	if len(scope.Bypass) > 0 {
		flags |= 1
	}
	for i, list := range [][]string{scope.LAN, scope.Bypass, scope.Exclude} {
		for _, cidr := range list {
			prefix, e := netip.ParsePrefix(cidr)
			if e != nil {
				return -1, 0, e
			}
			addr := prefix.Masked().Addr()
			tag := 1 + 2*i
			if addr.Is6() {
				tag++
			}
			if e = insert(tag, prefix.Bits(), addr.AsSlice()); e != nil {
				return -1, 0, e
			}
		}
	}
	for i, list := range [][]string{scope.BypassMAC, scope.OnlyMAC} {
		for _, s := range list {
			flags |= 2 << i
			mac, e := net.ParseMAC(s)
			if e != nil {
				return -1, 0, e
			}
			if e = insert(7+i, 48, mac); e != nil {
				return -1, 0, e
			}
		}
	}
	for i, list := range [][]int{scope.BypassTCP, scope.OnlyTCP, scope.BypassUDP, scope.OnlyUDP} {
		for _, port := range list {
			flags |= 8 << i
			if e := insert(9+i, 16, []byte{byte(port >> 8), byte(port)}); e != nil {
				return -1, 0, e
			}
		}
	}
	keep = true
	return fd, flags, nil
}
