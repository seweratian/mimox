package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func fixtureYAML(name string) string {
	return fmt.Sprintf("proxies: [{name: %s, type: socks5, server: 127.0.0.1, port: 9000}]\nproxy-groups: [{name: Select, type: select, proxies: [%s]}]\nrules: [\"MATCH,Select\"]\n", name, name)
}

func newStore(t *testing.T) *catalog.Store {
	t.Helper()
	dir := t.TempDir()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func seed(t *testing.T, store *catalog.Store, url string, auto bool) int64 {
	t.Helper()
	minutes := int64(1)
	id, _, err := store.CreateSubscription(t.Context(), catalog.ProfileSettings{Name: "Synthetic", URL: &url, AutoUpdate: auto},
		catalog.FetchResult{Body: []byte(fixtureYAML("Initial")), IntervalMinutes: &minutes}, catalog.RefreshOptions{Validate: compiler.ValidateSource})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// viaProxy makes the subscription update through the running proxy.
func viaProxy(t *testing.T, store *catalog.Store, id int64) {
	t.Helper()
	on := true
	if err := store.PatchProfile(t.Context(), id, catalog.ProfilePatch{UseProxyUpdate: &on}); err != nil {
		t.Fatal(err)
	}
}

func refreshStatus(t *testing.T, store *catalog.Store, id int64) (catalog.RefreshStatus, error) {
	t.Helper()
	d, err := store.Detail(t.Context(), id)
	return d.Refresh, err
}

func events(t *testing.T, store *catalog.Store, refresh func(context.Context, int64, *catalog.ScheduledRefresh) (catalog.RefreshReport, error)) (chan time.Time, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ticks := make(chan time.Time, 2)
	stopped := make(chan struct{})
	s := New(store, refresh, func(err error) { t.Log(err) })
	go func() { defer close(stopped); s.Run(ctx, ticks) }()
	t.Cleanup(func() { cancel(); wait(t, stopped) })
	return ticks, cancel, stopped
}

func wait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler synchronization timed out")
	}
}

func outcome(t *testing.T, outcomes <-chan error) error {
	t.Helper()
	select {
	case err := <-outcomes:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not finish")
		return nil
	}
}

func refresh(store *catalog.Store, ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
	return store.RefreshSubscription(ctx, id, nil, catalog.RefreshOptions{Scheduled: sched, Validate: compiler.ValidateSource})
}

func TestTickRefreshesDueAutomaticSubscriptionsOnly(t *testing.T) {
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, fixtureYAML("Fresh")) }))
	defer feed.Close()
	store := newStore(t)
	auto := seed(t, store, feed.URL, true)
	manual := seed(t, store, feed.URL, false)
	refreshed := make(chan int64, 2)
	ticks, _, _ := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		r, err := store.RefreshSubscription(ctx, id, nil, catalog.RefreshOptions{
			Scheduled: sched, Validate: compiler.ValidateSource,
			ActiveDeployment: func() string { return "deployment-1" },
		})
		if err == nil {
			refreshed <- id
		}
		return r, err
	})
	now := time.Now()
	if due, err := store.DueSubscriptions(t.Context(), now, 64); err != nil || len(due) != 0 {
		t.Fatalf("immediately due = %+v, %v", due, err)
	}
	ticks <- now
	ticks <- now.Add(2 * time.Minute)
	select {
	case id := <-refreshed:
		if id != auto {
			t.Fatalf("profile %d refreshed, want %d", id, auto)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler missed due subscription")
	}
	snap, err := store.Snapshot(t.Context(), manual)
	if err != nil {
		t.Fatal(err)
	}
	names := map[int64]string{}
	for _, node := range snap.Nodes {
		names[node.OwnerProfile] = node.UpstreamName
	}
	if names[manual] != "Initial" || names[auto] != "Fresh" {
		t.Fatalf("node names after tick = %v", names)
	}
	status, err := refreshStatus(t, store, auto)
	if err != nil || status.LastAttemptAt == nil || status.LastError != "" || status.PendingDeployment != "deployment-1" {
		t.Fatalf("refresh status = %+v, %v", status, err)
	}
	// A response without Profile-Update-Interval preserves the existing interval.
	if due, err := store.DueSubscriptions(t.Context(), now.Add(4*time.Minute), 64); err != nil || len(due) != 1 || due[0].ProfileID != auto {
		t.Fatalf("later due = %+v, %v", due, err)
	}
}

func TestAutomaticScanCannotSupersedeNewManualAdmission(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, fixtureYAML("Manual"))
	}))
	defer feed.Close()
	defer closeOnFailure(t, release)()
	store := newStore(t)
	id := seed(t, store, feed.URL, true)
	due, err := store.DueSubscriptions(t.Context(), time.Now().Add(2*time.Minute), 64)
	if err != nil || len(due) != 1 || due[0].ProfileID != id {
		t.Fatalf("due scan = %+v, %v", due, err)
	}
	results := make(chan error, 1)
	go func() {
		_, err := refresh(store, t.Context(), id, nil)
		results <- err
	}()
	wait(t, entered)
	if _, err := refresh(store, t.Context(), id, &due[0].Schedule); !errors.Is(err, catalog.ErrRefreshNotDue) {
		t.Fatalf("queued automatic refresh = %v", err)
	}
	close(release)
	if err := outcome(t, results); err != nil {
		t.Fatalf("manual refresh = %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("HTTP requests = %d, want 1", n)
	}
}

func TestAutomaticProxyFailureRecordsSafeStatusAndDelaysRetry(t *testing.T) {
	var calls atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, fixtureYAML("Unexpected"))
	}))
	defer feed.Close()
	store := newStore(t)
	id := seed(t, store, feed.URL, true)
	viaProxy(t, store, id)
	results := make(chan error, 1)
	ticks, _, _ := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		r, err := store.RefreshSubscription(ctx, id, nil, catalog.RefreshOptions{Scheduled: sched, RequireProxy: true})
		results <- err
		return r, err
	})
	now := time.Now().Add(2 * time.Minute)
	ticks <- now
	if err := outcome(t, results); !errors.Is(err, catalog.ErrRefreshProxyUnavailable) {
		t.Fatalf("proxy failure = %v", err)
	}
	status, err := refreshStatus(t, store, id)
	if err != nil || status.LastError != "ProxyUnavailable" || status.LastAttemptAt == nil {
		t.Fatalf("proxy failure status = %+v, %v", status, err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("direct HTTP requests = %d, want 0", n)
	}
	if due, err := store.DueSubscriptions(t.Context(), now.Add(30*time.Second), 64); err != nil || len(due) != 0 {
		t.Fatalf("immediate retry scan = %+v, %v", due, err)
	}
	if due, err := store.DueSubscriptions(t.Context(), now.Add(2*time.Minute), 64); err != nil || len(due) != 1 || due[0].ProfileID != id {
		t.Fatalf("later retry scan = %+v, %v", due, err)
	}
}

func TestAutomaticProxyResponseCannotCommitAfterRouteChanges(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	forwardProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, fixtureYAML("Uncommitted"))
	}))
	defer forwardProxy.Close()
	defer closeOnFailure(t, release)()
	store := newStore(t)
	url := "http://subscription.invalid/synthetic"
	id := seed(t, store, url, true)
	viaProxy(t, store, id)
	var active atomic.Bool
	active.Store(true)
	results := make(chan error, 1)
	ticks, _, _ := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		r, err := store.RefreshSubscription(ctx, id, nil, catalog.RefreshOptions{
			Scheduled: sched, RequireProxy: true, Validate: compiler.ValidateSource,
			CurrentProxy: func() string {
				if active.Load() {
					return forwardProxy.URL
				}
				return ""
			},
		})
		results <- err
		return r, err
	})
	ticks <- time.Now().Add(2 * time.Minute)
	wait(t, entered)
	active.Store(false)
	close(release)
	if err := outcome(t, results); !errors.Is(err, catalog.ErrRefreshProxyChanged) {
		t.Fatalf("changed proxy result = %v", err)
	}
	status, err := refreshStatus(t, store, id)
	if err != nil || status.LastError != "ProxyChanged" {
		t.Fatalf("proxy change status = %+v, %v", status, err)
	}
	snap, err := store.Snapshot(t.Context(), id)
	if err != nil || len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != "Initial" {
		t.Fatalf("original content lost: %+v, %v", snap.Nodes, err)
	}
}

func TestManualAdmissionSupersedesInFlightAutomaticResponse(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, fixtureYAML("Old"))
			return
		}
		io.WriteString(w, fixtureYAML("Manual"))
	}))
	defer feed.Close()
	defer closeOnFailure(t, release)()
	store := newStore(t)
	id := seed(t, store, feed.URL, true)
	results := make(chan error, 1)
	ticks, _, _ := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		r, err := refresh(store, ctx, id, sched)
		results <- err
		return r, err
	})
	ticks <- time.Now().Add(2 * time.Minute)
	wait(t, entered)
	if _, err := refresh(store, t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := outcome(t, results); !errors.Is(err, catalog.ErrSuperseded) {
		t.Fatalf("old automatic response: %v", err)
	}
	snap, err := store.Snapshot(t.Context(), id)
	if err != nil || len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != "Manual" {
		t.Fatalf("manual result lost: %+v, %v", snap.Nodes, err)
	}
}

func TestAutomaticResponseCannotOverwriteRestoredCatalog(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, fixtureYAML("Stale"))
	}))
	defer feed.Close()
	defer closeOnFailure(t, release)()
	store := newStore(t)
	id := seed(t, store, feed.URL, true)
	backup, err := archive.Export(t.Context(), store, archive.Options{Settings: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 1)
	ticks, _, _ := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		r, err := refresh(store, ctx, id, sched)
		results <- err
		return r, err
	})
	ticks <- time.Now().Add(2 * time.Minute)
	wait(t, entered)
	prepared, err := archive.PrepareRestore(backup, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.Apply(t.Context(), store, archive.Options{}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := outcome(t, results); !errors.Is(err, catalog.ErrStaleEpoch) {
		t.Fatalf("outdated attempt after current epoch: %v", err)
	}
	snap, err := store.Snapshot(t.Context(), id)
	if err != nil || len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != "Initial" {
		t.Fatalf("restored data was altered: %+v, %v", snap.Nodes, err)
	}
	status, err := refreshStatus(t, store, id)
	if err != nil || status.LastError != "" || status.LastAttemptAt != nil {
		t.Fatalf("stale request altered restored telemetry: %+v, %v", status, err)
	}
}

func TestCancellationJoinsInFlightFetch(t *testing.T) {
	entered, gone := make(chan struct{}), make(chan struct{})
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(gone)
	}))
	defer feed.Close()
	store := newStore(t)
	seed(t, store, feed.URL, true)
	ticks, cancel, done := events(t, store, func(ctx context.Context, id int64, sched *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
		return refresh(store, ctx, id, sched)
	})
	ticks <- time.Now().Add(2 * time.Minute)
	wait(t, entered)
	cancel()
	wait(t, done)
	wait(t, gone)
}

func closeOnFailure(t *testing.T, release chan struct{}) func() {
	t.Helper()
	return func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}
