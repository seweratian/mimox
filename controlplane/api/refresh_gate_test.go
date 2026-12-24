package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
)

const gateFixture = `proxies:
  - {name: A, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: fixture}
proxy-groups:
  - {name: Main, type: select, proxies: [A]}
rules: ["MATCH,Main"]
`

func dueNow(t *testing.T, store *catalog.Store, now time.Time) []catalog.DueSubscription {
	t.Helper()
	due, err := store.DueSubscriptions(t.Context(), now, 64)
	if err != nil {
		t.Fatal(err)
	}
	return due
}

// An import keeps its profile while the scheduler scans without a pause.
func TestImportIsNotSupersededByTheScheduler(t *testing.T) {
	srv, store := testAPI(t)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(gateFixture)) }))
	defer host.Close()
	ctx, stop := context.WithCancel(t.Context())
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		for ctx.Err() == nil {
			due, _ := store.DueSubscriptions(ctx, time.Now(), 64)
			for _, d := range due {
				_, _ = srv.Refresh(ctx, d.ProfileID, &d.Schedule)
			}
		}
	}()
	defer func() { stop(); <-scanned }()
	for i := range 20 {
		if status, code := send(srv, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: host.URL}); status != http.StatusCreated {
			t.Fatalf("import %d: HTTP %d %s", i, status, code)
		}
	}
}

// A quarantined process leaves subscriptions alone: no request, no attempt
// time, no refresh sequence, also for a refresh that was waiting for the
// gate when the restore failed.
// gateSubscription makes a subscription of url with one node, "Before".
func gateSubscription(t *testing.T, store *catalog.Store, url string) int64 {
	t.Helper()
	body := []byte("proxies: [{name: Before, type: ss, server: fixture.invalid, port: 443, cipher: aes-128-gcm, password: p}]\n")
	id, _, err := store.CreateSubscription(t.Context(), catalog.ProfileSettings{URL: &url, AutoUpdate: true}, catalog.FetchResult{Body: body}, catalog.RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestQuarantineRefusesRefreshBeforeAdmission(t *testing.T) {
	for _, waiting := range []bool{false, true} {
		srv, store := testAPI(t)
		var requests atomic.Int32
		host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte(gateFixture))
		}))
		defer host.Close()
		id := gateSubscription(t, store, host.URL)
		now := time.Now().Add(25 * time.Hour)
		before := dueNow(t, store, now)
		if len(before) != 1 {
			t.Fatalf("due = %v", before)
		}
		if waiting {
			if err := srv.acquire(t.Context()); err != nil {
				t.Fatal(err)
			}
			go func() {
				awaitGateWaiter(t)
				srv.quarantine(httptest.NewRecorder(), "fixture")
				srv.release()
			}()
		} else {
			srv.quarantine(httptest.NewRecorder(), "fixture")
		}
		_, err := srv.Refresh(t.Context(), id, &before[0].Schedule)
		if !errors.As(err, new(*recoveryError)) {
			t.Errorf("waiting=%v: refresh = %v", waiting, err)
		}
		// The schedule holds the sequence; an attempt would end the due state.
		if after := dueNow(t, store, now); !reflect.DeepEqual(after, before) || requests.Load() != 0 {
			t.Errorf("waiting=%v: due %v, was %v; %d requests", waiting, after, before, requests.Load())
		}
	}
}

// After a quarantine during the download neither the content nor a failure
// is written, and the client learns why.
func TestQuarantineDuringADownloadRefusesTheCommit(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
		srv, store := testAPI(t)
		host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			srv.quarantine(httptest.NewRecorder(), "fixture")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(gateFixture))
		}))
		defer host.Close()
		id := gateSubscription(t, store, host.URL)
		if got, code := send(srv, http.MethodPost, "/v1/profiles/refresh", ProfileRequest{ProfileID: ID(id)}); got != http.StatusServiceUnavailable || code != "RecoveryRequired" {
			t.Errorf("download %d: HTTP %d %s", status, got, code)
		}
		if snap, err := store.Snapshot(t.Context(), id); err != nil || len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != "Before" {
			t.Errorf("download %d: nodes %+v, %v", status, snap.Nodes, err)
		}
		if d, err := store.Detail(t.Context(), id); err != nil || d.Refresh.LastError != "" {
			t.Errorf("download %d: last error %q, %v", status, d.Refresh.LastError, err)
		}
	}
}

// A catalog that cannot be written is a server error, not bad content.
func TestStorageFailureIsNotBadContent(t *testing.T) {
	srv, store := testAPI(t)
	var bad atomic.Bool
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if bad.Load() {
			_, _ = w.Write([]byte("proxies: 1"))
			return
		}
		_, _ = w.Write([]byte(gateFixture))
	}))
	defer host.Close()
	id := gateSubscription(t, store, host.URL)
	check := func(what, importCode, refreshCode, lastError string, want int) {
		t.Helper()
		content := []byte(gateFixture)
		if bad.Load() {
			content = []byte("proxies: 1")
		}
		for _, input := range []ImportRequest{{URL: host.URL}, {Content: content}} {
			if status, code := send(srv, http.MethodPost, "/v1/profiles/import", input); status != want || code != importCode {
				t.Errorf("%s: import (url %q) = HTTP %d %s", what, input.URL, status, code)
			}
		}
		if status, code := send(srv, http.MethodPost, "/v1/profiles/refresh", ProfileRequest{ProfileID: ID(id)}); status != want || code != refreshCode {
			t.Errorf("%s: refresh = HTTP %d %s", what, status, code)
		}
		if d, err := store.Detail(t.Context(), id); err != nil || d.Refresh.LastError != lastError {
			t.Errorf("%s: last error %q, %v", what, d.Refresh.LastError, err)
		}
		if rows, err := store.Profiles(t.Context()); err != nil || len(rows) != 1 {
			t.Errorf("%s: %d profiles, %v", what, len(rows), err)
		}
	}
	bad.Store(true)
	check("bad content", "SourceRejected", "RefreshFailed", "SourceRejected", http.StatusUnprocessableEntity)
	bad.Store(false)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TEMP TRIGGER refuse_node BEFORE INSERT ON nodes BEGIN SELECT RAISE(ABORT,'refused'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	check("storage", "Internal", "Internal", "RefreshFailed", http.StatusInternalServerError)
}
