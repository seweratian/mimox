package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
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
	if s.restorePending(w) {
		return
	}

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
	// Every table the restore replaces counts, so nothing is dropped unseen.
	present, err := archive.CountPortableData(ctx, s.store)
	if err != nil {
		transportError(w, err)
		return
	}
	var rows int64
	for _, n := range present {
		rows += n
	}
	// An empty node library is the only row: it holds nothing to lose.
	if rows == 1 && present["profiles"] == 1 {
		profiles, err := s.store.Profiles(ctx)
		if err != nil {
			transportError(w, err)
			return
		}
		if len(profiles) == 1 && profiles[0].Kind == "library" {
			rows = 0
		}
	}
	backup := ""
	if rows > 0 {
		if !input.Replace {
			respond(w, http.StatusConflict, struct {
				Code      string `json:"code"`
				Message   string `json:"message"`
				Profiles  ID     `json:"profiles"`
				Overrides ID     `json:"overrides"`
				Rules     ID     `json:"rules"`
				Providers ID     `json:"providers"`
			}{"CatalogNotEmpty", "the V3 catalog already has data; confirm replace to back it up and overwrite it",
				ID(present["profiles"]), ID(present["overrides"]), ID(present["rules"] + present["proxifier_rules"]), ID(present["providers"])})
			return
		}
		if backup, err = s.backupBeforeMigration(ctx); err != nil {
			fail(w, http.StatusInternalServerError, "BackupFailed", "could not back up the current catalog; nothing was replaced")
			return
		}
	}
	if s.afterMigrationBackup != nil {
		s.afterMigrationBackup()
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
		BackupPath:   backup,
	})
}

// backupBeforeMigration writes the full catalog and settings, as a regular
// backup would, to <dataDir>/backups and returns its relative path once the
// file is synced to disk.
func (s *Server) backupBeforeMigration(ctx context.Context) (string, error) {
	settings, err := s.settings.snapshot().export()
	if err != nil {
		return "", err
	}
	data, err := archive.Export(ctx, s.store, archive.Options{Settings: settings})
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.store.DataDir(), "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	stamp := "pre-migration-" + time.Now().Format("20060102-150405")
	name := stamp + ".zip"
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
		name = fmt.Sprintf("%s-%d.zip", stamp, i)
	}
	if err := localhost.WritePrivate(filepath.Join(dir, name), data); err != nil {
		return "", err
	}
	return "backups/" + name, nil
}
