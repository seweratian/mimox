package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

type modeStub struct {
	probeStub
	set func(context.Context, string, string) error
}

func (m modeStub) SetMode(ctx context.Context, id, mode string) error { return m.set(ctx, id, mode) }

type modeFailure struct {
	Error
	wire.ModeResponse
}

func savedMode(t *testing.T, srv *Server) string {
	t.Helper()
	var settings struct {
		Mode string `json:"mode"`
	}
	call(t, srv, http.MethodGet, "/v1/settings", nil, http.StatusOK, &settings)
	return settings.Mode
}

func TestSessionModeIdlePersistsOnly(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	srv.runtime = modeStub{set: func(context.Context, string, string) error {
		t.Error("SetMode called without an active deployment")
		return nil
	}}
	var reject Error
	for _, bad := range []string{"", "Global", "script", "rule "} {
		call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: bad}, http.StatusBadRequest, &reject)
		if reject.Code != "InvalidRequest" {
			t.Fatalf("mode %q: %+v", bad, reject)
		}
	}
	if got := savedMode(t, srv); got != "rule" {
		t.Fatalf("rejected modes changed settings to %q", got)
	}
	var res wire.ModeResponse
	call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: "global"}, http.StatusOK, &res)
	if res != (wire.ModeResponse{Mode: "global"}) || savedMode(t, srv) != "global" {
		t.Fatalf("idle mode = %+v, saved %q", res, savedMode(t, srv))
	}
}

func TestSessionModeAppliesLiveAndReportsFailures(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Fixture", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	request := session.Request{ClientID: "mode-test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	ready := getTerminal(t, srv, request)
	if ready.Status != session.Succeeded || ready.Active == nil {
		t.Fatalf("test session did not start: %+v", ready)
	}

	// A runtime without live mode support must not silently persist only.
	srv.runtime = probeStub{delay: func(context.Context, string, string, string, time.Duration) (int, error) { return 0, nil }}
	var reject Error
	call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: "direct"}, http.StatusServiceUnavailable, &reject)
	if reject.Code != "RuntimeUnsupported" || savedMode(t, srv) != "rule" {
		t.Fatalf("unsupported runtime = %+v, saved %q", reject, savedMode(t, srv))
	}

	var applied []string
	srv.runtime = modeStub{set: func(_ context.Context, id, mode string) error {
		if id != ready.Active.ID {
			t.Errorf("SetMode bound to %q, want %q", id, ready.Active.ID)
		}
		applied = append(applied, mode)
		return nil
	}}
	var res wire.ModeResponse
	call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: "global"}, http.StatusOK, &res)
	if res != (wire.ModeResponse{Mode: "global", AppliedLive: true, DeploymentID: ready.Active.ID}) ||
		len(applied) != 1 || applied[0] != "global" || savedMode(t, srv) != "global" {
		t.Fatalf("live mode = %+v, applied %v, saved %q", res, applied, savedMode(t, srv))
	}

	srv.runtime = modeStub{set: func(context.Context, string, string) error {
		return errors.New("secret at http://127.0.0.1:27659")
	}}
	var failed modeFailure
	body := call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: "direct"}, http.StatusBadGateway, &failed)
	if failed.Code != "ModeApplyFailed" || failed.Mode != "direct" || failed.AppliedLive ||
		strings.Contains(string(body), "27659") || savedMode(t, srv) != "direct" {
		t.Fatalf("failed live apply = %s, saved %q", body, savedMode(t, srv))
	}

	srv.runtime = modeStub{set: func(ctx context.Context, _, _ string) error {
		_, err := srv.coordinator.Submit(ctx, session.Request{ClientID: "other", RequestID: "stop", Command: "stop", ExpectedGeneration: ready.Generation})
		if err != nil {
			t.Fatal(err)
		}
		return nil
	}}
	call(t, srv, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: "rule"}, http.StatusConflict, &failed)
	if failed.Code != "RuntimeChanged" || failed.AppliedLive || failed.Mode != "rule" {
		t.Fatalf("raced mode change = %+v", failed)
	}
}
