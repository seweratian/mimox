package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

type fakeExitRuntime struct {
	calls   int
	country string
	exitIP  string
	colo    string
}

func (f *fakeExitRuntime) ProxyGroups(context.Context, string) ([]session.ProxyGroup, error) {
	return nil, nil
}

func (f *fakeExitRuntime) Delay(context.Context, string, string, string, time.Duration) (int, error) {
	return 10, nil
}

func (f *fakeExitRuntime) ProbeExit(_ context.Context, _ compiler.Result, _ string, _ int) (string, string, string, error) {
	f.calls++
	return f.country, f.exitIP, f.colo, nil
}

func TestNodeExitLocationProbeCacheAndInvalidation(t *testing.T) {
	srv, store := testAPI(t)
	rt := &fakeExitRuntime{country: "JP", exitIP: "203.0.113.42"}
	srv.runtime = rt

	const fixture = "proxies:\n  - name: relay-1\n    type: ss\n    server: 198.51.100.10\n    port: 8388\n    cipher: aes-128-gcm\n    password: secret\nproxy-groups:\n  - name: Proxy\n    type: select\n    proxies: [relay-1]\nrules:\n  - MATCH,Proxy\n"
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "p", Content: []byte(fixture)}, 201, nil)

	var first struct {
		NodeID  ID     `json:"nodeId"`
		Country string `json:"country"`
		ExitIP  string `json:"exitIp"`
		Source  string `json:"source"`
		Cached  bool   `json:"cached"`
	}
	call(t, srv, "POST", "/v1/nodes/location", map[string]any{
		"nodeId":    "1",
		"mode":      "exit",
		"profileId": "1",
		"proxyName": "relay-1",
	}, 200, &first)
	if first.Country != "JP" || first.ExitIP != "203.0.113.42" || first.Source != "exit" || first.Cached || rt.calls != 1 {
		t.Fatalf("unexpected first exit probe: %+v calls=%d", first, rt.calls)
	}

	// Second call without refresh hits the persistent cache.
	first = struct {
		NodeID  ID     `json:"nodeId"`
		Country string `json:"country"`
		ExitIP  string `json:"exitIp"`
		Source  string `json:"source"`
		Cached  bool   `json:"cached"`
	}{}
	call(t, srv, "POST", "/v1/nodes/location", map[string]any{
		"nodeId":    "1",
		"mode":      "exit",
		"profileId": "1",
		"proxyName": "relay-1",
	}, 200, &first)
	if !first.Cached || first.Country != "JP" || rt.calls != 1 {
		t.Fatalf("expected cached exit probe, got %+v calls=%d", first, rt.calls)
	}

	// Refresh=true forces a fresh exit probe and updates persisted cache.
	rt.country = "DE"
	rt.exitIP = "203.0.113.99"
	rt.colo = "FRA"
	call(t, srv, "POST", "/v1/nodes/location", map[string]any{
		"nodeId":    "1",
		"mode":      "exit",
		"profileId": "1",
		"proxyName": "relay-1",
		"refresh":   true,
	}, 200, &first)
	if first.Cached || first.Country != "DE" || first.ExitIP != "203.0.113.99" || rt.calls != 2 {
		t.Fatalf("expected refreshed exit probe, got %+v calls=%d", first, rt.calls)
	}

	// A freshly created Server sharing the same store loads the persisted cache via GET.
	restarted := New(store, srv.coordinator, srv.settings, "", rt)
	var listed struct {
		Locations map[string]struct {
			Country string `json:"country"`
			ExitIP  string `json:"exitIp"`
			Colo    string `json:"colo"`
			Source  string `json:"source"`
		} `json:"locations"`
	}
	call(t, restarted, http.MethodGet, "/v1/nodes/location", nil, 200, &listed)
	got, ok := listed.Locations["1"]
	if !ok || got.Country != "DE" || got.ExitIP != "203.0.113.99" || got.Colo != "FRA" || got.Source != "exit" {
		t.Fatalf("restarted cache mismatch: %+v", listed.Locations)
	}

	// Offline geoip never downgrades a verified exit entry for the same endpoint.
	restarted.putCachedNodeLocation(1, cachedNodeLocation{
		Country:  "CN",
		Source:   "geoip",
		Endpoint: "198.51.100.10:8388",
	})
	cached, ok := restarted.getCachedNodeLocation(1, "198.51.100.10:8388")
	if !ok || cached.Source != "exit" || cached.Country != "DE" {
		t.Fatalf("geoip downgraded verified exit cache: %+v", cached)
	}

	// Changing endpoint invalidates stale cached entry.
	if _, ok := restarted.getCachedNodeLocation(1, "198.51.100.20:8388"); ok {
		t.Fatal("stale cache matched changed endpoint")
	}

	// Invalid mode rejected.
	call(t, srv, "POST", "/v1/nodes/location", json.RawMessage(`{"nodeId":"1","mode":"bogus"}`), 400, nil)
	_ = session.Active
}
