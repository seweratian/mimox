package session

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// later runs f once the caller has had time to start waiting. It only makes
// the waiting path the one exercised; no assertion depends on the delay.
func later(t *testing.T, f func()) {
	timer := time.AfterFunc(50*time.Millisecond, f)
	t.Cleanup(func() { timer.Stop() })
}

func TestWatchWaitsForTheNextEvent(t *testing.T) {
	var epoch atomic.Int64
	c, _ := newSession(t, &memoryJournal{}, &fakeEngine{}, &epoch)
	snap, err := c.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cursor := Cursor{InstanceID: snap.InstanceID, EventSeq: snap.EventSeq}

	quiet, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if events, err := c.Watch(quiet, cursor); len(events) != 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("watch without a change = %+v, %v; want no events and the deadline", events, err)
	}

	stop := command("stop", "s", 0, snap.Generation, 0)
	later(t, func() { _, _ = c.Submit(context.Background(), stop) })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	events, err := c.Watch(ctx, cursor)
	if err != nil || len(events) == 0 || events[0].Receipt == nil || events[0].Receipt.RequestID != "s" {
		t.Fatalf("watch = %+v, %v; want the stop's admission", events, err)
	}
}

func TestSettledWaitsForTheTerminalReceipt(t *testing.T) {
	release := make(chan struct{})
	f := &fakeEngine{activate: func(context.Context, Deployment) error { <-release; return nil }}
	var epoch atomic.Int64
	c, _ := newSession(t, &memoryJournal{}, f, &epoch)
	start := command("start", "a", 0, 0, 1)
	if _, err := c.Submit(t.Context(), start); err != nil {
		t.Fatal(err)
	}

	quiet, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if got, err := c.Settled(quiet, "user", "a", 0); got.Status != Accepted || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("settled while running = %s, %v; want Accepted and the deadline", got.Status, err)
	}

	later(t, func() { close(release) })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if got, err := c.Settled(ctx, "user", "a", 0); err != nil || got.Status != Succeeded {
		t.Fatalf("settled = %+v, %v", got, err)
	}
}

func TestStopAndSettleWaitsOutABusyStop(t *testing.T) {
	f := &fakeEngine{}
	var epoch atomic.Int64
	c, _ := newSession(t, &memoryJournal{}, f, &epoch)
	_ = execute(t, c, command("start", "a", 0, 0, 1))
	release := make(chan struct{})
	f.stopGate = release
	// A user stop is executing, so another stop is Busy until it settles.
	if _, err := c.Submit(t.Context(), command("stop", "user-stop", 0, 1, 0)); err != nil {
		t.Fatal(err)
	}
	_, err := c.Submit(t.Context(), command("stop", "probe", 0, 2, 0))
	assertCode(t, err, "Busy")

	later(t, func() { close(release) })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := c.StopAndSettle(ctx, "host"); err != nil {
		t.Fatal(err)
	}
	snap, err := c.Inspect(t.Context())
	if err != nil || snap.Status != Idle || snap.Operation != nil {
		t.Fatalf("after stop = %+v, %v", snap, err)
	}
	if got := result(t, c, command("stop", "user-stop", 0, 1, 0)); got.Status != Succeeded {
		t.Fatalf("queued user stop = %+v", got)
	}
}
