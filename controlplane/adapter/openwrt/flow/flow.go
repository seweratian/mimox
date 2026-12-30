// Package flow owns fixed TCX and socket-creator programs. Only validated
// scope filters and short-lived schedules for eight local slots are loaded.
package flow

import "errors"

type Schedule struct {
	Pins  [128]int64
	UDP   [128]uint8
	TCP   [128]uint8
	Lease int
}

func (s Schedule) Valid() bool {
	if s.Lease < 5 || s.Lease > 120 {
		return false
	}
	for i, n := range s.UDP {
		if n > 8 || s.TCP[i] > 8 {
			return false
		}
	}
	return true
}

type Link interface {
	Native() bool
	Update(Schedule) error
	Close()
}

type Scope struct {
	Listeners                              map[uint32]int
	Pins                                   []string
	Native                                 bool
	LAN, Bypass, Exclude                   []string
	BypassMAC, OnlyMAC                     []string
	BypassTCP, OnlyTCP, BypassUDP, OnlyUDP []int
}

var attach = func([]int, []string, Scope) (Link, error) { return nil, errors.New("TCX unavailable for this target") }

func Open() (Link, error) { return Bind(nil, nil) }

func Bind(indices []int, processes []string) (Link, error) {
	return attach(indices, processes, Scope{})
}

func BindScope(ids []int, names []string, scope Scope) (Link, error) {
	return attach(ids, names, scope)
}

// appBuckets restricts each family and transport independently to a
// process's preferred members. Preserve relative health weights. An empty
// preference or a fully unhealthy subset uses the ordinary healthy pool.
func appBuckets(table [128]uint8, mask uint8) [128]uint8 {
	if mask == 0 {
		return table
	}
	for base := 0; base < 128; base += 64 {
		var eligible [64]uint8
		n := 0
		for _, slot := range table[base : base+64] {
			if slot > 0 && mask&(1<<(slot-1)) != 0 {
				eligible[n] = slot
				n++
			}
		}
		if n > 0 {
			for j := 0; j < 64; j++ {
				table[base+j] = eligible[j*n/64]
			}
		}
	}
	return table
}
