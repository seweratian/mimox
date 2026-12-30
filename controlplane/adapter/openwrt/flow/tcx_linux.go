//go:build linux && mimox_openwrt && (amd64 || arm64)

package flow

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// These ABI prefixes are the same on the two little-endian SDK targets.
// File descriptors are never pinned. Closing the link (including process
// exit) detaches only our classifier and frees its anonymous maps.
type link struct{ fd, policy int }

func bpf(op int, attr unsafe.Pointer, n uintptr) (int, error) {
	r, _, e := unix.Syscall(unix.SYS_BPF, uintptr(op), uintptr(attr), n)
	if e != 0 {
		return -1, fmt.Errorf("bpf %d: %w", op, e)
	}
	return int(r), nil
}

func makeMap(kind, key, value, count uint32) (int, error) {
	a := [5]uint32{kind, key, value, count, 0}
	return bpf(unix.BPF_MAP_CREATE, unsafe.Pointer(&a), unsafe.Sizeof(a))
}

func load(policy, flows int) (int, error) {
	ins := code
	var refs int
	for i := 0; i+1 < len(ins); i++ {
		if byte(ins[i]) != 0x18 {
			continue
		}
		v := ins[i]>>32 | (ins[i+1] & 0xffffffff00000000)
		var fd int
		switch v {
		case 0x4d58000100000001:
			fd = policy
			refs |= 1
		case 0x4d58000200000002:
			fd = flows
			refs |= 2
		default:
			continue
		}
		ins[i] = (ins[i] & 0xfff) | 0x1000 | (uint64(fd) << 32)
		ins[i+1] = 0
	}
	if refs != 3 {
		return -1, errors.New("missing classifier map references")
	}
	license := [4]byte{'G', 'P', 'L', 0}
	log := make([]byte, 65536)
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(&ins)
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
	}{Kind: unix.BPF_PROG_TYPE_SCHED_CLS, Count: uint32(len(ins)), Program: uint64(uintptr(unsafe.Pointer(&ins))), License: uint64(uintptr(unsafe.Pointer(&license))), Level: 1, Size: uint32(len(log)), Log: uint64(uintptr(unsafe.Pointer(&log[0]))), Attach: unix.BPF_TCX_INGRESS}
	copy(a.Name[:], "mimox_lan")
	fd, err := bpf(unix.BPF_PROG_LOAD, unsafe.Pointer(&a), unsafe.Sizeof(a))
	if err != nil {
		return -1, fmt.Errorf("load classifier: %w: %s", err, unix.ByteSliceToString(log))
	}
	return fd, nil
}

func init() {
	attach = func() (Link, error) {
		dev, err := net.InterfaceByName("br-lan")
		if err != nil {
			return nil, err
		}
		p, err := makeMap(unix.BPF_MAP_TYPE_ARRAY, 4, 136, 1)
		if err != nil {
			return nil, err
		}
		keep := false
		defer func() {
			if !keep {
				unix.Close(p)
			}
		}()
		f, err := makeMap(unix.BPF_MAP_TYPE_LRU_HASH, 40, 16, 16384)
		if err != nil {
			return nil, err
		}
		defer unix.Close(f)
		prog, err := load(p, f)
		if err != nil {
			return nil, err
		}
		defer unix.Close(prog)
		a := [8]uint32{uint32(prog), uint32(dev.Index), unix.BPF_TCX_INGRESS}
		fd, err := bpf(unix.BPF_LINK_CREATE, unsafe.Pointer(&a), unsafe.Sizeof(a))
		if err != nil {
			return nil, err
		}
		keep = true
		return &link{fd, p}, nil
	}
}

func (l *link) Close() { unix.Close(l.fd); unix.Close(l.policy) }
func (l *link) Update(s Schedule) error {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return err
	}
	value := struct {
		Until    int64
		UDP, TCP [64]uint8
	}{ts.Nano() + int64(s.Lease)*1e9, s.UDP, s.TCP}
	var key uint32
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(&key)
	pin.Pin(&value)
	a := [4]uint64{uint64(l.policy), uint64(uintptr(unsafe.Pointer(&key))), uint64(uintptr(unsafe.Pointer(&value))), 0}
	_, err := bpf(unix.BPF_MAP_UPDATE_ELEM, unsafe.Pointer(&a), unsafe.Sizeof(a))
	return err
}
