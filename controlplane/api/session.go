package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
	"github.com/seweratian/mimox/controlplane/session"
)

type ResultRequest = wire.ResultRequest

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
		pending, err = s.store.HasPendingRefresh(r.Context(), snapshot.Active.ID)
		if err != nil {
			transportError(w, err)
			return
		}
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

func (s *Server) persistLastProfile(ctx context.Context, profileID int64) {
	if s.settings == nil || profileID <= 0 {
		return
	}
	hookCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.acquire(hookCtx); err != nil {
		return
	}
	defer s.release()
	s.rememberLastProfile(profileID)
}

func (s *Server) persistRuntimeSelection(ctx context.Context, profileID int64, group, member string) {
	if s.store == nil || s.settings == nil || profileID <= 0 || !validLabel(group) || !validLabel(member) {
		return
	}
	hookCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.acquire(hookCtx); err != nil {
		return
	}
	defer s.release()
	compiled, err := s.settings.compile(hookCtx, s.store, profileID)
	if err != nil || compiled.Error != nil {
		return
	}
	var target catalog.Member
	if id, ok := compiled.NodeIDByName[member]; ok && id > 0 {
		target.Node = &id
	} else if slices.Contains(compiled.Groups, member) {
		name := member
		target.Group = &name
	} else if policy.Builtin(member) {
		name := member
		target.Builtin = &name
	} else {
		return
	}
	fixed := compiled.FixedSelections[group] != ""
	_ = s.store.SetSelection(hookCtx, profileID, group, catalog.Selection{Member: target, Fixed: fixed})
}

func (s *Server) result(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClientID     string `json:"clientId"`
		RequestID    string `json:"requestId"`
		CatalogEpoch *ID    `json:"catalogEpoch"`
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
	events, err := s.coordinator.Watch(r.Context(), session.Cursor{InstanceID: instance, EventSeq: seq})
	if err != nil {
		transportError(w, err)
		return
	}
	if events == nil {
		events = []session.Event{}
	}
	respond(w, http.StatusOK, events)
}

func (s *Server) stopForRestore(ctx context.Context) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	wait := func() error {
		select {
		case <-ticker.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// The service gate blocks new user commands until restore finishes. A
	// previously accepted command may still be settling when this runs.
	const client = "mimoxd-backup"
	request := rand.Text()
	var receipt session.Receipt
	for {
		snapshot, err := s.coordinator.Inspect(ctx)
		if err != nil {
			return err
		}
		if snapshot.Status == session.Idle && snapshot.Operation == nil {
			return nil
		}
		receipt, err = s.coordinator.Submit(ctx, session.Request{
			ClientID: client, RequestID: request, CatalogEpoch: snapshot.CatalogEpoch,
			ExpectedGeneration: snapshot.Generation, Command: "stop",
		})
		if err == nil {
			break
		}
		var protocol *session.ProtocolError
		if !errors.As(err, &protocol) || protocol.Code != "Busy" {
			return err
		}
		if err := wait(); err != nil {
			return err
		}
	}
	for receipt.Status == session.Accepted {
		if err := wait(); err != nil {
			return err
		}
		updated, err := s.coordinator.Result(ctx, client, request, receipt.CatalogEpoch)
		if err != nil {
			return err
		}
		receipt = updated
	}
	if receipt.Status != session.Succeeded {
		return errors.New("active session could not be stopped")
	}
	return nil
}
