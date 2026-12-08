package stockengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func newMockMihomoMux(t *testing.T, secret string) (*http.ServeMux, *sync.Mutex, *[]string, *bool) {
	t.Helper()
	var mu sync.Mutex
	closedIDs := []string{}
	closedAll := false
	mux := http.NewServeMux()
	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("/connections", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"uploadTotal":   1234,
				"downloadTotal": -5,
				"connections": []map[string]any{
					{
						"id": "conn-1",
						"metadata": map[string]any{
							"network":         "tcp",
							"type":            "HTTP",
							"host":            "example.com",
							"destinationIP":   "93.184.216.34",
							"destinationPort": "443",
							"sourceIP":        "127.0.0.1",
							"sourcePort":      "51000",
							"processPath":     "C:\\app.exe",
						},
						"upload":      -10,
						"download":    5678,
						"start":       "2026-01-01T00:00:00Z",
						"chains":      []string{"Proxy", "HK-01"},
						"rule":        "DOMAIN-SUFFIX",
						"rulePayload": "example.com",
					},
				},
			})
		case http.MethodDelete:
			mu.Lock()
			closedAll = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/connections/", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		id := r.URL.Path[len("/connections/"):]
		if id == "missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		closedIDs = append(closedIDs, id)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/traffic", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		flusher, ok := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("\n{\"up\":420,\"down\":-3}\n{\"up\":999,\"down\":999}\n"))
		if ok {
			flusher.Flush()
		}
	})
	return mux, &mu, &closedIDs, &closedAll
}

func assertControllerRuntime(t *testing.T, c Controller, mu *sync.Mutex, closedIDs *[]string, closedAll *bool) {
	t.Helper()
	ctx := t.Context()

	snap, err := c.Connections(ctx)
	if err != nil {
		t.Fatalf("Connections: %v", err)
	}
	if snap.UploadTotal != 1234 || snap.DownloadTotal != 0 {
		t.Fatalf("totals = (%d, %d), want (1234, 0)", snap.UploadTotal, snap.DownloadTotal)
	}
	if len(snap.Connections) != 1 {
		t.Fatalf("connections len = %d, want 1", len(snap.Connections))
	}
	conn := snap.Connections[0]
	if conn.ID != "conn-1" || conn.Host != "example.com" || conn.Upload != 0 || conn.Download != 5678 || conn.Rule != "DOMAIN-SUFFIX" || len(conn.Chains) != 2 {
		t.Fatalf("unexpected connection: %+v", conn)
	}

	for _, badID := range []string{"", " ", ".", "..", "a/b", "a\\b", "bad\nid", "lead "} {
		if err := c.CloseConnection(ctx, badID); err == nil {
			t.Errorf("CloseConnection(%q) succeeded, want error", badID)
		}
	}
	if err := c.CloseConnection(ctx, "missing"); !errors.Is(err, session.ErrConnectionNotFound) {
		t.Fatalf("CloseConnection(missing) = %v, want ErrConnectionNotFound", err)
	}
	if err := c.CloseConnection(ctx, "conn-1"); err != nil {
		t.Fatalf("CloseConnection(conn-1): %v", err)
	}
	if err := c.CloseAllConnections(ctx); err != nil {
		t.Fatalf("CloseAllConnections: %v", err)
	}
	mu.Lock()
	gotIDs := append([]string(nil), (*closedIDs)...)
	gotAll := *closedAll
	mu.Unlock()
	if len(gotIDs) != 1 || gotIDs[0] != "conn-1" || !gotAll {
		t.Fatalf("closed = (%v, %v), want ([conn-1], true)", gotIDs, gotAll)
	}

	traffic, err := c.TrafficSample(ctx)
	if err != nil {
		t.Fatalf("TrafficSample: %v", err)
	}
	if traffic.Up != 420 || traffic.Down != 0 {
		t.Fatalf("traffic = (%d, %d), want (420, 0)", traffic.Up, traffic.Down)
	}
}

func TestControllerRuntimeTCPAndUnix(t *testing.T) {
	const secret = "test-secret"

	t.Run("tcp", func(t *testing.T) {
		mux, mu, closedIDs, closedAll := newMockMihomoMux(t, secret)
		srv := httptest.NewServer(mux)
		defer srv.Close()
		c := Controller{client: localHTTP, base: srv.URL, secret: secret}
		assertControllerRuntime(t, c, mu, closedIDs, closedAll)
	})

	t.Run("unix", func(t *testing.T) {
		dir, err := os.MkdirTemp("", "se")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		sock := filepath.Join(dir, "c.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Skipf("unix socket unavailable: %v", err)
		}
		mux, mu, closedIDs, closedAll := newMockMihomoMux(t, secret)
		srv := &http.Server{Handler: mux}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		c := UnixController(sock, secret)
		assertControllerRuntime(t, c, mu, closedIDs, closedAll)
	})
}

func TestControllerTrafficSampleIdleTimeoutReturnsZero(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()
	c := Controller{client: localHTTP, base: srv.URL, secret: "s"}
	start := time.Now()
	snap, err := c.TrafficSample(context.Background())
	if err != nil {
		t.Fatalf("TrafficSample idle timeout returned error: %v", err)
	}
	if snap.Up != 0 || snap.Down != 0 {
		t.Fatalf("expected 0/0 on idle timeout, got %+v", snap)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("TrafficSample took too long: %v", elapsed)
	}
}
