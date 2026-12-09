package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A restart keeps the session the user left running; only a stop clears it.
func TestReconnectIntentSurvivesShutdownButNotStop(t *testing.T) {
	j, engine, capture := &memoryJournal{}, &fakeEngine{}, newFakeCaptureAdapter()
	var epoch atomic.Int64
	epoch.Store(4)
	c := openWithCapture(t, j, engine, capture, &epoch)
	if c.ReconnectIntent() != nil {
		t.Fatal("a fresh session has a reconnect intent")
	}
	enabled := true
	start := Request{ClientID: "u", RequestID: "start", CatalogEpoch: 4, Command: "start",
		Payload: Payload{ProfileID: 2, SystemProxy: &enabled}}
	if got := execute(t, c, start); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	want := ReconnectIntent{CatalogEpoch: 4, ProfileID: 2, SystemProxy: true}
	if got := c.ReconnectIntent(); got == nil || *got != want {
		t.Fatalf("intent after start = %+v, want %+v", got, want)
	}
	proxyOff := false
	off := Request{ClientID: "u", RequestID: "off", CatalogEpoch: 4, ExpectedGeneration: 1, Command: "setSystemProxy",
		Payload: Payload{SystemProxy: &proxyOff}}
	if got := execute(t, c, off); got.Status != Succeeded {
		t.Fatalf("setSystemProxy = %+v", got)
	}
	want.SystemProxy = false
	if got := c.ReconnectIntent(); got == nil || *got != want {
		t.Fatalf("intent after setSystemProxy = %+v, want %+v", got, want)
	}

	// SIGTERM: the coordinator shuts down and a new one opens the journal.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	reopened := openWithCapture(t, j, engine, capture, &epoch)
	if got := reopened.ReconnectIntent(); got == nil || *got != want {
		t.Fatalf("intent after restart = %+v, want %+v", got, want)
	}
	snapshot, err := reopened.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != Idle {
		t.Fatalf("a restart started the session by itself: %s", snapshot.Status)
	}

	restart := Request{ClientID: "u", RequestID: "again", CatalogEpoch: 4, ExpectedGeneration: snapshot.Generation,
		Command: "start", Payload: Payload{ProfileID: 2}}
	if got := execute(t, reopened, restart); got.Status != Succeeded {
		t.Fatalf("start = %+v", got)
	}
	stop := Request{ClientID: "u", RequestID: "stop", CatalogEpoch: 4, ExpectedGeneration: snapshot.Generation + 1, Command: "stop"}
	if got := execute(t, reopened, stop); got.Status != Succeeded {
		t.Fatalf("stop = %+v", got)
	}
	if got := reopened.ReconnectIntent(); got != nil {
		t.Fatalf("intent after stop = %+v", got)
	}
}
