package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestClaimDNS(t *testing.T) {
	real := run
	defer func() { run = real }()
	all := []string{"domain Meta ~.", "default-route Meta true", "dns Meta 198.18.0.2"}
	for _, c := range []struct {
		name   string
		late   int           // the step resolved does not take at first
		ready  time.Duration // when it does
		gone   time.Duration // when the TUN closes
		done   int
		failed bool
	}{
		{"at once", 0, 0, time.Hour, 3, false},
		{"the link is seen late", 0, 10 * time.Second, time.Hour, 3, false},
		{"a later step is lost", 1, 5 * time.Second, time.Hour, 3, false},
		{"the last step is lost", 2, 5 * time.Second, time.Hour, 3, false},
		{"never", 0, time.Hour, time.Hour, 0, true},
		{"stopped meanwhile", 1, time.Hour, time.Second, 1, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			begin := time.Now()
			var done []string
			run = func(argv []string) (string, error) {
				if len(done) == c.late && time.Since(begin) < c.ready {
					return "", errors.New("Link 6 not known")
				}
				done = append(done, strings.Join(argv[1:], " "))
				return "", nil
			}
			err := claimDNS(func() bool { return time.Since(begin) < c.gone }, 30*time.Second)
			if (err != nil) != c.failed || !slices.Equal(done, all[:c.done]) {
				t.Errorf("%s: %q, %v", c.name, done, err)
			}
		})
	}
}
