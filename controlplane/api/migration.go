package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/session"
)

type (
	LegacyMigrationRequest  = wire.LegacyMigrationRequest
	LegacyMigrationResponse = wire.LegacyMigrationResponse
)

func (s *Server) migrateLegacy(w http.ResponseWriter, r *http.Request) {
	var input LegacyMigrationRequest
	if !readJSON(w, r, &input, maxJSON) {
		return
	}
	dbPath := strings.TrimSpace(input.DBPath)
	legacyDir := strings.TrimSpace(input.LegacyDataDir)
	if dbPath == "" || len(dbPath) > 4096 || len(legacyDir) > 4096 ||
		strings.ContainsRune(dbPath, 0) || strings.ContainsRune(legacyDir, 0) {
		fail(w, http.StatusBadRequest, "InvalidRequest", "a valid legacy SQLite database path is required")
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
	if snap.Status != session.Idle || snap.Operation != nil {
		respond(w, http.StatusConflict, struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		}{"SessionActive", "stop the active session before migrating legacy data", snap.Status})
		return
	}

	data, err := archive.ExportLegacySQLite(ctx, dbPath, legacyDir, archive.Options{})
	if err != nil {
		switch {
		case errors.Is(err, archive.ErrLegacyDBNotFound):
			fail(w, http.StatusNotFound, "LegacyDatabaseNotFound", "legacy SQLite database was not found")
		case errors.Is(err, archive.ErrUnsupportedLegacySchema):
			fail(w, http.StatusUnprocessableEntity, "UnsupportedSchema", err.Error())
		case errors.Is(err, archive.ErrInvalidLegacyPath):
			fail(w, http.StatusBadRequest, "InvalidRequest", "legacy database contains an invalid path")
		default:
			fail(w, http.StatusUnprocessableEntity, "MigrationFailed", "could not read legacy database")
		}
		return
	}
	if len(data) > MaxArchiveBytes {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "legacy database export exceeds size limit")
		return
	}
	prepared, err := archive.PrepareRestore(data, "")
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, "ArchiveRejected", "legacy export did not pass verification")
		return
	}
	committed, err := prepared.Apply(ctx, s.store, archive.Options{})
	if err != nil {
		if committed != nil {
			fail(w, http.StatusInternalServerError, "RestoreCleanupFailed", "legacy data was imported but cleanup is incomplete")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "RestoreFailed", "legacy data could not be imported")
		return
	}
	epoch, err := s.store.Epoch(ctx)
	if err != nil {
		transportError(w, err)
		return
	}
	profiles, nodes, overrides, rules := prepared.Counts()
	respond(w, http.StatusOK, LegacyMigrationResponse{
		CatalogEpoch: ID(epoch),
		Profiles:     ID(profiles),
		Nodes:        ID(nodes),
		Overrides:    ID(overrides),
		Rules:        ID(rules),
	})
}
