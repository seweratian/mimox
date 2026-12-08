package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/capture"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

func TestDaemonReleasesProcessOwnershipOnShutdown(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	args := []string{"--data-dir", dir, "--listen", "127.0.0.1:0"}
	captureAdapter, err := capture.NewWithStore(dir, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runWithCapture(ctx, args, io.Discard, captureAdapter) }()
	startup, stopStartup := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopStartup()

	var client *localhost.Client
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for client == nil {
		select {
		case err := <-done:
			t.Fatalf("daemon stopped at startup: %v", err)
		case <-startup.Done():
			t.Fatal(startup.Err())
		case <-ticker.C:
			client, _ = localhost.Connect(dir)
		}
	}
	defer client.Close()
	hello, err := client.Do(startup, http.MethodGet, "/v1/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := hello.Body.Close(); err != nil {
		t.Error(err)
	}
	if hello.StatusCode != http.StatusOK {
		t.Fatalf("hello status %d", hello.StatusCode)
	}
	if err := run(startup, args, io.Discard); !errors.Is(err, localhost.ErrOwned) {
		t.Fatalf("second daemon should be excluded, got %v", err)
	}
	cancel()
	shutdown, stopShutdown := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopShutdown()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-shutdown.Done():
		t.Fatal(shutdown.Err())
	}
	if conn, err := localhost.Connect(dir); err == nil {
		conn.Close()
		t.Fatal("closed daemon still has a discovery file")
	}
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Error(err)
	}
}
