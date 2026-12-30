// Package flow owns fixed TCX and socket-creator programs. Only validated
// scope filters and short-lived schedules for eight local slots are loaded.
package flow

import "errors"

type Schedule struct {
	UDP   [64]uint8
	TCP   [64]uint8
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
