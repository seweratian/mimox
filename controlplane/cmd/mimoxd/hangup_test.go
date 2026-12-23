package main

import (
	"context"
	"io"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

// countingCapture counts observations; it never owns anything.
type countingCapture struct{ observed atomic.Int64 }

func (c *countingCapture) Capabilities() session.Capabilities { return session.Capabilities{} }
func (c *countingCapture) Observe(context.Context, *session.Deployment, bool) (session.ResourceFact, error) {
	c.observed.Add(1)
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
func (c *countingCapture) Apply(context.Context, session.Deployment) (session.ResourceFact, error) {
	return session.ResourceFact{}, nil
}
func (c *countingCapture) Release(context.Context) (session.ResourceFact, error) {
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
func (c *countingCapture) Repair(context.Context, string) (session.ResourceFact, error) {
	return session.ResourceFact{}, nil
}

// SIGHUP re-observes at once without stopping the daemon.
func TestHangupReconcilesWithoutRestart(t *testing.T) {
	signals := make(chan os.Signal, 1)
	hangups = func() (<-chan os.Signal, func()) { return signals, func() {} }
	t.Cleanup(func() { hangups = notifyHangup })
	capture := &countingCapture{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		done <- runWithAdapters(ctx, []string{"--data-dir", dir, "--listen", "127.0.0.1:0"}, io.Discard, capture, nil)
	}()
	deadline := time.After(10 * time.Second)
	waitFor := func(n int64) {
		for capture.observed.Load() < n {
			select {
			case err := <-done:
				t.Fatalf("daemon stopped: %v", err)
			case <-deadline:
				t.Fatalf("observed %d times, want %d", capture.observed.Load(), n)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	for {
		client, err := localhost.Connect(dir)
		if err == nil {
			client.Close()
			break
		}
		waitFor(0)
		time.Sleep(10 * time.Millisecond)
	}
	before := capture.observed.Load()
	signals <- syscall.SIGHUP
	waitFor(before + 1)
	signals <- syscall.SIGHUP
	waitFor(before + 2)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
