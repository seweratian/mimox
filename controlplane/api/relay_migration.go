package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// RelayMigrationRequest names the profile whose relay groups to migrate.
type RelayMigrationRequest = wire.RelayMigrationRequest

// engineChecker is an engine adapter that can prove a candidate runs
// without deploying it.
type engineChecker interface {
	Check(context.Context, session.Candidate) error
}

// previewRelayMigration reports, without writing anything, which relay
// groups of a profile's source have an exact dialer-proxy equivalent.
func (s *Server) previewRelayMigration(w http.ResponseWriter, r *http.Request) {
	var req RelayMigrationRequest
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	m, _, ok := s.migrateRelays(w, r.Context(), req.ProfileID)
	if !ok {
		return
	}
	respond(w, http.StatusOK, map[string]any{"profileId": req.ProfileID, "migrated": nonNil(m.Migrated), "refused": nonNil(m.Refused)})
}

// saveRelayMigration saves the migrated source as a new local profile and
// offers it only once the engine's own check passes; the original profile
// is never changed. A profile the engine refuses is removed again.
func (s *Server) saveRelayMigration(w http.ResponseWriter, r *http.Request) {
	var req RelayMigrationRequest
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if len(req.Name) > 512 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "name is too long")
		return
	}
	checker, ok := s.runtime.(engineChecker)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "EngineUnavailable", "no engine can check the migrated profile")
		return
	}
	ctx := r.Context()
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	m, name, ok := s.migrateRelays(w, ctx, req.ProfileID)
	if !ok {
		return
	}
	if len(m.Migrated) == 0 {
		fail(w, http.StatusUnprocessableEntity, "NothingToMigrate", "the profile's source has no relay group")
		return
	}
	if m.YAML == nil {
		fail(w, http.StatusUnprocessableEntity, "RelayNotMigratable", "a relay group has no exact dialer-proxy equivalent")
		return
	}
	if req.Name == "" {
		req.Name = name + " (dialer-proxy)"
	}
	id, _, err := s.store.CreateLocalYAML(ctx, req.Name, m.YAML, catalog.RefreshOptions{Validate: compiler.ValidateSource})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			transportError(w, err)
			return
		}
		fail(w, http.StatusUnprocessableEntity, "SourceRejected", "the migrated source is unusable")
		return
	}
	candidate, err := s.settings.Plan(ctx, s.store, id)
	if err == nil {
		err = checker.Check(ctx, candidate)
	}
	if err != nil {
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if clearErr := s.store.DeleteProfile(rollback, id); clearErr != nil {
			fail(w, http.StatusInternalServerError, "ImportCleanupFailed", "could not remove the refused profile")
			return
		}
		var check *session.EngineCheckError
		if errors.As(err, &check) {
			fail(w, http.StatusUnprocessableEntity, "EngineCheckFailed", check.Error())
			return
		}
		transportError(w, err)
		return
	}
	s.respondProfile(ctx, w, id)
}

// migrateRelays runs the migration on the profile's stored source; it
// answers the request itself when it cannot.
func (s *Server) migrateRelays(w http.ResponseWriter, ctx context.Context, id ID) (compiler.RelayMigration, string, bool) {
	if id <= 0 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "profileId must be a positive decimal string")
		return compiler.RelayMigration{}, "", false
	}
	source, name, err := s.store.SourceText(ctx, int64(id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "NotFound", "no such subscription or local profile")
		return compiler.RelayMigration{}, "", false
	case errors.Is(err, catalog.ErrNoSource):
		return compiler.RelayMigration{}, name, true
	case err != nil:
		transportError(w, err)
		return compiler.RelayMigration{}, "", false
	}
	m, err := compiler.MigrateRelays(source)
	if err != nil { // a share-link list or other non-YAML source has no relay group
		return compiler.RelayMigration{}, name, true
	}
	return m, name, true
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
