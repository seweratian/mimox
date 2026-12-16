package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

type apiCapture struct {
	mu                sync.Mutex
	fact              session.ResourceFact
	conflictOnRelease bool
}

func (a *apiCapture) Capabilities() session.Capabilities {
	return session.Capabilities{SystemProxySupported: true}
}
func (a *apiCapture) Observe(_ context.Context, d *session.Deployment, requested bool) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.fact
	f.Requested = requested
	if d != nil && f.Target != "" && f.Target != fmt.Sprintf("127.0.0.1:%d", d.MixedPort) {
		f.Reason = &session.ResourceReason{Code: "TargetMismatch", Stage: "observe", Message: "proxy target mismatch"}
	}
	return f, nil
}
func (a *apiCapture) Apply(_ context.Context, d session.Deployment) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.fact = session.ResourceFact{Requested: true, Observed: session.ResourceOn, Owner: session.OwnerMimoX, Target: fmt.Sprintf("127.0.0.1:%d", d.MixedPort)}
	return a.fact, nil
}
func (a *apiCapture) Release(context.Context) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conflictOnRelease {
		a.fact = session.ResourceFact{Requested: false, Observed: session.ResourceOn, Owner: session.OwnerMixed,
			Reason: &session.ResourceReason{Code: "ExternalConflict", Stage: "release", Message: "external edit"}}
		return a.fact, errors.New("mixed ownership")
	}
	a.fact = session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}
	return a.fact, nil
}
func (a *apiCapture) Repair(_ context.Context, action string) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch action {
	case "restoreOriginal":
		a.fact = session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}
	case "keepCurrent":
		a.fact = session.ResourceFact{Requested: false, Observed: session.ResourceOn, Owner: session.OwnerExternal, Target: "external:8080"}
	default:
		return a.fact, errors.New("invalid repair action")
	}
	return a.fact, nil
}

func setCoordinatorWithCapture(t *testing.T, srv *Server, store *catalog.Store, driver session.EngineAdapter, initial session.State, capture session.CaptureAdapter) {
	t.Helper()
	state := &memoryJournal{state: initial}
	c, err := session.Open(t.Context(), state, driver, store.Epoch, func(ctx context.Context, id int64) (session.Candidate, error) {
		return srv.settings.Plan(ctx, store, id)
	}, NewSelectionPersister(store), capture)
	if err != nil {
		t.Fatal(err)
	}
	srv.coordinator = c
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := c.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
}

func TestV1CaptureCapabilitiesCommandsAndRepairAfterStop(t *testing.T) {
	srv, store := testAPI(t)
	capture := &apiCapture{fact: session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}}
	setCoordinatorWithCapture(t, srv, store, &testDriver{}, session.State{}, capture)
	hello := call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, nil)
	if !strings.Contains(string(hello), "\"systemProxySupported\":true") ||
		!strings.Contains(string(hello), "\"session.setSystemProxy\"") ||
		!strings.Contains(string(hello), "\"session.repairSystemProxy\"") {
		t.Fatalf("hello omitted capture capability or commands: %s", hello)
	}
	fixture := `proxies:
  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
proxy-groups:
  - {name: Group, type: select, proxies: [Fixture, DIRECT]}
rules: ["MATCH,Group"]
`
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "capture", Content: []byte(fixture)}, http.StatusCreated, &profile)
	var snapshot session.Snapshot
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	enabled := true
	start := session.Request{ClientID: "capture-api", RequestID: "start", CatalogEpoch: snapshot.CatalogEpoch, ExpectedGeneration: snapshot.Generation,
		Command: "start", Payload: session.Payload{ProfileID: profile.ID, SystemProxy: &enabled}}
	call(t, srv, http.MethodPost, "/v1/session/submit", start, http.StatusAccepted, nil)
	started := getTerminal(t, srv, start)
	if started.Status != session.Succeeded || started.Resources.SystemProxy.Owner != session.OwnerMimoX ||
		started.Resources.SystemProxy.Target != "127.0.0.1:12000" {
		t.Fatalf("start receipt omitted resource facts: %+v", started)
	}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	if snapshot.Status != session.Active || !snapshot.Capabilities.SystemProxySupported ||
		snapshot.Resources.Core.Observed != session.ResourceOn || snapshot.Resources.SystemProxy.Owner != session.OwnerMimoX {
		t.Fatalf("inspect omitted capture state: %+v", snapshot)
	}
	off := false
	disable := session.Request{ClientID: "capture-api", RequestID: "off", CatalogEpoch: snapshot.CatalogEpoch, ExpectedGeneration: snapshot.Generation,
		Command: "setSystemProxy", Payload: session.Payload{SystemProxy: &off}}
	call(t, srv, http.MethodPost, "/v1/session/submit", disable, http.StatusAccepted, nil)
	disabled := getTerminal(t, srv, disable)
	if disabled.Status != session.Succeeded || disabled.Resources.SystemProxy.Requested || disabled.Resources.SystemProxy.Owner != session.OwnerNone {
		t.Fatalf("setSystemProxy off failed: %+v", disabled)
	}

	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	enable := session.Request{ClientID: "capture-api", RequestID: "on", CatalogEpoch: snapshot.CatalogEpoch, ExpectedGeneration: snapshot.Generation,
		Command: "setSystemProxy", Payload: session.Payload{SystemProxy: &enabled}}
	call(t, srv, http.MethodPost, "/v1/session/submit", enable, http.StatusAccepted, nil)
	if on := getTerminal(t, srv, enable); on.Status != session.Succeeded || on.Resources.SystemProxy.Owner != session.OwnerMimoX {
		t.Fatalf("setSystemProxy on failed: %+v", on)
	}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	capture.mu.Lock()
	capture.conflictOnRelease = true
	capture.mu.Unlock()
	stop := session.Request{ClientID: "capture-api", RequestID: "stop", CatalogEpoch: snapshot.CatalogEpoch, ExpectedGeneration: snapshot.Generation, Command: "stop"}
	call(t, srv, http.MethodPost, "/v1/session/submit", stop, http.StatusAccepted, nil)
	stopped := getTerminal(t, srv, stop)
	capture.mu.Lock()
	capture.conflictOnRelease = false
	capture.mu.Unlock()
	if stopped.Status != session.Failed || stopped.Resources.SystemProxy.Owner != session.OwnerMixed {
		t.Fatalf("stop did not expose mixed ownership: %+v", stopped)
	}
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	repair := session.Request{ClientID: "capture-api", RequestID: "repair", CatalogEpoch: snapshot.CatalogEpoch, ExpectedGeneration: snapshot.Generation,
		Command: "repairSystemProxy", Payload: session.Payload{Action: "keepCurrent"}}
	call(t, srv, http.MethodPost, "/v1/session/submit", repair, http.StatusAccepted, nil)
	repaired := getTerminal(t, srv, repair)
	snapshot = session.Snapshot{} // omitted fields must not survive from the previous decode
	call(t, srv, http.MethodGet, "/v1/session/inspect", nil, http.StatusOK, &snapshot)
	if repaired.Status != session.Succeeded || snapshot.Status != session.Idle || snapshot.Active != nil ||
		snapshot.Resources.SystemProxy.Owner != session.OwnerExternal {
		t.Fatalf("repair after stop did not return Idle: receipt=%+v snapshot=%+v", repaired, snapshot)
	}
}
