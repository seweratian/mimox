package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
)

// sendFrom is send from a client that states the catalog it read.
func sendFrom(srv *Server, epoch, method, path string, payload any) (int, string) {
	body, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set(wire.CatalogEpochHeader, epoch)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	var e Error
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return rec.Code, e.Code
}

// restoreOther replaces srv's catalog with another daemon's backup, in which
// the same IDs name other things.
func restoreOther(t *testing.T, srv *Server, epoch string) {
	t.Helper()
	other, _ := openPersistenceServer(t)
	importFixtureProfile(t, other, "Restored")
	backup := call(t, other, http.MethodPost, "/v1/backup/export", struct{}{}, http.StatusOK, nil)
	if status, code := sendFrom(srv, epoch, http.MethodPost, "/v1/backup/import", map[string]any{"data": backup}); status != http.StatusOK {
		t.Fatalf("restore from the current catalog = %d %s", status, code)
	}
}

func catalogNow(t *testing.T, srv *Server) string {
	t.Helper()
	return string(call(t, srv, http.MethodGet, "/v1/profiles", nil, http.StatusOK, nil)) +
		string(call(t, srv, http.MethodGet, "/v1/profiles/detail?profileId=1", nil, http.StatusOK, nil))
}

// A client that read the catalog before a restore holds IDs that may name
// something else after it. Nothing it asks for by ID may happen.
func TestOldCatalogIDsAreRefusedAfterRestore(t *testing.T) {
	srv, _ := openPersistenceServer(t)
	id := importFixtureProfile(t, srv, "Current")
	var before struct {
		CatalogEpoch string `json:"catalogEpoch"`
	}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &before)
	restoreOther(t, srv, before.CatalogEpoch)
	want := catalogNow(t, srv)

	profile := map[string]any{"profileId": id}
	with := func(fields map[string]any) map[string]any {
		for k, v := range profile {
			fields[k] = v
		}
		return fields
	}
	start := func(command string, payload any) map[string]any {
		var now struct {
			CatalogEpoch, Generation string
		}
		call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &now)
		return map[string]any{"clientId": "old", "requestId": command, "catalogEpoch": now.CatalogEpoch,
			"expectedGeneration": now.Generation, "command": command, "payload": payload}
	}
	for _, edit := range []struct {
		method, path string
		payload      any
	}{
		{http.MethodPost, "/v1/profiles/update", with(map[string]any{"name": "Old view"})},
		{http.MethodPost, "/v1/profiles/refresh", profile},
		{http.MethodPost, "/v1/profiles/delete", profile},
		{http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": "1", "hidden": true}},
		{http.MethodPost, "/v1/nodes/archive", map[string]any{"nodeId": "1"}},
		{http.MethodPost, "/v1/nodes/place", map[string]any{"nodeId": "1", "place": map[string]any{"country": "JP"}}},
		{http.MethodPost, "/v1/library/picks", map[string]any{"nodeId": "1"}},
		{http.MethodDelete, "/v1/library/picks/1", nil},
		{http.MethodPost, "/v1/selections/set", with(map[string]any{"group": "Main", "member": map[string]any{"builtin": "DIRECT"}})},
		{http.MethodPost, "/v1/overrides/upsert", with(map[string]any{"name": "x", "kind": "yaml_merge", "content": "mode: rule", "enabled": true, "priority": "0"})},
		// Starting reads the session anew, so only the header tells.
		{http.MethodPost, "/v1/session/submit", start("start", profile)},
	} {
		if status, code := sendFrom(srv, before.CatalogEpoch, edit.method, edit.path, edit.payload); status != http.StatusConflict || code != "StaleEpoch" {
			t.Errorf("%s %s from the old catalog = %d %s", edit.method, edit.path, status, code)
		}
	}
	if now := catalogNow(t, srv); now != want {
		t.Errorf("the restored catalog changed:\n%s\nwant\n%s", now, want)
	}
	// Stopping names nothing in the catalog and must always work.
	if status, code := sendFrom(srv, before.CatalogEpoch, http.MethodPost, "/v1/session/submit", start("stop", struct{}{})); status >= 300 {
		t.Errorf("stop from the old catalog = %d %s", status, code)
	}
	// Reading the session is how a client learns of the new catalog.
	if status, code := sendFrom(srv, before.CatalogEpoch, http.MethodGet, "/v1/session/inspect", nil); status != http.StatusOK {
		t.Errorf("inspect from the old catalog = %d %s", status, code)
	}
	if status, code := sendFrom(srv, "x", http.MethodGet, "/v1/session/inspect", nil); status != http.StatusBadRequest {
		t.Errorf("malformed epoch = %d %s", status, code)
	}
	var now struct{ CatalogEpoch string }
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &now)
	rename := with(map[string]any{"name": "Seen"})
	if status, code := sendFrom(srv, now.CatalogEpoch, http.MethodPost, "/v1/profiles/update", rename); status != http.StatusOK {
		t.Errorf("edit from the new catalog = %d %s", status, code)
	}
	// An older client states nothing and is served as before.
	if status, code := send(srv, http.MethodPost, "/v1/profiles/update", rename); status != http.StatusOK {
		t.Errorf("edit without an epoch = %d %s", status, code)
	}
}

// awaitGateWaiter returns once a goroutine waits for a server's gate.
func awaitGateWaiter(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		stacks := make([]byte, 1<<20)
		for stack := range strings.SplitSeq(string(stacks[:runtime.Stack(stacks, true)]), "\n\n") {
			if strings.Contains(stack, "[select") && strings.Contains(stack, "(*Server).takeGate(") {
				return
			}
		}
	}
	t.Error("nothing waits for the gate")
}

// An edit that was already waiting while the restore ran is checked once it
// gets its turn, not when it arrived.
func TestEditWaitingBehindRestoreIsRefused(t *testing.T) {
	srv, store := openPersistenceServer(t)
	id := importFixtureProfile(t, srv, "Current")
	before, err := store.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		status int
		code   string
	}
	done := make(chan answer, 1)
	go func() {
		status, code := sendFrom(srv, strconv.FormatInt(before, 10), http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": id, "name": "Late"})
		done <- answer{status, code}
	}()
	awaitGateWaiter(t)
	catalogtest.BumpEpoch(t, store)
	srv.release()
	if got := <-done; got != (answer{http.StatusConflict, "StaleEpoch"}) {
		t.Fatalf("waiting edit = %+v", got)
	}
}
