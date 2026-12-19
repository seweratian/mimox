package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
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
	city    string
	lat     float64
	lon     float64
	probed  string
	err     error
}

func (f *fakeExitRuntime) ProxyGroups(context.Context, string) ([]session.ProxyGroup, error) {
	return nil, nil
}

func (f *fakeExitRuntime) Delay(context.Context, string, string, string, time.Duration) (int, error) {
	return 10, nil
}

func (f *fakeExitRuntime) ProbeExit(_ context.Context, _ compiler.Result, name string, _ int) (session.ExitLocation, error) {
	f.calls++
	f.probed = name
	return session.ExitLocation{Country: f.country, IP: f.exitIP, Colo: f.colo, City: f.city, Lat: f.lat, Lon: f.lon}, f.err
}

// A city comes with coordinates on the map or not at all.
func TestExitCityNeedsCoordinates(t *testing.T) {
	srv, _ := testAPI(t)
	node := ownNode(t, srv, "Edge", true)
	for _, tc := range []struct {
		city     string
		lat, lon float64
		want     bool
	}{
		{"São Paulo", -23.5475, -46.6361, true},
		{"Nowhere", 0, 0, false},
		{"Off the map", 91, 10, false},
		{"", 35.6, 139.6, false},
		{strings.Repeat("x", 65), 35.6, 139.6, false},
	} {
		srv.runtime = &fakeExitRuntime{country: "BR", exitIP: "203.0.113.7", city: tc.city, lat: tc.lat, lon: tc.lon}
		var got map[string]any
		call(t, srv, "POST", "/v1/nodes/location", map[string]any{"nodeId": node.NodeID, "mode": "exit", "profileId": node.LibraryID, "refresh": true}, 200, &got)
		if tc.want != (got["city"] == tc.city && got["lat"] == tc.lat && got["lon"] == tc.lon) || !tc.want && (got["city"] != nil || got["lat"] != nil) {
			t.Errorf("%q: %v", tc.city, got)
		}
	}
}

// The user's place outlives an edit of the node and goes with the backup.
func TestNodePlaceByHand(t *testing.T) {
	srv, _ := testAPI(t)
	node := ownNode(t, srv, "Edge", true)
	places := func(s *Server) string {
		t.Helper()
		var view struct {
			NodePlaces map[string]nodePlace `json:"nodePlaces"`
		}
		call(t, s, "GET", "/v1/settings", nil, 200, &view)
		p := view.NodePlaces[idText(node.NodeID)]
		return p.Country + "/" + p.City
	}
	set := func(place any, code int) {
		t.Helper()
		call(t, srv, "POST", "/v1/nodes/place", map[string]any{"nodeId": node.NodeID, "place": place}, code, nil)
	}
	set(map[string]any{"country": "US"}, 200)
	set(map[string]any{"country": "JP", "city": "大阪", "lat": 34.69, "lon": 135.5}, 200)
	set(map[string]any{"country": "JP", "city": "大阪"}, 400)
	set(map[string]any{"country": "JP", "lat": 34.69, "lon": 135.5}, 400)
	set(map[string]any{"country": "Japan"}, 400)
	call(t, srv, "POST", "/v1/nodes/place", map[string]any{"nodeId": "999", "place": nil}, 404, nil)
	call(t, srv, "POST", "/v1/nodes/update", map[string]any{"nodeId": node.NodeID, "userPatch": map[string]any{"port": 8443}}, 200, nil)
	if got := places(srv); got != "JP/大阪" {
		t.Fatal(got)
	}
	known := func(country, city string) {
		t.Helper()
		var preview previewView
		call(t, srv, "POST", "/v1/compile/preview", ProfileRequest{ProfileID: node.LibraryID}, 200, &preview)
		if len(preview.Nodes) != 1 || preview.Nodes[0].Country != country || preview.Nodes[0].City != city || (preview.Nodes[0].Lat != nil) != (city != "") || (preview.Nodes[0].Lon != nil) != (city != "") {
			t.Fatalf("%+v, want %q %q", preview.Nodes, country, city)
		}
	}
	srv.runtime = &fakeExitRuntime{country: "KR", exitIP: "203.0.113.7", city: "Seoul", lat: 37.57, lon: 126.98}
	call(t, srv, "POST", "/v1/nodes/location", map[string]any{"nodeId": node.NodeID, "mode": "exit", "profileId": node.LibraryID}, 200, nil)
	known("JP", "大阪") // the user's word counts more than the probe
	exported, err := srv.settings.snapshot().export()
	if err != nil {
		t.Fatal(err)
	}
	if _, flat := exported["ui.nodePlaces"].(string); !flat {
		t.Fatalf("the archive holds flat values only: %T", exported["ui.nodePlaces"])
	}
	restored, err := decodePreferences(exported)
	if err != nil || restored.managed.NodePlaces[node.NodeID].City != "大阪" {
		t.Fatal(restored.managed.NodePlaces, err)
	}
	// 0 is a latitude and a longitude like any other.
	set(map[string]any{"country": "EC", "city": "Quito", "lat": 0, "lon": -78.5}, 200)
	known("EC", "Quito")
	set(map[string]any{"country": "GH", "city": "Tema", "lat": 5.67, "lon": 0}, 200)
	known("GH", "Tema")
	set(nil, 200)
	if got := places(srv); got != "/" {
		t.Fatal(got)
	}
	known("KR", "Seoul")
	call(t, srv, "POST", "/v1/nodes/update", map[string]any{"nodeId": node.NodeID, "userPatch": map[string]any{"port": 9443}}, 200, nil)
	known("", "") // another server: the probe says nothing about it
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
	entry.CheckedAt = time.Now().Add(-locationStaleAfter - time.Minute).UnixMilli()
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

// Two Xray-only nodes at the same server and account can still exit in two
// places: the path decides behind a CDN.
func TestNodeSpecKeyCoversTheXrayTransport(t *testing.T) {
	node := func(path string) catalog.Node {
		return catalog.Node{XrayOutbound: catalog.Config{
			"protocol":       "vless",
			"settings":       catalog.Config{"address": "cdn.example.org", "port": 443, "id": "u"},
			"streamSettings": catalog.Config{"network": "xhttp", "xhttpSettings": catalog.Config{"path": path}},
		}}
	}
	if a, b := nodeSpecKey(node("/jp")), nodeSpecKey(node("/us")); a == "" || a == b {
		t.Fatalf("keys %q and %q", a, b)
	}
}

func TestLocationsAgeAndMakeRoom(t *testing.T) {
	srv, _ := testAPI(t)
	old := time.Now().Add(-locationStaleAfter - time.Minute).UnixMilli()
	if !(cachedNodeLocation{Source: "geoip", CheckedAt: old}).stale() {
		t.Fatal("an old geoip result is not stale")
	}
	srv.nodeLocs.loaded = true
	srv.nodeLocs.entries = map[string]cachedNodeLocation{}
	for i := range maxNodeLocationEntries {
		srv.nodeLocs.entries[strconv.Itoa(i+1)] = cachedNodeLocation{Country: "JP", Source: "exit", CheckedAt: old + int64(i)}
	}
	srv.putCachedNodeLocation(maxNodeLocationEntries+1, cachedNodeLocation{Country: "DE", Source: "exit", Spec: "s"})
	if _, ok := srv.getCachedNodeLocation(maxNodeLocationEntries+1, "s"); !ok {
		t.Fatal("a full cache refused a new result")
	}
	if _, kept := srv.nodeLocs.entries["1"]; kept || len(srv.nodeLocs.entries) != maxNodeLocationEntries {
		t.Fatalf("the oldest result stayed, %d entries", len(srv.nodeLocs.entries))
	}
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
