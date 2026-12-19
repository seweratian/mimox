//go:build !windows

package winsvc

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSocketTransport(t *testing.T) {
	// t.TempDir is too long for a socket path on macOS.
	dir, err := os.MkdirTemp("/tmp", "svc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "svc.sock")
	client := LineClient{Transport: PipeTransport{PipeName: path}}
	ctx := context.Background()

	if _, err := client.Call(ctx, Request{Cmd: "status"}); !errors.Is(err, ErrServiceNotInstalled) {
		t.Fatalf("no socket: %v", err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = bufio.NewReader(c).ReadBytes('\n')
		_, _ = c.Write([]byte(`{"ok":true,"version":"6"}` + "\n"))
	}()
	if resp, err := client.Call(ctx, Request{Cmd: "status"}); err != nil || resp.Version != "6" {
		t.Fatalf("%+v %v", resp, err)
	}
	// Killed: the file stays, nobody answers.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	if _, err := client.Call(ctx, Request{Cmd: "status"}); !errors.Is(err, ErrServiceNotInstalled) {
		t.Fatalf("dead socket: %v", err)
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := client.Call(ctx, Request{Cmd: "status"}); !errors.Is(err, ErrAccessDenied) {
			t.Fatalf("another user's socket: %v", err)
		}
	}
}
