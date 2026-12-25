package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

type probeStub struct {
	groups []session.ProxyGroup
	delay  func(context.Context, string, string, string, time.Duration) (int, error)
}

func (p probeStub) ProxyGroups(_ context.Context, _ string) ([]session.ProxyGroup, error) {
	if p.groups != nil {
		return p.groups, nil
	}
	return []session.ProxyGroup{{Name: "Main", Type: "Selector", Current: "DIRECT", Options: []string{"DIRECT", "Fixture"}}}, nil
}
func (p probeStub) ProviderMembers(context.Context) (map[string][]string, error) { return nil, nil }
func (p probeStub) Delay(ctx context.Context, id, name, target string, max time.Duration) (int, error) {
	return p.delay(ctx, id, name, target, max)
}

func TestRuntimeRoutesValidateAndFenceDeployment(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	srv.runtime = probeStub{delay: func(context.Context, string, string, string, time.Duration) (int, error) {
		t.Error("probe called without an active deployment")
		return 0, errors.New("private 127.0.0.1:27659 secret")
	}}
	var reject Error
	call(t, srv, http.MethodGet, "/v1/session/proxies", nil, http.StatusConflict, &reject)
	if reject.Code != "SessionInactive" {
		t.Fatalf("unexpected idle error %s", reject.Code)
	}
	for _, invalid := range []DelayRequest{
		{Name: "Fixture", URL: "file:///local"},
		{Name: "Fixture", URL: "http://secret@example.invalid"},
		{Name: "Fixture", URL: "https://example.invalid/#fragment"},
		{Name: "Fixture", URL: "https://example.invalid", TimeoutMS: 15001},
		{Name: "..", URL: "https://example.invalid", TimeoutMS: 5000},
	} {
		call(t, srv, http.MethodPost, "/v1/session/delay", invalid, http.StatusBadRequest, &reject)
		if reject.Code != "InvalidRequest" {
			t.Fatalf("unexpected validation error %s", reject.Code)
		}
	}
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Fixture", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	request := session.Request{ClientID: "runtime-test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	ready := getTerminal(t, srv, request)
	if ready.Status != session.Succeeded || ready.Active == nil {
		t.Fatalf("test session did not start: %+v", ready)
	}
	groups := []session.ProxyGroup{{Name: "Auto", Type: "URLTest"}, {Name: "First", Type: "Selector"}, {Name: "GLOBAL", Type: "Selector"}, {Name: "Main", Type: "Selector"}}
	for _, tc := range []struct {
		bound any
		mode  string
		want  string
	}{{nil, "rule", "Main"}, {"First", "rule", "First"}, {"Auto", "rule", ""}, {"Gone", "direct", ""}, {"First", "global", "GLOBAL"}} {
		if err := store.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE profiles SET primary_group=? WHERE id=?`, tc.bound, int64(profile.ID))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		call(t, srv, http.MethodPut, "/v1/settings", map[string]string{"mode": tc.mode}, http.StatusOK, nil)
		srv.runtime = probeStub{groups: groups}
		var live struct{ Primary string }
		if call(t, srv, http.MethodGet, "/v1/session/proxies", nil, http.StatusOK, &live); live.Primary != tc.want {
			t.Errorf("bound to %v in %s mode: primary %q, want %q", tc.bound, tc.mode, live.Primary, tc.want)
		}
	}
	srv.runtime = probeStub{delay: func(_ context.Context, id, name, target string, max time.Duration) (int, error) {
		if id != ready.Active.ID || name != "Fixture" || target != "https://test.invalid/fixture" || max != 5*time.Second {
			t.Errorf("runtime request binding changed: %s %s %s %s", id, name, target, max)
		}
		return 0, errors.New("secret at http://127.0.0.1:27659")
	}}
	v := DelayRequest{Name: "Fixture", URL: "https://test.invalid/fixture"}
	body := call(t, srv, http.MethodPost, "/v1/session/delay", v, http.StatusBadGateway, &reject)
	if reject.Code != "RuntimeQueryFailed" || strings.Contains(string(body), "27659") || strings.Contains(string(body), "secret") {
		t.Fatalf("runtime error leaked native details: %s", body)
	}
	srv.runtime = probeStub{delay: func(ctx context.Context, _, _, _ string, _ time.Duration) (int, error) {
		_, err := srv.coordinator.Submit(ctx, session.Request{ClientID: "other", RequestID: "stop", Command: "stop", ExpectedGeneration: ready.Generation})
		if err != nil {
			t.Fatal(err)
		}
		return 12, nil
	}}
	call(t, srv, http.MethodPost, "/v1/session/delay", v, http.StatusConflict, &reject)
	if reject.Code != "RuntimeChanged" {
		t.Fatalf("stale measurement outcome: %+v", reject)
	}
}

type inspectorStub struct {
	probeStub
	conns     func(context.Context, string) (session.ConnectionsSnapshot, error)
	closeOne  func(context.Context, string, string) error
	closeAll  func(context.Context, string) error
	trafficFn func(context.Context, string) (session.TrafficSnapshot, error)
	memoryFn  func(context.Context, string) (session.MemorySnapshot, error)
}

func (s inspectorStub) Memory(ctx context.Context, id string) (session.MemorySnapshot, error) {
	return s.memoryFn(ctx, id)
}

func (s inspectorStub) Connections(ctx context.Context, id string) (session.ConnectionsSnapshot, error) {
	return s.conns(ctx, id)
}
func (s inspectorStub) CloseConnection(ctx context.Context, id, connID string) error {
	return s.closeOne(ctx, id, connID)
}
func (s inspectorStub) CloseAllConnections(ctx context.Context, id string) error {
	return s.closeAll(ctx, id)
}
func (s inspectorStub) Traffic(ctx context.Context, id string) (session.TrafficSnapshot, error) {
	return s.trafficFn(ctx, id)
}

func TestRuntimeConnectionsAndTrafficRoutes(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	var closedID string
	var closedAll bool
	srv.runtime = inspectorStub{
		conns: func(_ context.Context, id string) (session.ConnectionsSnapshot, error) {
			return session.ConnectionsSnapshot{
				DeploymentID:  id,
				UploadTotal:   100,
				DownloadTotal: 200,
				Connections: []session.ConnectionInfo{
					{ID: "c-1", Host: "example.com", Rule: "MATCH", Chains: []string{"Main"}, Upload: 10, Download: 20},
				},
			}, nil
		},
		closeOne: func(_ context.Context, _, connID string) error {
			if connID == "gone" {
				return session.ErrConnectionNotFound
			}
			closedID = connID
			return nil
		},
		closeAll: func(_ context.Context, _ string) error {
			closedAll = true
			return nil
		},
		trafficFn: func(_ context.Context, id string) (session.TrafficSnapshot, error) {
			return session.TrafficSnapshot{DeploymentID: id, Up: 1024, Down: 2048}, nil
		},
		memoryFn: func(_ context.Context, id string) (session.MemorySnapshot, error) {
			return session.MemorySnapshot{DeploymentID: id, InUse: 64 << 20}, nil
		},
	}

	var reject Error
	call(t, srv, http.MethodGet, "/v1/session/connections", nil, http.StatusConflict, &reject)
	if reject.Code != "SessionInactive" {
		t.Fatalf("idle connections: %+v", reject)
	}
	call(t, srv, http.MethodGet, "/v1/session/traffic", nil, http.StatusConflict, &reject)
	if reject.Code != "SessionInactive" {
		t.Fatalf("idle traffic: %+v", reject)
	}

	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Fixture", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	req := session.Request{ClientID: "rt", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", req, http.StatusAccepted, nil)
	ready := getTerminal(t, srv, req)
	if ready.Status != session.Succeeded || ready.Active == nil {
		t.Fatalf("session did not start: %+v", ready)
	}

	var conns session.ConnectionsSnapshot
	call(t, srv, http.MethodGet, "/v1/session/connections", nil, http.StatusOK, &conns)
	if conns.DeploymentID != ready.Active.ID || conns.UploadTotal != 100 || conns.DownloadTotal != 200 || len(conns.Connections) != 1 || conns.Connections[0].ID != "c-1" {
		t.Fatalf("unexpected connections snapshot: %+v", conns)
	}

	var traffic session.TrafficSnapshot
	call(t, srv, http.MethodGet, "/v1/session/traffic", nil, http.StatusOK, &traffic)
	if traffic.DeploymentID != ready.Active.ID || traffic.Up != 1024 || traffic.Down != 2048 {
		t.Fatalf("unexpected traffic snapshot: %+v", traffic)
	}

	var memory session.MemorySnapshot
	call(t, srv, http.MethodGet, "/v1/session/memory", nil, http.StatusOK, &memory)
	if memory.DeploymentID != ready.Active.ID || memory.InUse != 64<<20 {
		t.Fatalf("unexpected memory snapshot: %+v", memory)
	}

	// Reading the days counts what the session has transferred so far, once.
	for range 2 {
		var days struct {
			Today string       `json:"today"`
			Days  []dayTraffic `json:"days"`
		}
		call(t, srv, http.MethodGet, "/v1/traffic/days", nil, http.StatusOK, &days)
		if want := (dayTraffic{days.Today, 100, 200}); len(days.Days) != 1 || days.Days[0] != want {
			t.Fatalf("daily traffic = %+v, want %+v", days, want)
		}
	}

	for _, bad := range []string{"/v1/session/connections/", "/v1/session/connections/..", "/v1/session/connections/a%2Fb"} {
		call(t, srv, http.MethodDelete, bad, nil, http.StatusBadRequest, &reject)
		if reject.Code != "InvalidRequest" {
			t.Fatalf("bad delete %s -> %+v", bad, reject)
		}
	}
	call(t, srv, http.MethodDelete, "/v1/session/connections/gone", nil, http.StatusNotFound, &reject)
	if reject.Code != "ConnectionNotFound" {
		t.Fatalf("missing delete -> %+v", reject)
	}
	call(t, srv, http.MethodDelete, "/v1/session/connections/c-1", nil, http.StatusOK, nil)
	if closedID != "c-1" {
		t.Fatalf("closedID = %q, want c-1", closedID)
	}
	call(t, srv, http.MethodDelete, "/v1/session/connections", nil, http.StatusOK, nil)
	if !closedAll {
		t.Fatal("CloseAllConnections was not called")
	}

	// Verify hello advertises the new operations.
	var hello struct {
		Operations []string `json:"operations"`
	}
	call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &hello)
	ops := map[string]bool{}
	for _, op := range hello.Operations {
		ops[op] = true
	}
	for _, want := range []string{"session.connections", "session.closeConnection", "session.traffic", "session.memory", "traffic.days"} {
		if !ops[want] {
			t.Errorf("hello missing operation %q", want)
		}
	}
}

type idleProbe struct{ probeStub }

func (idleProbe) OfflineDelay(_ context.Context, r compiler.Result, name, url string, timeout int) (int, error) {
	if r.ProxySpec(name) == nil || timeout <= 0 || url == "" {
		return 0, errors.New("missing proxy")
	}
	return 37, nil
}

func TestIdlePreviewSelectionAndDelay(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	srv.runtime = idleProbe{}
	var profile Profile
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "Sample", Content: []byte(`proxies:
  - {name: HK, type: socks5, server: private.invalid, port: 1080}
  - {name: US, type: socks5, server: private.invalid, port: 1081}
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT, HK, US]}
rules: ["MATCH,Main"]
`)}, 201, &profile)
	var preview previewView
	request := ProfileRequest{ProfileID: profile.ID}
	body := call(t, srv, "POST", "/v1/compile/preview", request, 200, &preview)
	if strings.Contains(string(body), "private.invalid") || len(preview.Nodes) != 2 || len(preview.PolicyGroups) != 1 || preview.Primary != "Main" || preview.PolicyGroups[0].Current != "DIRECT" {
		t.Fatalf("invalid initial preview: primary=%q groups=%+v", preview.Primary, preview.PolicyGroups)
	}
	call(t, srv, "POST", "/v1/selections/set", map[string]any{"profileId": profile.ID, "group": "Main", "member": map[string]any{"node": preview.Nodes[1].ID}}, 200, nil)
	call(t, srv, "POST", "/v1/compile/preview", request, 200, &preview)
	if len(preview.PolicyGroups) != 1 || preview.PolicyGroups[0].Current != "US" {
		t.Fatal(preview.PolicyGroups)
	}
	var res struct {
		DelayMS int `json:"delayMs"`
	}
	call(t, srv, "POST", "/v1/session/delay", map[string]any{"profileId": profile.ID, "name": "US"}, 200, &res)
	if res.DelayMS != 37 {
		t.Fatal(res)
	}
	plan, err := srv.settings.Plan(t.Context(), store, int64(profile.ID))
	if err != nil || plan.Selections["Main"].Member != "US" {
		t.Fatal(err, plan.Selections)
	}
}
