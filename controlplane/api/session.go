package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

type ResultRequest = wire.ResultRequest

// longPoll bounds how long a waiting result or watch request is held open
// before it answers with the unchanged state; the client then asks again.
var longPoll = 25 * time.Second

// budgetSpent reports that the long-poll budget, not the client, ended a wait.
func budgetSpent(r *http.Request, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil
}

func (s *Server) sessionAvailable(w http.ResponseWriter) bool {
	if s.coordinator != nil {
		return true
	}
	fail(w, http.StatusServiceUnavailable, "Unavailable", "session manager is unavailable")
	return false
}

func (s *Server) inspect(w http.ResponseWriter, r *http.Request) {
	if !s.sessionAvailable(w) {
		return
	}
	snapshot, err := s.coordinator.Inspect(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	pending := false
	if snapshot.Status == session.Active && snapshot.Active != nil {
		status, err := s.store.SubscriptionRefreshStatus(r.Context(), int64(snapshot.Active.ProfileID))
		if err != nil {
			transportError(w, err)
			return
		}
		pending = status.PendingDeployment == snapshot.Active.ID
	}
	respond(w, http.StatusOK, struct {
		session.Snapshot
		PendingApply bool `json:"pendingApply"`
	}{snapshot, pending})
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClientID           string          `json:"clientId"`
		RequestID          string          `json:"requestId"`
		CatalogEpoch       *ID             `json:"catalogEpoch"`
		ExpectedGeneration *ID             `json:"expectedGeneration"`
		Command            string          `json:"command"`
		Payload            session.Payload `json:"payload"`
	}
	if !readJSON(w, r, &input, maxJSON) {
		return
	}
	if input.CatalogEpoch == nil || input.ExpectedGeneration == nil || *input.CatalogEpoch < 0 || *input.ExpectedGeneration < 0 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "catalogEpoch and expectedGeneration must be nonnegative decimal strings")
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
	receipt, err := s.coordinator.Submit(ctx, session.Request{
		ClientID: input.ClientID, RequestID: input.RequestID, CatalogEpoch: *input.CatalogEpoch,
		ExpectedGeneration: *input.ExpectedGeneration, Command: input.Command, Payload: input.Payload,
	})
	if err != nil {
		transportError(w, err)
		return
	}
	status := http.StatusOK
	if receipt.Status == session.Accepted {
		status = http.StatusAccepted
	}
	respond(w, status, receipt)
}

func (s *Server) result(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClientID     string `json:"clientId"`
		RequestID    string `json:"requestId"`
		CatalogEpoch *ID    `json:"catalogEpoch"`
		Wait         bool   `json:"wait"`
	}
	if !readJSON(w, r, &input, maxJSON) {
		return
	}
	if input.CatalogEpoch == nil || *input.CatalogEpoch < 0 || input.ClientID == "" || input.RequestID == "" {
		fail(w, http.StatusBadRequest, "InvalidRequest", "clientId, requestId and catalogEpoch are required")
		return
	}
	if !s.sessionAvailable(w) {
		return
	}
	receipt, err := s.coordinator.Result(r.Context(), input.ClientID, input.RequestID, *input.CatalogEpoch)
	if err == nil && input.Wait && receipt.Status == session.Accepted {
		ctx, cancel := context.WithTimeout(r.Context(), longPoll)
		receipt, err = s.coordinator.Settled(ctx, input.ClientID, input.RequestID, *input.CatalogEpoch)
		cancel()
		if budgetSpent(r, err) {
			receipt, err = s.coordinator.Result(r.Context(), input.ClientID, input.RequestID, *input.CatalogEpoch)
		}
	}
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, receipt)
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	if !s.sessionAvailable(w) {
		return
	}
	query := r.URL.Query()
	instance := query.Get("instanceId")
	after, _ := json.Marshal(query.Get("after"))
	var seq ID
	if instance == "" || len(instance) > 256 || json.Unmarshal(after, &seq) != nil || seq < 0 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "instanceId and a nonnegative decimal after cursor are required")
		return
	}
	// Without wait the budget is zero: Watch answers from the events it has.
	var budget time.Duration
	if query.Get("wait") == "true" {
		budget = longPoll
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	events, err := s.coordinator.Watch(ctx, session.Cursor{InstanceID: instance, EventSeq: seq})
	if budgetSpent(r, err) {
		err = nil
	}
	if err != nil {
		transportError(w, err)
		return
	}
	if events == nil {
		events = []session.Event{}
	}
	respond(w, http.StatusOK, events)
}
