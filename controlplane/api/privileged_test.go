package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

type stubPrivAdapter struct {
	mode string
}

func (s *stubPrivAdapter) Capabilities(context.Context) session.PrivilegedCapabilities {
	return session.PrivilegedCapabilities{
		ServiceAvailable:   true,
		ServiceVersion:     "5",
		TunSupported:       true,
		ProxifierSupported: true,
		NdisAvailable:      true,
	}
}

func (s *stubPrivAdapter) Observe(_ context.Context, d *session.Deployment, intent *session.PrivilegedIntent) (session.ResourceFact, error) {
	if s.mode == "" || d == nil {
		return session.ResourceFact{Requested: intent != nil && intent.Mode != session.PrivilegedOff, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
	}
	return session.ResourceFact{Requested: true, Observed: session.ResourceOn, Owner: session.OwnerMimoX, Target: s.mode + ":" + d.ID}, nil
}

func (s *stubPrivAdapter) Apply(_ context.Context, d session.Deployment, intent session.PrivilegedIntent) (session.ResourceFact, error) {
	if intent.Mode == session.PrivilegedOff {
		return s.Release(context.Background())
	}
	s.mode = intent.Mode
	return session.ResourceFact{Requested: true, Observed: session.ResourceOn, Owner: session.OwnerMimoX, Target: s.mode + ":" + d.ID}, nil
}

func (s *stubPrivAdapter) Release(context.Context) (session.ResourceFact, error) {
	s.mode = ""
	return session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}

type secretPrivEngine struct {
	active *session.Deployment
}

func (e *secretPrivEngine) Prepare(_ context.Context, c session.Candidate) (session.Deployment, error) {
	return session.Deployment{
		ID:                  "dep-secret-1",
		PlanID:              c.PlanID,
		MixedPort:           17890,
		PrivilegedSocksPort: 17891,
		PrivilegedSocksUser: "priv_user_secret_12345678",
		PrivilegedSocksPass: "priv_pass_secret_87654321",
	}, nil
}

func (e *secretPrivEngine) Activate(_ context.Context, d session.Deployment) (session.ActivateResult, error) {
	cp := d
	e.active = &cp
	return session.ActivateResult{}, nil
}

func (e *secretPrivEngine) Observe(context.Context) (session.Observation, error) {
	if e.active == nil {
		return session.Observation{}, nil
	}
	return session.Observation{Running: true, DeploymentID: e.active.ID}, nil
}

func (e *secretPrivEngine) Select(context.Context, string, string) error { return nil }
func (e *secretPrivEngine) Unpin(context.Context, string) error          { return nil }
func (*secretPrivEngine) ProviderMembers(context.Context) (map[string][]string, error) {
	return nil, nil
}
func (e *secretPrivEngine) ReconcileProviders(context.Context, session.Deployment) (session.ActivateResult, error) {
	return session.ActivateResult{}, nil
}
func (e *secretPrivEngine) Stop(context.Context) error { e.active = nil; return nil }

func doPrivRequest(t *testing.T, srv *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestAPIPrivilegedCommandsAndCredentialIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	settings, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	priv := &stubPrivAdapter{}
	coord, err := session.Open(
		t.Context(),
		statefile.New(filepath.Join(dir, "session.json")),
		&secretPrivEngine{},
		store.Epoch,
		func(context.Context, int64) (session.Candidate, error) {
			return session.Candidate{PlanID: "p1", Selections: map[string]session.SelectionIntent{}}, nil
		}, NewSelectionPersister(store),
		nil,
		priv,
		func(ctx context.Context, mode string) (session.PrivilegedIntent, error) {
			return settings.PlanPrivileged(ctx, store, mode)
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })

	srv := New(store, coord, settings, "")

	// Import one minimal profile so /v1/session/inspect can look up refresh status.
	imp := doPrivRequest(t, srv, http.MethodPost, "/v1/profiles/import", map[string]any{
		"name":    "test",
		"content": []byte("proxies:\n  - {name: p1, type: socks5, server: 192.0.2.1, port: 1080}\n"),
	})
	if imp.Code != http.StatusCreated {
		t.Fatalf("import = %d %s", imp.Code, imp.Body.String())
	}
	var imported struct {
		ID session.Counter `json:"id"`
	}
	if err := json.Unmarshal(imp.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}

	// /v1/hello advertises capabilities.privileged and session.set_privileged.
	rec := doPrivRequest(t, srv, http.MethodGet, "/v1/hello", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"session.set_privileged"`) ||
		!strings.Contains(rec.Body.String(), `"serviceVersion":"5"`) {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body.String())
	}

	// Start with privileged TUN and wait for completion.
	epoch, _ := store.Epoch(t.Context())
	startReq := session.Request{
		ClientID: "cli", RequestID: "r1", CatalogEpoch: session.Counter(epoch), ExpectedGeneration: 0,
		Command: "start",
		Payload: session.Payload{
			ProfileID:  imported.ID,
			Privileged: &session.PrivilegedChoice{Mode: session.PrivilegedTun},
		},
	}
	rec = doPrivRequest(t, srv, http.MethodPost, "/v1/session/submit", startReq)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start submit = %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res := doPrivRequest(t, srv, http.MethodPost, "/v1/session/result", wire.ResultRequest{
			ClientID: "cli", RequestID: "r1", CatalogEpoch: session.Counter(epoch),
		})
		if strings.Contains(res.Body.String(), `"Succeeded"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Inspect must show privileged resource and NEVER leak SOCKS5 credentials.
	ins := doPrivRequest(t, srv, http.MethodGet, "/v1/session/inspect", nil)
	body := ins.Body.String()
	if ins.Code != http.StatusOK || !strings.Contains(body, `"tun:dep-secret-1"`) {
		t.Fatalf("inspect = %d %s", ins.Code, body)
	}
	if strings.Contains(body, "priv_user_secret") || strings.Contains(body, "priv_pass_secret") ||
		strings.Contains(body, "privilegedSocks") {
		t.Fatalf("inspect leaked privileged credentials: %s", body)
	}

	// Invalid set_privileged payload returns 400 InvalidRequest.
	var snap session.Snapshot
	_ = json.Unmarshal(ins.Body.Bytes(), &snap)
	badReq := session.Request{
		ClientID: "cli", RequestID: "r2", CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation,
		Command: "set_privileged",
		Payload: session.Payload{Privileged: &session.PrivilegedChoice{Mode: "invalid"}},
	}
	bad := doPrivRequest(t, srv, http.MethodPost, "/v1/session/submit", badReq)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid set_privileged = %d %s", bad.Code, bad.Body.String())
	}
}
