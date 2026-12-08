package stockengine

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestUnixControllerAuthenticatesAndReadsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Unix controller serves the Android host; Linux CI runs this")
	}
	dir, err := os.MkdirTemp("", "uc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	now := "a"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /proxies", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"proxies": map[string]any{
			"Main": map[string]any{"type": "Selector", "now": now, "all": []string{"a", "b"}},
			"a":    map[string]any{"type": "Socks5"},
		}})
	})
	mux.HandleFunc("PUT /proxies/Main", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		now = body.Name
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /proxies/missing/delay", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	go server.Serve(l)
	defer server.Close()

	var status controllerStatusError
	if _, err := UnixController(socket, "wrong").Selections(t.Context()); !errors.As(err, &status) || status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request = %v", err)
	}
	c := UnixController(socket, "s3cret")
	if err := c.Select(t.Context(), "Main", "b"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Selections(t.Context()); err != nil || got["Main"] != "b" {
		t.Fatalf("selections = %v, %v", got, err)
	}
	if groups, err := c.ProxyGroups(t.Context()); err != nil || len(groups) != 1 || groups[0].Current != "b" {
		t.Fatalf("groups = %+v, %v", groups, err)
	}
	if _, err := c.Delay(t.Context(), "missing", "http://example.test", time.Second); !errors.Is(err, session.ErrProxyNotFound) {
		t.Fatalf("delay = %v", err)
	}
}
