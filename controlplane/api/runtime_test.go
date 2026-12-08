package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

type probeStub struct {
	delay func(context.Context, string, string, string, time.Duration) (int, error)
}

func (p probeStub) ProxyGroups(_ context.Context, _ string) ([]session.ProxyGroup, error) {
	return []session.ProxyGroup{{Name: "Main", Type: "Selector", Current: "DIRECT", Options: []string{"DIRECT", "Fixture"}}}, nil
}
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
	srv.runtime = probeStub{delay: func(_ context.Context, id, name, target string, max time.Duration) (int, error) {
		if id != ready.Active.ID || name != "Fixture" || target != "https://test.invalid/fixture" || max != 5*time.Second {
			t.Errorf("runtime request binding changed: %s %s %s %s", id, name, target, max)
		}
		return 0, errors.New("secret at http://127.0.0.1:27659")
	}}
	call(t, srv, http.MethodGet, "/v1/session/proxies", nil, http.StatusOK, nil)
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
