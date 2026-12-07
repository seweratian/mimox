package localhost

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExclusiveOwner(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if second, err := Acquire(dir); !errors.Is(err, ErrOwned) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("second owner error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
}

func TestPrivateDiscoveryConnects(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	listener, token, err := first.Listen("")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if len(token) < 40 {
			t.Fatal("missing TCP bearer token")
		}
	} else {
		info, err := os.Stat(listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatal("socket is not private")
		}
		if token != "" {
			t.Fatal("unexpected token for Unix socket")
		}
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })
	client, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	resp, err := client.Do(t.Context(), http.MethodGet, "/v1/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "daemon.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discovery remains after owner close: %v", err)
	}
}

func TestListenerRefusesNonLoopback(t *testing.T) {
	o, err := Acquire(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	for _, addr := range []string{"0.0.0.0:0", "[::]:0", "example.invalid:0"} {
		if listener, _, err := o.Listen(addr); err == nil {
			_ = listener.Close()
			t.Fatalf("accepted non-loopback endpoint %q", addr)
		}
	}
}
