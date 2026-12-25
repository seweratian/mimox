package session

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestRunWaitsForTheOutcome(t *testing.T) {
	c, _ := newSession(t, &memoryJournal{}, &fakeEngine{}, new(atomic.Int64))
	start := command("start", "s", 0, 0, 1)
	first, err := c.Run(t.Context(), start)
	if err != nil || first.Status != Succeeded || first.Active == nil {
		t.Fatalf("start: %+v %v", first, err)
	}
	if again, err := c.Run(t.Context(), start); err != nil || again.Status != Succeeded {
		t.Fatalf("the same request again: %+v %v", again, err)
	}
}

func TestRunEndsWithItsContext(t *testing.T) {
	release := make(chan struct{})
	c, _ := newSession(t, &memoryJournal{}, &fakeEngine{prepare: func(context.Context, Candidate) error { <-release; return nil }}, new(atomic.Int64))
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := make(chan error, 1)
	go func() {
		_, err := c.Run(ctx, command("start", "s", 0, 0, 1))
		cancelled <- err
	}()
	cancel()
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait: %v", err)
	}
}

func TestStopSettlesWhateverIsRunning(t *testing.T) {
	preparing := make(chan struct{})
	c, _ := newSession(t, &memoryJournal{}, &fakeEngine{prepare: func(ctx context.Context, _ Candidate) error {
		close(preparing)
		<-ctx.Done()
		return ctx.Err()
	}}, new(atomic.Int64))
	if err := c.Stop(t.Context(), "idle"); err != nil {
		t.Fatalf("stopping an idle session: %v", err)
	}
	if _, err := c.Submit(t.Context(), command("start", "s", 0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	<-preparing
	// Two callers at once: one waits out the other.
	both := make(chan error, 2)
	for range 2 {
		go func() { both <- c.Stop(t.Context(), "both") }()
	}
	for range 2 {
		if err := <-both; err != nil {
			t.Fatalf("stop: %v", err)
		}
	}
	if s, err := c.Inspect(t.Context()); err != nil || s.Status != Idle || s.Active != nil {
		t.Fatalf("after stop: %+v %v", s, err)
	}
}
