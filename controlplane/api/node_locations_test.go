package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

type fakeExitRuntime struct {
	calls   int
	country string
	exitIP  string
	colo    string
	probed  string
}

func (f *fakeExitRuntime) ProxyGroups(context.Context, string) ([]session.ProxyGroup, error) {
	return nil, nil
}

func (f *fakeExitRuntime) Delay(context.Context, string, string, string, time.Duration) (int, error) {
	return 10, nil
}

func (f *fakeExitRuntime) ProbeExit(_ context.Context, _ compiler.Result, name string, _ int) (string, string, string, error) {
	f.calls++
	f.probed = name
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
	node, err := store.Node(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	spec := nodeSpecKey(node.Node)
	restarted.putCachedNodeLocation(1, cachedNodeLocation{Country: "CN", Source: "geoip", Spec: spec})
	cached, ok := restarted.getCachedNodeLocation(1, spec)
	if !ok || cached.Source != "exit" || cached.Country != "DE" {
		t.Fatalf("geoip downgraded verified exit cache: %+v", cached)
	}

	// An old result keeps being listed, as stale; a probe runs again.
	entry := restarted.nodeLocs.entries["1"]
	entry.CheckedAt = time.Now().Add(-exitStaleAfter - time.Minute).UnixMilli()
	restarted.nodeLocs.entries["1"] = entry
	var aged struct {
		Locations map[string]struct {
			Country string `json:"country"`
			Stale   bool   `json:"stale"`
		} `json:"locations"`
	}
	call(t, restarted, http.MethodGet, "/v1/nodes/location", nil, 200, &aged)
	if got := aged.Locations["1"]; got.Country != "DE" || !got.Stale {
		t.Fatalf("aged result = %+v", aged.Locations)
	}
	exit := map[string]any{"nodeId": "1", "mode": "exit", "profileId": "1", "proxyName": "relay-1"}
	call(t, restarted, "POST", "/v1/nodes/location", exit, 200, &first)
	if first.Cached || rt.calls != 3 {
		t.Fatalf("a stale result answered the probe: %+v calls=%d", first, rt.calls)
	}

	// Another account at the same server and port is another exit; a remark
	// is not.
	n, remark := node.Node, "office"
	n.Remark = &remark
	if nodeSpecKey(n) != spec {
		t.Fatal("a remark changed the spec key")
	}
	n.UserPatch = catalog.Config{"password": "other"}
	if _, ok := restarted.getCachedNodeLocation(1, nodeSpecKey(n)); ok {
		t.Fatal("the result of another account was served")
	}

	// Invalid mode rejected.
	call(t, srv, "POST", "/v1/nodes/location", json.RawMessage(`{"nodeId":"1","mode":"bogus"}`), 400, nil)
	_ = session.Active
}

// A client with an old node list can pair a node's ID with a name that is
// another node's by now: the ID decides which node is probed.
func TestExitProbeFollowsTheNodeIDNotTheName(t *testing.T) {
	srv, store := testAPI(t)
	rt := &fakeExitRuntime{country: "JP", exitIP: "203.0.113.42"}
	srv.runtime = rt
	const fixture = "proxies:\n  - {name: A, type: ss, server: 198.51.100.10, port: 8388, cipher: aes-128-gcm, password: x}\n  - {name: B, type: ss, server: 198.51.100.11, port: 8388, cipher: aes-128-gcm, password: x}\nproxy-groups:\n  - {name: Proxy, type: select, proxies: [A, B]}\nrules:\n  - MATCH,Proxy\n"
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "p", Content: []byte(fixture)}, 201, nil)
	for _, id := range []int64{1, 2} {
		node, err := store.Node(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		other := map[string]string{"A": "B", "B": "A"}[node.UpstreamName]
		call(t, srv, "POST", "/v1/nodes/location", map[string]any{"nodeId": ID(id), "mode": "exit", "profileId": "1", "proxyName": other}, 200, nil)
		if rt.probed != node.UpstreamName {
			t.Fatalf("node %d (%s) probed %q", id, node.UpstreamName, rt.probed)
		}
	}
}

func TestExitProbeOfOwnNodeOutsideLibraryRunsItAlone(t *testing.T) {
	srv, _ := testAPI(t)
	rt := &fakeExitRuntime{country: "SG", exitIP: "203.0.113.5"}
	srv.runtime = rt
	var imported struct {
		LibraryID ID   `json:"libraryId"`
		NodeIDs   []ID `json:"nodeIds"`
	}
	// 仅导入: the node is in no compiled profile.
	call(t, srv, http.MethodPost, "/v1/library/import", map[string]any{"content": "ss://aes-128-gcm:synthetic@own.invalid:8388#Own"}, http.StatusOK, &imported)
	var got struct {
		Country string `json:"country"`
	}
	call(t, srv, http.MethodPost, "/v1/nodes/location", map[string]any{
		"nodeId": imported.NodeIDs[0], "mode": "exit", "profileId": imported.LibraryID,
	}, http.StatusOK, &got)
	if got.Country != "SG" || rt.probed != "Own" {
		t.Fatalf("own node probed alone: %+v probed=%q", got, rt.probed)
	}
	// It stays outside the library.
	if d := detailOf(t, srv, imported.LibraryID); len(d.Nodes) != 0 || d.OwnNodes[0].InLibrary {
		t.Fatalf("probing must not change the library: %+v", d)
	}
}
