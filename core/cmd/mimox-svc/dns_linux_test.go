package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestClaimDNSWaitsForTheLink(t *testing.T) {
	real := run
	defer func() { run = real }()
	var done []string
	failures := 2
	run = func(argv []string) (string, error) {
		if failures > 0 {
			failures--
			return "", errors.New("Link 6 not known")
		}
		done = append(done, strings.Join(argv, " "))
		return "", nil
	}
	claimDNS()
	if want := []string{"resolvectl domain Meta ~.", "resolvectl default-route Meta true", "resolvectl dns Meta 198.18.0.2"}; !slices.Equal(done, want) {
		t.Fatalf("got %q", done)
	}
}
