package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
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
	go func() { done <- runWithAdapters(ctx, args, io.Discard, captureAdapter, nil) }()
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

// Windows cannot send SIGTERM to a console-less child: the desktop app asks
// over the API instead, and the daemon must exit cleanly the same way.
func TestShutdownRequestEndsTheDaemonLikeSIGTERM(t *testing.T) {
	dir := t.TempDir()
	args := []string{"--data-dir", dir, "--listen", "127.0.0.1:0"}
	captureAdapter, err := capture.NewWithStore(dir, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runWithAdapters(t.Context(), args, io.Discard, captureAdapter, nil) }()
	wait, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	var client *localhost.Client
	for client == nil {
		select {
		case err := <-done:
			t.Fatalf("daemon stopped at startup: %v", err)
		case <-wait.Done():
			t.Fatal(wait.Err())
		case <-time.After(10 * time.Millisecond):
			client, _ = localhost.Connect(dir)
		}
	}
	defer client.Close()

	hello, err := client.Do(wait, http.MethodGet, "/v1/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	var ops struct {
		Operations []string `json:"operations"`
	}
	err = json.NewDecoder(hello.Body).Decode(&ops)
	hello.Body.Close()
	if err != nil || !slices.Contains(ops.Operations, "daemon.shutdown") {
		t.Fatalf("hello operations = %v, %v", ops.Operations, err)
	}

	res, err := client.Do(wait, http.MethodPost, "/v1/daemon/shutdown", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("shutdown status %d", res.StatusCode)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon exit after a shutdown request = %v, want a clean exit", err)
		}
	case <-wait.Done():
		t.Fatal("daemon did not exit after a shutdown request")
	}
	if conn, err := localhost.Connect(dir); err == nil {
		conn.Close()
		t.Fatal("daemon left its discovery file behind")
	}
}
