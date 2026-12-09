//go:build windows

package winsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// stuckPipe creates a private named pipe whose server accepts a request and
// never answers, like a hung mimox-svc.
func stuckPipe(t *testing.T) string {
	t.Helper()
	var id [8]byte
	_, _ = rand.Read(id[:])
	name := `\\.\pipe\mimox-test-` + hex.EncodeToString(id[:])
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
	return name
}

func TestPipeCallReturnsWhenAStuckServiceTimesOut(t *testing.T) {
	client := LineClient{Transport: PipeTransport{PipeName: stuckPipe(t)}}
	before := runtime.NumGoroutine()
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		start := time.Now()
		_, err := client.Call(ctx, Request{Cmd: "status"})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Call = %v, want DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("Call returned after %v", elapsed)
		}
	}
	// The pipe has one instance: a leaked client handle would keep it busy
	// and the next dial would only end at its deadline with PIPE_BUSY.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("goroutines %d > %d after cancelled calls", n, before)
	}
}

func TestPipeCallCancelInterruptsAPendingRead(t *testing.T) {
	client := LineClient{Transport: PipeTransport{PipeName: stuckPipe(t)}}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	start := time.Now()
	if _, err := client.Call(ctx, Request{Cmd: "status"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call = %v, want Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancelled Call returned after %v", elapsed)
	}
}
