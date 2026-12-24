package winsvc

import (
	"context"
	"testing"
	"time"
)

type stubClient func(context.Context, Request) (Response, error)

func (f stubClient) Call(ctx context.Context, req Request) (Response, error) {
	return f(ctx, req)
}

func TestAdapterConnectionsMapsSvcConns(t *testing.T) {
	start := time.Date(2026, 12, 14, 7, 30, 0, 0, time.UTC)
	a, err := NewWithClient(t.TempDir(), stubClient(func(_ context.Context, req Request) (Response, error) {
		if req.Cmd != "conns" {
			t.Fatalf("unexpected cmd %q", req.Cmd)
		}
		return Response{
			OK: true,
			Conns: []SvcConn{
				{
					Process: "chrome.exe",
					Path:    `C:\Program Files\Google\Chrome\Application\chrome.exe`,
					Host:    "example.com:443",
					Network: "TCP",
					Rule:    "PROCESS-NAME",
					Payload: "chrome.exe",
					Target:  "core",
					Up:      128,
					Down:    512,
					Start:   start,
				},
				{
					Process: "game.exe",
					Host:    "1.1.1.1:53",
					Network: "UDP",
					Rule:    "MATCH",
					Target:  "DIRECT",
					Up:      64,
					Down:    96,
					Start:   start,
				},
				{Process: "xray.exe", Host: "9.9.9.9:443", Network: "TCP", Rule: "ProcessName", Target: "DIRECT"},
			},
		}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	conns, err := a.Connections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 3 {
		t.Fatalf("got %d conns, want 3", len(conns))
	}
	if conns[0].ProcessPath != `C:\Program Files\Google\Chrome\Application\chrome.exe` || conns[0].Host != "example.com" || conns[0].DestinationPort != "443" || conns[0].Network != "tcp" {
		t.Fatalf("unexpected conn[0]: %+v", conns[0])
	}
	if conns[1].ProcessPath != "game.exe" || conns[1].DestinationIP != "1.1.1.1" || conns[1].Host != "" || conns[1].DestinationPort != "53" {
		t.Fatalf("unexpected conn[1]: %+v", conns[1])
	}
	// Only a program rule of the user makes a flow one of the process proxy.
	if !conns[0].ProcessProxy || conns[1].ProcessProxy || conns[2].ProcessProxy {
		t.Fatalf("flows of the process proxy: %+v", conns)
	}
}
