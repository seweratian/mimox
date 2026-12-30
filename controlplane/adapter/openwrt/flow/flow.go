// Package flow owns the fixed TCX classifier. Its only variable input is
// a short-lived distribution over eight locally reserved listener slots.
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
	Update(Schedule) error
	Close()
}

var attach = func() (Link, error) { return nil, errors.New("TCX unavailable for this target") }

func Open() (Link, error) { return attach() }
