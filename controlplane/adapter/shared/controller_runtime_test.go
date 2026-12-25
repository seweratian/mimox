package shared

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
							"inboundName":     "mimox-lan-mixed",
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
	mux.HandleFunc("/memory", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_, _ = w.Write([]byte("{\"inuse\":0,\"oslimit\":0}\n{\"inuse\":4096,\"oslimit\":0}\n"))
	})
	mode := "rule"
	mux.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPatch:
			var body struct {
				Mode string `json:"mode"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			// "direct" simulates a core that accepted the request but kept its mode.
			if body.Mode != "direct" {
				mode = body.Mode
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": strings.ToUpper(mode[:1]) + mode[1:]})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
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
	if conn.ID != "conn-1" || conn.Host != "example.com" || !conn.LAN || conn.Upload != 0 || conn.Download != 5678 || conn.Rule != "DOMAIN-SUFFIX" || len(conn.Chains) != 2 {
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

	if err := c.SetMode(ctx, "global"); err != nil {
		t.Fatalf("SetMode(global): %v", err)
	}
	for _, bad := range []string{"", "Global", "script", "rule "} {
		if err := c.SetMode(ctx, bad); err == nil {
			t.Errorf("SetMode(%q) succeeded, want error", bad)
		}
	}
	if err := c.SetMode(ctx, "direct"); err == nil {
		t.Fatal("SetMode accepted a mode the core did not read back")
	}
	if err := (Controller{client: localHTTP, base: c.base, secret: "wrong"}).SetMode(ctx, "rule"); err == nil && c.base != "http://mihomo" {
		t.Fatal("SetMode succeeded with a wrong secret")
	}

	traffic, err := c.TrafficSample(ctx)
	if err != nil {
		t.Fatalf("TrafficSample: %v", err)
	}
	if traffic.Up != 420 || traffic.Down != 0 {
		t.Fatalf("traffic = (%d, %d), want (420, 0)", traffic.Up, traffic.Down)
	}

	if inUse, err := c.Memory(ctx); err != nil || inUse != 4096 {
		t.Fatalf("Memory = %d, %v; want the second frame, 4096", inUse, err)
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
