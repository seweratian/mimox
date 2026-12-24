package main

import (
	"context"
	"encoding/json"
	"errors"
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

func (*idleHost) SetMode(context.Context, string, string) error            { return nil }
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
	if err := notifyVpnState(androidhost.GrantRevoked, 1); err == nil {
		t.Fatal("an event before start was accepted")
	}
	if err := startInstance(dir, host, 4); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopInstance() })
	if err := startInstance(dir, host, 4); err == nil {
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
	if err != nil || res.StatusCode != http.StatusOK || snap.Status != session.Idle || !snap.Capabilities.CaptureSupported {
		t.Fatalf("inspect = %d %+v, %v", res.StatusCode, snap, err)
	}

	if err := notifyVpnState(androidhost.GrantRevoked, 3); !errors.Is(err, androidhost.ErrStaleEpoch) {
		t.Fatalf("a revocation older than the start epoch = %v", err)
	}
	if err := notifyVpnState(androidhost.GrantRevoked, 5); err != nil {
		t.Fatal(err)
	}
	if err := notifyVpnState(androidhost.GrantGranted, 6); err != nil {
		t.Fatal(err)
	}
	if err := notifyVpnState(androidhost.GrantRevoked, 5); !errors.Is(err, androidhost.ErrStaleEpoch) {
		t.Fatalf("a late revocation after a newer grant = %v", err)
	}
	if err := notifyVpnState("maybe", 7); err == nil {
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

type runningHost struct {
	mu    sync.Mutex
	state androidhost.HostState
	stops int
}

func newRunningHost() *runningHost {
	return &runningHost{
		state: androidhost.HostState{
			Grant:             androidhost.GrantGranted,
			VPNInterface:      session.ResourceOff,
			ForegroundService: session.ResourceOff,
			Core:              session.ResourceOff,
		},
	}
}

func (*runningHost) SetMode(context.Context, string, string) error            { return nil }
func (*runningHost) Validate(context.Context, androidhost.StartRequest) error { return nil }

func (h *runningHost) Start(_ context.Context, r androidhost.StartRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state = androidhost.HostState{
		Grant:             androidhost.GrantGranted,
		DeploymentID:      r.DeploymentID,
		VPNInterface:      session.ResourceOn,
		ForegroundService: session.ResourceOn,
		Core:              session.ResourceOn,
	}
	return nil
}

func (h *runningHost) Stop(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stops++
	h.state.DeploymentID = ""
	h.state.VPNInterface = session.ResourceOff
	h.state.ForegroundService = session.ResourceOff
	h.state.Core = session.ResourceOff
	return nil
}

func (h *runningHost) Observe(context.Context) (androidhost.HostState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state, nil
}

func TestRequestStopSettlesRunningSessionToIdleAndIsIdempotent(t *testing.T) {
	dir, err := os.MkdirTemp("", "ms")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	host := newRunningHost()
	if err := startInstance(dir, host, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopInstance() })

	// Idempotent when already Idle.
	if err := requestStop(); err != nil {
		t.Fatalf("idle requestStop = %v", err)
	}

	client, err := localhost.Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Import a minimal profile and start a session.
	res, err := client.Do(t.Context(), http.MethodPost, "/v1/profiles/import", map[string]any{
		"name":    "p",
		"content": []byte("proxies:\n  - {name: p1, type: socks5, server: 192.0.2.1, port: 1080}\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var imported struct {
		ID session.Counter `json:"id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&imported)
	res.Body.Close()

	// Submit start (systemProxy: true) and wait until Active or Degraded (fake host has no Unix controller socket, so start activates host & then observes).
	res, err = client.Do(t.Context(), http.MethodGet, "/v1/session/inspect", nil)
	if err != nil {
		t.Fatal(err)
	}
	var snap session.Snapshot
	_ = json.NewDecoder(res.Body).Decode(&snap)
	res.Body.Close()

	on := true
	res, err = client.Do(t.Context(), http.MethodPost, "/v1/session/submit", session.Request{
		ClientID: "c", RequestID: "start-1", CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation,
		Command: "start", Payload: session.Payload{ProfileID: imported.ID, Capture: &on},
	})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// requestStop must settle the session cleanly to Idle without error.
	if err := requestStop(); err != nil {
		t.Fatalf("active requestStop = %v", err)
	}
	res, err = client.Do(t.Context(), http.MethodGet, "/v1/session/inspect", nil)
	if err != nil {
		t.Fatal(err)
	}
	var after session.Snapshot
	_ = json.NewDecoder(res.Body).Decode(&after)
	res.Body.Close()
	if after.Status != session.Idle || after.Active != nil {
		t.Fatalf("after requestStop = %+v, want Idle", after)
	}
	// Second call while Idle stays idempotent.
	if err := requestStop(); err != nil {
		t.Fatalf("second requestStop = %v", err)
	}
}
