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
	all := []string{"domain ~.", "default-route true", "dns 198.18.0.2"}
	for _, c := range []struct {
		name    string
		seen    time.Duration // when resolved knows the link
		cleared int           // the command before which it clears the link
		gone    time.Duration // when the TUN closes
		want    []string
		failed  bool
	}{
		{"at once", 0, 0, time.Hour, all, false},
		{"the link is seen late", 10 * time.Second, 0, time.Hour, all, false},
		{"cleared between the settings", 0, 3, time.Hour, all, false},
		{"cleared after them", 0, 20, time.Hour, all, false},
		{"never seen", time.Hour, 0, time.Hour, nil, true},
		{"stopped meanwhile", time.Hour, 0, time.Second, nil, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			begin, commands := time.Now(), 0
			var link []string
			run = func(argv []string) (string, error) {
				if time.Since(begin) < c.seen {
					return "", errors.New("Link 6 not known")
				}
				if commands++; commands == c.cleared {
					link = nil
				}
				if len(argv) == 3 {
					return "Link 6 (Meta): " + strings.TrimPrefix(strings.Join(link, " "), "domain "), nil
				}
				link = append(link, argv[1]+" "+argv[3])
				return "", nil
			}
			err := claimDNS(func() bool { return time.Since(begin) < c.gone }, 30*time.Second)
			slices.Sort(link)
			want := slices.Sorted(slices.Values(c.want))
			if (err != nil) != c.failed || !slices.Equal(slices.Compact(link), want) {
				t.Errorf("%s: %q, %v", c.name, link, err)
			}
		})
	}
}
