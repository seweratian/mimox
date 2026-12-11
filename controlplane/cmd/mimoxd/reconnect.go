package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

const reconnectClient = "mimoxd-reconnect"

// autoReconnect starts the session the user left running before the daemon
// stopped (a router reboot), through the ordinary command path. It never
// guesses across a catalog change: a restore or migration in between, or a
// deleted profile, leaves the router idle. Every outcome is only logged; the
// management endpoints keep serving either way.
func autoReconnect(ctx context.Context, coordinator *session.Coordinator, store *catalog.Store, log io.Writer) {
	intent := coordinator.ReconnectIntent()
	if intent == nil {
		return
	}
	note := func(format string, args ...any) {
		fmt.Fprintf(log, "mimoxd: auto-reconnect: "+format+"\n", args...)
	}
	epoch, err := store.Epoch(ctx)
	if err != nil {
		note("not started: %v", err)
		return
	}
	if session.Counter(epoch) != intent.CatalogEpoch {
		note("not started: the profiles changed since (catalog epoch %d, was %d)", epoch, intent.CatalogEpoch)
		return
	}
	profiles, err := store.Profiles(ctx)
	if err != nil {
		note("not started: %v", err)
		return
	}
	if !slices.ContainsFunc(profiles, func(p catalog.ProfileSummary) bool { return p.ID == intent.ProfileID }) {
		note("not started: profile %d no longer exists", intent.ProfileID)
		return
	}
	snapshot, err := coordinator.Inspect(ctx)
	if err != nil {
		note("not started: %v", err)
		return
	}
	if snapshot.Status != session.Idle || snapshot.Operation != nil {
		note("not started: a session is already %s", snapshot.Status)
		return
	}
	systemProxy := intent.SystemProxy
	request := session.Request{ClientID: reconnectClient, RequestID: rand.Text(), CatalogEpoch: snapshot.CatalogEpoch,
		ExpectedGeneration: snapshot.Generation, Command: "start",
		Payload: session.Payload{ProfileID: session.Counter(intent.ProfileID), SystemProxy: &systemProxy}}
	receipt, err := coordinator.Submit(ctx, request)
	for err == nil && receipt.Status == session.Accepted {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(100 * time.Millisecond):
			receipt, err = coordinator.Result(ctx, request.ClientID, request.RequestID, request.CatalogEpoch)
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
	case err != nil:
		note("profile %d did not start: %v", intent.ProfileID, err)
	case receipt.Status != session.Succeeded && receipt.Failure != nil:
		note("profile %d did not start: %s at %s: %s", intent.ProfileID, receipt.Failure.Code, receipt.Failure.Stage, receipt.Failure.Message)
	case receipt.Status != session.Succeeded:
		note("profile %d did not start: %s", intent.ProfileID, receipt.Status)
	default:
		note("profile %d started again", intent.ProfileID)
	}
}

// waitForHelper gives a gateway helper started at the same time as mimoxd
// up to limit to answer, so a reconnect does not race its socket.
func waitForHelper(ctx context.Context, capture session.CaptureAdapter, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for !capture.Capabilities().SystemProxySupported && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
