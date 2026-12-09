package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestCLIWaitsForReceiptAndKeepsWireCountersExact(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const wide = session.Counter(9007199254740993)
	var submitted session.Request
	var mu sync.Mutex
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing discovery authorization")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		respond := func(v any) {
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/session/inspect":
			respond(session.Snapshot{CatalogEpoch: wide, Generation: wide + 1})
		case "POST /v1/session/submit":
			if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if submitted.CatalogEpoch != wide || submitted.ExpectedGeneration != wide+1 ||
				submitted.Payload.ProfileID != wide || submitted.Command != "start" ||
				submitted.ClientID == "" || submitted.RequestID == "" {
				t.Errorf("wrong submission %+v", submitted)
			}
			w.WriteHeader(http.StatusAccepted)
			respond(session.Receipt{Status: "Accepted", ClientID: submitted.ClientID, RequestID: submitted.RequestID})
		case "POST /v1/session/result":
			var query api.ResultRequest
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if query.CatalogEpoch != wide || query.ClientID != submitted.ClientID || query.RequestID != submitted.RequestID {
				t.Error("result query did not preserve accepted request identity")
			}
			respond(session.Receipt{Status: "Succeeded", ClientID: submitted.ClientID, RequestID: submitted.RequestID, Generation: wide + 2})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })
	var output bytes.Buffer
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "start", fmt.Sprint(wide)}, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"generation":"9007199254740995"`)) ||
		!bytes.Contains(output.Bytes(), []byte(`"status":"Succeeded"`)) {
		t.Fatalf("terminal receipt was not printed: %s", output.String())
	}

	// Machine callers such as the OpenWrt rpcd bridge read the raw snapshot.
	output.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "inspect", "--json"}, &output, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil || snapshot["generation"] != "9007199254740994" {
		t.Fatalf("inspect --json printed %s (%v)", output.String(), err)
	}
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "inspect", "--yaml"}, &output, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown inspect option accepted")
	}
}

func TestCLIPrivilegedCommandsAndStatusDisplay(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var submitted []session.Request
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/session/inspect":
			_ = json.NewEncoder(w).Encode(session.Snapshot{
				Status:       session.Active,
				CatalogEpoch: 1,
				Generation:   2,
				Capabilities: session.Capabilities{
					SystemProxySupported: true,
					Privileged: &session.PrivilegedCapabilities{
						ServiceAvailable:   true,
						ServiceVersion:     "5",
						TunSupported:       true,
						ProxifierSupported: true,
						NdisAvailable:      true,
					},
				},
				Resources: session.Resources{
					Core:        session.ResourceFact{Requested: true, Observed: session.ResourceOn, Owner: session.OwnerMimoX},
					SystemProxy: session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone},
					Privileged:  &session.ResourceFact{Requested: true, Observed: session.ResourceOn, Owner: session.OwnerMimoX, Target: "tun:d1"},
				},
			})
		case "POST /v1/session/submit":
			var req session.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			submitted = append(submitted, req)
			_ = json.NewEncoder(w).Encode(session.Receipt{Status: session.Succeeded, ClientID: req.ClientID, RequestID: req.RequestID})
		default:
			http.NotFound(w, r)
		}
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })

	var out bytes.Buffer
	if err := run(t.Context(), []string{"--data-dir", dir, "status"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("Privileged service: available true  version 5  tun true  proxify true  ndis true")) ||
		!bytes.Contains(out.Bytes(), []byte("Privileged: on  owner mimox  requested true  target tun:d1")) {
		t.Fatalf("status output missing privileged info:\n%s", out.String())
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "connect", "7", "--privileged=tun_only"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "privileged", "set", "proxify"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(submitted) != 2 {
		t.Fatalf("submitted = %+v", submitted)
	}
	if submitted[0].Command != "start" || submitted[0].Payload.ProfileID != 7 ||
		submitted[0].Payload.Privileged == nil || submitted[0].Payload.Privileged.Mode != session.PrivilegedTunOnly {
		t.Fatalf("connect payload = %+v", submitted[0])
	}
	if submitted[1].Command != "set_privileged" ||
		submitted[1].Payload.Privileged == nil || submitted[1].Payload.Privileged.Mode != session.PrivilegedProxify {
		t.Fatalf("privileged set payload = %+v", submitted[1])
	}
}

func TestCLIRuntimeConnectionsTrafficAndLegacyMigrate(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var closedOne string
	var closedAll bool
	var gotMig api.LegacyMigrationRequest
	var gotMode wire.ModeRequest
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/session/connections":
			_ = json.NewEncoder(w).Encode(session.ConnectionsSnapshot{
				DeploymentID:  "d1",
				UploadTotal:   100,
				DownloadTotal: 200,
				Connections: []session.ConnectionInfo{
					{ID: "c-42", Network: "tcp", Host: "example.com", DestinationPort: "443", Rule: "MATCH", Chains: []string{"Main"}, Upload: 10, Download: 20},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/session/connections":
			closedAll = true
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/session/connections/c-42":
			closedOne = "c-42"
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/session/traffic":
			_ = json.NewEncoder(w).Encode(session.TrafficSnapshot{DeploymentID: "d1", Up: 512, Down: 1024})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/session/mode":
			if err := json.NewDecoder(r.Body).Decode(&gotMode); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(wire.ModeResponse{Mode: gotMode.Mode, AppliedLive: true, DeploymentID: "d1"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/migration/legacy":
			if err := json.NewDecoder(r.Body).Decode(&gotMig); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !gotMig.Replace {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "CatalogNotEmpty", "message": "the V3 catalog already has data", "profiles": "1"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.LegacyMigrationResponse{CatalogEpoch: 3, Profiles: 2, Nodes: 8, Overrides: 1, Rules: 4, BackupPath: "backups/pre-migration-x.zip"})
		default:
			http.NotFound(w, r)
		}
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })

	var out bytes.Buffer
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "connections"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("c-42")) || !bytes.Contains(out.Bytes(), []byte("example.com:443")) {
		t.Fatalf("connections text output = %q", out.String())
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "connections", "--json"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte(`"downloadTotal":"200"`)) {
		t.Fatalf("connections json output = %q", out.String())
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "close-connection", "c-42"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "close-connection", "--all"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "traffic"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("up 512 B/s  down 1024 B/s")) {
		t.Fatalf("traffic text output = %q", out.String())
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "traffic", "--json"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte(`"down":"1024"`)) {
		t.Fatalf("traffic json output = %q", out.String())
	}

	out.Reset()
	err = run(t.Context(), []string{"--data-dir", dir, "migrate", "legacy", "--db", "/tmp/mimox.sqlite", "--legacy-data-dir", "/tmp/data"}, &out, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "CatalogNotEmpty") || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("migrate over a non-empty catalog = %v", err)
	}
	if err := run(t.Context(), []string{"--data-dir", dir, "migrate", "legacy", "--db", "/tmp/mimox.sqlite", "--legacy-data-dir", "/tmp/data", "--replace"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !gotMig.Replace || !bytes.Contains(out.Bytes(), []byte("profiles 2  nodes 8  overrides 1  rules 4")) ||
		!bytes.Contains(out.Bytes(), []byte("backups/pre-migration-x.zip")) {
		t.Fatalf("migrate output = %q", out.String())
	}

	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "mode", "global"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte(`"appliedLive":true`)) {
		t.Fatalf("mode output = %q", out.String())
	}
	if err := run(t.Context(), []string{"--data-dir", dir, "session", "mode"}, &out, &bytes.Buffer{}); err == nil {
		t.Fatal("session mode without a mode succeeded")
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMode.Mode != "global" {
		t.Fatalf("mode request = %+v", gotMode)
	}
	if closedOne != "c-42" || !closedAll || gotMig.DBPath != "/tmp/mimox.sqlite" || gotMig.LegacyDataDir != "/tmp/data" {
		t.Fatalf("unexpected recorded calls: closedOne=%q closedAll=%v mig=%+v", closedOne, closedAll, gotMig)
	}
}
