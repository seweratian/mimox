package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestShutdownIsOnlyServedWhenTheDaemonOwnsItsProcess(t *testing.T) {
	srv, _ := testAPI(t)
	hello := func() []string {
		var out struct {
			Operations []string `json:"operations"`
		}
		call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &out)
		return out.Operations
	}
	if slices.Contains(hello(), "daemon.shutdown") {
		t.Fatal("an embedded control plane advertises daemon.shutdown")
	}
	call(t, srv, http.MethodPost, "/v1/daemon/shutdown", nil, http.StatusNotFound, nil)

	stops := 0
	srv.AllowShutdown(func() { stops++ })
	if !slices.Contains(hello(), "daemon.shutdown") {
		t.Fatal("hello misses daemon.shutdown")
	}
	// Like every route, it needs the local credential.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/daemon/shutdown", nil))
	if rec.Code != http.StatusUnauthorized || stops != 0 {
		t.Fatalf("unauthenticated shutdown = %d, stops %d", rec.Code, stops)
	}
	call(t, srv, http.MethodGet, "/v1/daemon/shutdown", nil, http.StatusMethodNotAllowed, nil)
	var res struct {
		Accepted bool `json:"accepted"`
	}
	call(t, srv, http.MethodPost, "/v1/daemon/shutdown", nil, http.StatusAccepted, &res)
	if !res.Accepted || stops != 1 {
		t.Fatalf("shutdown = %+v, stops %d", res, stops)
	}
}
