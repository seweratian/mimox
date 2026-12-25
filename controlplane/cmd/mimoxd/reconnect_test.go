package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
	"github.com/seweratian/mimox/controlplane/session"
)

// reconnectEngine is an in-memory engine: one deployment runs or none.
type reconnectEngine struct {
	mu       sync.Mutex
	running  string
	prepares int
	fail     bool
}

func (e *reconnectEngine) Prepare(_ context.Context, c session.Candidate) (session.Deployment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prepares++
	if e.fail {
		return session.Deployment{}, errors.New("no cached ruleset and no network")
	}
	return session.Deployment{ID: c.PlanID, PlanID: c.PlanID, MixedPort: 17890}, nil
}

func (e *reconnectEngine) Activate(_ context.Context, d session.Deployment) (session.ActivateResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.running = d.ID
	return session.ActivateResult{}, nil
}

func (e *reconnectEngine) Observe(context.Context) (session.Observation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return session.Observation{Running: e.running != "", DeploymentID: e.running}, nil
}

func (e *reconnectEngine) Select(context.Context, string, string) error { return nil }
func (e *reconnectEngine) Unpin(context.Context, string) error          { return nil }
func (*reconnectEngine) ProviderMembers(context.Context) (map[string][]string, error) {
	return nil, nil
}
func (e *reconnectEngine) ReconcileProviders(context.Context, session.Deployment) (session.ActivateResult, error) {
	return session.ActivateResult{}, nil
}

func (e *reconnectEngine) Stop(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.running = ""
	return nil
}

func (e *reconnectEngine) started() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.prepares
}

type reconnectRig struct {
	t       *testing.T
	dir     string
	store   *catalog.Store
	engine  *reconnectEngine
	profile int64
	epoch   func(context.Context) (int64, error)
}

func newReconnectRig(t *testing.T) *reconnectRig {
	t.Helper()
	dir := t.TempDir()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	id := catalogtest.LocalYAML(t, store, "router")
	return &reconnectRig{t: t, dir: dir, store: store, engine: &reconnectEngine{}, profile: id, epoch: store.Epoch}
}

// open is one daemon lifetime over the same journal, as across a reboot.
func (r *reconnectRig) open() *session.Coordinator {
	r.t.Helper()
	c, err := session.Open(r.t.Context(), statefile.New(filepath.Join(r.dir, "session", "state.json")), r.engine,
		r.epoch, func(_ context.Context, id int64) (session.Candidate, error) {
			return session.Candidate{PlanID: "plan", Selections: map[string]session.SelectionIntent{}}, nil
		}, nopPersister{}, nil, nil, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { r.shutdown(c) })
	return c
}

func (r *reconnectRig) shutdown(c *session.Coordinator) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Shutdown(ctx); err != nil {
		r.t.Error(err)
	}
}

func (r *reconnectRig) submit(c *session.Coordinator, command string) {
	r.t.Helper()
	snapshot, err := c.Inspect(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	request := session.Request{ClientID: "user", RequestID: command + time.Now().String(), CatalogEpoch: snapshot.CatalogEpoch,
		ExpectedGeneration: snapshot.Generation, Command: command}
	if command == "start" {
		request.Payload.ProfileID = session.Counter(r.profile)
	}
	receipt, err := c.Submit(r.t.Context(), request)
	for err == nil && receipt.Status == session.Accepted {
		time.Sleep(10 * time.Millisecond)
		receipt, err = c.Result(r.t.Context(), request.ClientID, request.RequestID, request.CatalogEpoch)
	}
	if err != nil || receipt.Status != session.Succeeded {
		r.t.Fatalf("%s = %+v, %v", command, receipt, err)
	}
}

// reboot runs the user's session, shuts the daemon down like SIGTERM,
// applies between, then runs auto-reconnect in the next daemon.
func (r *reconnectRig) reboot(between func(*session.Coordinator)) (*session.Coordinator, string) {
	r.t.Helper()
	first := r.open()
	r.submit(first, "start")
	if between != nil {
		between(first)
	}
	r.shutdown(first)
	next := r.open()
	var log bytes.Buffer
	autoReconnect(r.t.Context(), next, r.store, &log)
	return next, log.String()
}

func (r *reconnectRig) status(c *session.Coordinator) string {
	r.t.Helper()
	snapshot, err := c.Inspect(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return snapshot.Status
}

func TestAutoReconnectAfterReboot(t *testing.T) {
	rig := newReconnectRig(t)
	next, log := rig.reboot(nil)
	if rig.status(next) != session.Active || !strings.Contains(log, "started again") {
		t.Fatalf("not reconnected: %s, log %q", rig.status(next), log)
	}
	if rig.engine.started() != 2 {
		t.Fatalf("engine prepared %d times, want 2", rig.engine.started())
	}
}

func TestAutoReconnectRespectsAnExplicitStop(t *testing.T) {
	rig := newReconnectRig(t)
	next, log := rig.reboot(func(c *session.Coordinator) { rig.submit(c, "stop") })
	if rig.status(next) != session.Idle || log != "" || rig.engine.started() != 1 {
		t.Fatalf("stopped session came back: %s, log %q", rig.status(next), log)
	}
}

func TestAutoReconnectNeverCrossesACatalogChange(t *testing.T) {
	rig := newReconnectRig(t)
	next, log := rig.reboot(func(*session.Coordinator) {
		// A restore in between moves the catalog epoch.
		catalogtest.BumpEpoch(t, rig.store)
	})
	if rig.status(next) != session.Idle || !strings.Contains(log, "profiles changed") || rig.engine.started() != 1 {
		t.Fatalf("reconnected across a restore: %s, log %q", rig.status(next), log)
	}
}

// A restore may also land after the checks, just before the start itself.
func TestAutoReconnectStartsOnlyInItsOwnCatalog(t *testing.T) {
	rig := newReconnectRig(t)
	first := rig.open()
	rig.submit(first, "start")
	rig.shutdown(first)
	// reads counts the epoch reads of the next daemon: the last one before
	// the start is the snapshot's.
	reads := 0
	rig.epoch = func(ctx context.Context) (int64, error) {
		if reads++; reads == 1 {
			catalogtest.BumpEpoch(t, rig.store)
		}
		return rig.store.Epoch(ctx)
	}
	next := rig.open()
	reads = 0
	var log bytes.Buffer
	autoReconnect(t.Context(), next, rig.store, &log)
	if rig.engine.started() != 1 {
		t.Fatalf("started a profile of another catalog, log %q", log.String())
	}
}

func TestAutoReconnectSkipsADeletedProfile(t *testing.T) {
	rig := newReconnectRig(t)
	next, log := rig.reboot(func(*session.Coordinator) {
		if err := rig.store.DeleteProfile(t.Context(), rig.profile); err != nil {
			t.Fatal(err)
		}
	})
	if rig.status(next) != session.Idle || !strings.Contains(log, "no longer exists") || rig.engine.started() != 1 {
		t.Fatalf("deleted profile: %s, log %q", rig.status(next), log)
	}
}

func TestAutoReconnectFailureOnlyLogs(t *testing.T) {
	rig := newReconnectRig(t)
	next, log := rig.reboot(func(*session.Coordinator) {
		rig.engine.mu.Lock()
		rig.engine.fail = true
		rig.engine.mu.Unlock()
	})
	if rig.status(next) != session.Idle || !strings.Contains(log, "did not start") {
		t.Fatalf("failed reconnect: %s, log %q", rig.status(next), log)
	}
	// The intent stays for the next boot, when the network may be back.
	if next.ReconnectIntent() == nil {
		t.Fatal("a failed reconnect dropped the intent")
	}
}

// nopPersister accepts every selection write without a catalog.
type nopPersister struct{}

func (nopPersister) Member(session.Deployment, string, string, []string) (json.RawMessage, bool, error) {
	return json.RawMessage(`{}`), false, nil
}
func (nopPersister) Write(context.Context, int64, string, session.Counter, json.RawMessage, bool) error {
	return nil
}
