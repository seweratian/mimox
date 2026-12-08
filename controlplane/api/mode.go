package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

// ModeSetter switches the tunnel mode of a running deployment in place.
type ModeSetter interface {
	SetMode(context.Context, string, string) error
}

func validMode(mode string) bool {
	return mode == "rule" || mode == "global" || mode == "direct"
}

// sessionMode saves the run mode and, when a deployment runs, applies it to
// the live core so the change needs no reconnect. The saved mode is the
// desired state: a failed live apply reports appliedLive=false with an error
// and the next deployment compiles with the saved mode.
func (s *Server) sessionMode(w http.ResponseWriter, r *http.Request) {
	var req wire.ModeRequest
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if !validMode(req.Mode) {
		fail(w, http.StatusBadRequest, "InvalidRequest", "mode must be rule, global or direct")
		return
	}
	if !s.sessionAvailable(w) {
		return
	}
	ctx := r.Context()
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	snap, err := s.coordinator.Inspect(ctx)
	if err != nil {
		transportError(w, err)
		return
	}
	if snap.Operation != nil {
		fail(w, http.StatusConflict, "SessionBusy", "wait for the current session operation to finish")
		return
	}
	live := runtimeLive(snap)
	setter, ok := s.runtime.(ModeSetter)
	if live && !ok {
		fail(w, http.StatusServiceUnavailable, "RuntimeUnsupported", "live mode changes are unavailable")
		return
	}
	value, _ := json.Marshal(req.Mode)
	if _, err := s.patchManaged(map[string]json.RawMessage{"mode": value}); err != nil {
		transportError(w, err)
		return
	}
	if !live {
		respond(w, http.StatusOK, wire.ModeResponse{Mode: req.Mode})
		return
	}
	err = setter.SetMode(ctx, snap.Active.ID, req.Mode)
	if err == nil && s.coordinator.HasActiveDeployment(snap.Active.ID, snap.Generation) {
		respond(w, http.StatusOK, wire.ModeResponse{Mode: req.Mode, AppliedLive: true, DeploymentID: snap.Active.ID})
		return
	}
	status, code, message := http.StatusBadGateway, "ModeApplyFailed", "mode was saved but the running session did not take it"
	switch {
	case err == nil || errors.Is(err, session.ErrDeploymentChanged):
		status, code, message = http.StatusConflict, "RuntimeChanged", "mode was saved but the deployment changed during the update"
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		status, code = http.StatusGatewayTimeout, "ModeApplyTimeout"
	}
	respond(w, status, struct {
		Error
		wire.ModeResponse
	}{Error{Code: code, Message: message}, wire.ModeResponse{Mode: req.Mode}})
}
