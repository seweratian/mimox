package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/androidhost"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

// idleHost is a host with nothing running; it counts the releases asked of it.
type idleHost struct {
	mu    sync.Mutex
	stops int
}

func (*idleHost) Validate(context.Context, androidhost.StartRequest) error { return nil }
func (*idleHost) Start(context.Context, androidhost.StartRequest) error {
	return &androidhost.HostError{Code: "PermissionDenied", Message: "not granted in this test"}
}
func (h *idleHost) Stop(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stops++
	return nil
}
func (*idleHost) Observe(context.Context) (androidhost.HostState, error) {
	return androidhost.HostState{Grant: androidhost.GrantGranted, VPNInterface: session.ResourceOff,
		ForegroundService: session.ResourceOff, Core: session.ResourceOff}, nil
}

func TestControlPlaneServesThePrivateAPIAndRoutesSystemEvents(t *testing.T) {
	dir, err := os.MkdirTemp("", "ma") // short: the controller socket must fit sun_path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	host := &idleHost{}
	if err := notifyRevoked(); err == nil {
		t.Fatal("an event before start was accepted")
	}
	if err := startInstance(dir, host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopInstance() })
	if err := startInstance(dir, host); err == nil {
		t.Fatal("a second instance started")
	}

	client, err := localhost.Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	res, err := client.Do(t.Context(), http.MethodGet, "/v1/session/inspect", nil)
	if err != nil {
		t.Fatal(err)
	}
	var snap session.Snapshot
	err = json.NewDecoder(res.Body).Decode(&snap)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || snap.Status != session.Idle || !snap.Capabilities.SystemProxySupported {
		t.Fatalf("inspect = %d %+v, %v", res.StatusCode, snap, err)
	}

	if err := notifyRevoked(); err != nil {
		t.Fatal(err)
	}
	if err := notifyVpnState(androidhost.GrantGranted); err != nil {
		t.Fatal(err)
	}
	if err := notifyVpnState("maybe"); err == nil {
		t.Fatal("an unknown VPN state was accepted")
	}
	if err := stopInstance(); err != nil {
		t.Fatal(err)
	}
	if _, err := localhost.Connect(dir); err == nil {
		t.Fatal("the stopped control plane is still discoverable")
	}
	if err := stopInstance(); err != nil {
		t.Fatalf("repeated stop = %v", err)
	}
}
