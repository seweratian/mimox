package main

import (
	"errors"
	"maps"
	"testing"
	"testing/synctest"
	"time"
)

// fakeResolved answers as resolvectl does.
type fakeResolved struct {
	link   map[string]string
	before func(setting string, set bool) error // runs before each command
}

func (f *fakeResolved) run(argv []string) (string, error) {
	set := len(argv) == 4
	if err := f.before(argv[1], set); err != nil {
		return "", err
	}
	if set {
		f.link[argv[1]] = argv[3]
		return "", nil
	}
	value := f.link[argv[1]]
	if argv[1] == "default-route" {
		value = map[string]string{"true": "yes", "": "no"}[value]
	}
	return "Link 6 (Meta): " + value, nil
}

func TestClaimDNS(t *testing.T) {
	real := run
	defer func() { run = real }()
	all := map[string]string{"domain": "~.", "default-route": "true", "dns": "198.18.0.2"}
	lost := errors.New("Link 6 not known")
	// before gets the time since the start and how many commands ran.
	for _, c := range []struct {
		name   string
		before func(f *fakeResolved, at time.Duration, n int, setting string, set bool) error
		gone   time.Duration // when the TUN closes
		want   map[string]string
		failed bool
	}{
		{"at once", func(*fakeResolved, time.Duration, int, string, bool) error { return nil }, time.Hour, all, false},
		{"the link is seen late", func(_ *fakeResolved, at time.Duration, _ int, _ string, _ bool) error {
			if at < 10*time.Second {
				return lost
			}
			return nil
		}, time.Hour, all, false},
		{"one setting fails at first", func(_ *fakeResolved, at time.Duration, _ int, setting string, set bool) error {
			if at < time.Second && set && setting == "default-route" {
				return errors.New("timed out")
			}
			return nil
		}, time.Hour, all, false},
		{"the last setting fails at first", func(_ *fakeResolved, at time.Duration, _ int, setting string, set bool) error {
			if at < time.Second && set && setting == "dns" {
				return errors.New("timed out")
			}
			return nil
		}, time.Hour, all, false},
		{"cleared between the settings", func(f *fakeResolved, _ time.Duration, n int, _ string, _ bool) error {
			if n == 3 {
				clear(f.link)
			}
			return nil
		}, time.Hour, all, false},
		{"cleared after them", func(f *fakeResolved, _ time.Duration, n int, _ string, _ bool) error {
			if n == 20 {
				clear(f.link)
			}
			return nil
		}, time.Hour, all, false},
		{"only the server is lost", func(f *fakeResolved, _ time.Duration, n int, _ string, _ bool) error {
			if n == 20 {
				delete(f.link, "dns")
			}
			return nil
		}, time.Hour, all, false},
		{"never stays set", func(f *fakeResolved, _ time.Duration, _ int, setting string, set bool) error {
			if setting == "domain" && !set {
				clear(f.link)
			}
			return nil
		}, time.Hour, all, true},
		{"never seen", func(*fakeResolved, time.Duration, int, string, bool) error { return lost }, time.Hour, nil, true},
		{"stopped meanwhile", func(*fakeResolved, time.Duration, int, string, bool) error { return lost }, time.Second, nil, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			begin, n := time.Now(), 0
			f := &fakeResolved{link: map[string]string{}}
			f.before = func(setting string, set bool) error {
				n++
				return c.before(f, time.Since(begin), n, setting, set)
			}
			run = f.run
			err := claimDNS(func() bool { return time.Since(begin) < c.gone }, 30*time.Second)
			if (err != nil) != c.failed || !maps.Equal(f.link, c.want) {
				t.Errorf("%s: %q, %v", c.name, f.link, err)
			}
			if took := time.Since(begin); took > 31*time.Second {
				t.Errorf("%s: ran for %s", c.name, took)
			}
		})
	}
}
