package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/capture"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

type e2eCaptureStore struct {
	mu     sync.Mutex
	values capture.Snapshot
}

func newE2ECaptureStore() *e2eCaptureStore {
	return &e2eCaptureStore{values: capture.Snapshot{
		"ProxyEnable":   capture.DWORD(0),
		"ProxyServer":   {},
		"ProxyOverride": capture.SZ("initial-bypass"),
		"AutoConfigURL": capture.SZ("https://pac.example/config.pac"),
	}}
}
func (s *e2eCaptureStore) Read(context.Context) (capture.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(capture.Snapshot, len(s.values))
	for k, v := range s.values {
		v.Data = append([]byte(nil), v.Data...)
		out[k] = v
	}
	return out, nil
}
func (s *e2eCaptureStore) Write(_ context.Context, key string, value capture.Value) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value.Data = append([]byte(nil), value.Data...)
	s.values[key] = value
	return nil
}
func (s *e2eCaptureStore) Notify(context.Context) {}
func (s *e2eCaptureStore) set(key string, value capture.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value.Data = append([]byte(nil), value.Data...)
	s.values[key] = value
}
func (s *e2eCaptureStore) snapshot() capture.Snapshot {
	out, _ := s.Read(context.Background())
	return out
}

func TestSystemProxyCaptureE2E(t *testing.T) {
	mihomo, xray := os.Getenv("MIMOX_MIHOMO_BIN"), os.Getenv("MIMOX_XRAY_BIN")
	if mihomo == "" {
		if os.Getenv("MIMOX_REQUIRE_STOCK") != "" {
			t.Fatal("stock capture E2E requires MIMOX_MIHOMO_BIN")
		}
		t.Skip("set MIMOX_MIHOMO_BIN to run stock system-proxy capture acceptance")
	}
	if _, err := os.Stat(mihomo); err != nil {
		t.Fatalf("stock mihomo binary: %v", err)
	}
	root := t.TempDir()
	store := newE2ECaptureStore()
	original := store.snapshot()
	captureAdapter, err := capture.NewWithStore(root, store, capture.WindowsSchema)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	daemonCtx, interrupt := context.WithCancel(ctx)
	terminated := make(chan error, 1)
	go func() {
		terminated <- runWithAdapters(daemonCtx, []string{"--data-dir", root, "--mihomo-bin", mihomo, "--xray-bin", xray}, ioDiscard{}, captureAdapter, nil)
	}()
	finished := false
	defer func() {
		if !finished {
			interrupt()
			select {
			case err := <-terminated:
				if err != nil {
					t.Errorf("daemon shutdown: %v", err)
				}
			case <-time.After(30 * time.Second):
				t.Error("daemon failed to exit")
			}
		}
	}()
	client := connectStock(t, ctx, root)
	defer client.Close()
	call := func(method, path string, payload any, status int, out any) []byte {
		t.Helper()
		body := stockRequest(t, ctx, client, method, path, payload, status)
		if out != nil {
			if err := json.Unmarshal(body, out); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
		return body
	}
	inspect := func() session.Snapshot {
		t.Helper()
		var snap session.Snapshot
		call("GET", "/v1/session/inspect", nil, 200, &snap)
		return snap
	}
	seq := 0
	submit := func(command string, payload session.Payload) session.Receipt {
		t.Helper()
		snapshot := inspect()
		seq++
		request := session.Request{ClientID: "sysproxy-e2e", RequestID: strconv.Itoa(seq), CatalogEpoch: snapshot.CatalogEpoch,
			ExpectedGeneration: snapshot.Generation, Command: command, Payload: payload}
		var receipt session.Receipt
		call("POST", "/v1/session/submit", request, 202, &receipt)
		for receipt.Status == session.Accepted {
			waitTick(t, ctx)
			var current session.Receipt
			call("POST", "/v1/session/result", wire.ResultRequest{ClientID: request.ClientID, RequestID: request.RequestID, CatalogEpoch: request.CatalogEpoch}, 200, &current)
			receipt = current
		}
		return receipt
	}

	const source = `proxies:
  - {name: Fixture, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - {name: Main, type: select, proxies: [Fixture, DIRECT]}
rules: ["MATCH,Main"]
dns: {enable: false}
`
	var profile api.Profile
	call("POST", "/v1/profiles/import", api.ImportRequest{Name: "System proxy fixture", Content: []byte(source)}, 201, &profile)
	// Automatic-port mode: explicitly opt into mixedPort=0 (production default is fixed 7890).
	call("PUT", "/v1/settings", map[string]any{"mixedPort": 0}, 200, nil)
	enabled := true
	started := submit("start", session.Payload{ProfileID: profile.ID, Capture: &enabled})
	if started.Status != session.Succeeded || started.Active == nil || started.Resources.Capture.Owner != session.OwnerMimoX {
		t.Fatalf("system proxy start did not become active: %+v", started)
	}
	firstPort := started.Active.MixedPort
	if got := store.snapshot()["ProxyServer"]; !got.Equal(capture.SZ(fmt.Sprintf("127.0.0.1:%d", firstPort))) {
		t.Fatalf("registry target after start = %+v", got)
	}
	if snapshot := inspect(); snapshot.Status != session.Active || snapshot.Resources.Capture.Owner != session.OwnerMimoX {
		t.Fatalf("inspect after system proxy start: %+v", snapshot)
	}

	// In automatic mode the old deployment still holds its port during preparation.
	switched := submit("switch", session.Payload{ProfileID: profile.ID})
	if switched.Status != session.Succeeded || switched.Active == nil || switched.Active.MixedPort == firstPort {
		t.Fatalf("switch did not move the mixed port: %+v", switched)
	}
	secondPort := switched.Active.MixedPort
	if switched.Resources.Capture.Target != fmt.Sprintf("127.0.0.1:%d", secondPort) {
		t.Fatalf("switch did not retarget system proxy: %+v", switched)
	}
	if got := store.snapshot()["ProxyServer"]; !got.Equal(capture.SZ(fmt.Sprintf("127.0.0.1:%d", secondPort))) {
		t.Fatalf("registry target after switch = %+v", got)
	}

	store.set("ProxyOverride", capture.SZ("external-app-bypass"))
	before := store.snapshot()
	degraded := inspect()
	if degraded.Status != session.Degraded || degraded.Active == nil || degraded.Resources.Core.Observed != session.ResourceOn ||
		degraded.Resources.Capture.Owner != session.OwnerMixed {
		t.Fatalf("external edit did not degrade only the capture resource: %+v", degraded)
	}
	if !store.snapshot()["ProxyOverride"].Equal(capture.SZ("external-app-bypass")) {
		t.Fatal("inspect overwrote external ProxyOverride")
	}
	stopped := submit("stop", session.Payload{})
	afterStop := inspect()
	if stopped.Status != session.Failed || afterStop.Status != session.Degraded || afterStop.Active != nil ||
		afterStop.Resources.Capture.Owner != session.OwnerMixed || afterStop.Resources.Core.Observed != session.ResourceOff {
		t.Fatalf("stop hid unresolved mixed ownership: receipt=%+v snapshot=%+v", stopped, afterStop)
	}
	if !store.snapshot()["ProxyOverride"].Equal(before["ProxyOverride"]) {
		t.Fatal("stop overwrote external ProxyOverride")
	}
	repaired := submit("repairSystemProxy", session.Payload{Action: "restoreOriginal"})
	afterRepair := inspect()
	if repaired.Status != session.Succeeded || afterRepair.Status != session.Idle || afterRepair.Active != nil {
		t.Fatalf("explicit restore did not return to Idle: receipt=%+v snapshot=%+v", repaired, afterRepair)
	}
	if !snapshotsEqualE2E(store.snapshot(), original) {
		t.Fatalf("restoreOriginal did not restore the initial registry bytes: %+v", store.snapshot())
	}

	// Fixed-port mode: switching must keep the configured fixed mixedPort and
	// preserve system proxy targeting on the same port.
	fixedPort := pickFreeLoopbackPort(t)
	call("PUT", "/v1/settings", map[string]any{"mixedPort": fixedPort}, 200, nil)
	started = submit("start", session.Payload{ProfileID: profile.ID, Capture: &enabled})
	if started.Status != session.Succeeded || started.Active == nil || started.Active.MixedPort != fixedPort {
		t.Fatalf("fixed-port system proxy start failed (want port %d): %+v", fixedPort, started)
	}
	if got := store.snapshot()["ProxyServer"]; !got.Equal(capture.SZ(fmt.Sprintf("127.0.0.1:%d", fixedPort))) {
		t.Fatalf("registry target after fixed-port start = %+v", got)
	}
	fixedSwitched := submit("switch", session.Payload{ProfileID: profile.ID})
	if fixedSwitched.Status != session.Succeeded || fixedSwitched.Active == nil || fixedSwitched.Active.MixedPort != fixedPort {
		t.Fatalf("fixed-port switch did not preserve mixed port %d: %+v", fixedPort, fixedSwitched)
	}
	if fixedSwitched.Resources.Capture.Target != fmt.Sprintf("127.0.0.1:%d", fixedPort) {
		t.Fatalf("fixed-port switch did not keep system proxy target: %+v", fixedSwitched)
	}
	if got := store.snapshot()["ProxyServer"]; !got.Equal(capture.SZ(fmt.Sprintf("127.0.0.1:%d", fixedPort))) {
		t.Fatalf("registry target after fixed-port switch = %+v", got)
	}

	// Exit the way the Windows desktop app asks a console-less daemon to:
	// the shutdown request must release exactly as SIGTERM does.
	call("POST", "/v1/daemon/shutdown", nil, 202, nil)
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatal(err)
		}
		finished = true
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not release system proxy during shutdown")
	}
	if !snapshotsEqualE2E(store.snapshot(), original) {
		t.Fatalf("daemon exit did not restore original registry values: %+v", store.snapshot())
	}
}

func pickFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free tcp4 port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func snapshotsEqualE2E(a, b capture.Snapshot) bool {
	for _, field := range capture.Fields {
		if !a[field].Equal(b[field]) {
			return false
		}
	}
	return true
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
