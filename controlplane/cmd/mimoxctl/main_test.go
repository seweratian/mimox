package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestCLIWaitsForReceiptAndKeepsWireCountersExact(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const wide = session.Counter(9007199254740993)
	var submitted session.Request
	var mu sync.Mutex
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing discovery authorization")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		respond := func(v any) {
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/session/inspect":
			respond(session.Snapshot{CatalogEpoch: wide, Generation: wide + 1})
		case "POST /v1/session/submit":
			if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if submitted.CatalogEpoch != wide || submitted.ExpectedGeneration != wide+1 ||
				submitted.Payload.ProfileID != wide || submitted.Command != "start" ||
				submitted.ClientID == "" || submitted.RequestID == "" {
				t.Errorf("wrong submission %+v", submitted)
			}
			w.WriteHeader(http.StatusAccepted)
			respond(session.Receipt{Status: "Accepted", ClientID: submitted.ClientID, RequestID: submitted.RequestID})
		case "POST /v1/session/result":
			var query api.ResultRequest
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if query.CatalogEpoch != wide || query.ClientID != submitted.ClientID || query.RequestID != submitted.RequestID {
				t.Error("result query did not preserve accepted request identity")
			}
			respond(session.Receipt{Status: "Succeeded", ClientID: submitted.ClientID, RequestID: submitted.RequestID, Generation: wide + 2})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })
	var output bytes.Buffer
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "start", fmt.Sprint(wide)}, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"generation":"9007199254740995"`)) ||
		!bytes.Contains(output.Bytes(), []byte(`"status":"Succeeded"`)) {
		t.Fatalf("terminal receipt was not printed: %s", output.String())
	}

	// Machine callers such as the OpenWrt rpcd bridge read the raw snapshot.
	output.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "inspect", "--json"}, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil || snapshot["generation"] != "9007199254740994" {
		t.Fatalf("inspect --json printed %s (%v)", output.String(), err)
	}
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "inspect", "--yaml"}, &output, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown inspect option accepted")
	}
}
