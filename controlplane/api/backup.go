package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/archive"
)

type (
	BackupExportRequest = wire.BackupExportRequest
	BackupImportRequest = wire.BackupImportRequest
)

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request) {
	var input BackupExportRequest
	if !readJSON(w, r, &input, maxJSON) {
		return
	}
	if len(input.Passphrase) > 4096 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "passphrase is too long")
		return
	}
	ctx := r.Context()
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	settings, err := s.settings.snapshot().export()
	if err != nil {
		transportError(w, err)
		return
	}
	data, err := archive.Export(ctx, s.store, archive.Options{Settings: settings, Passphrase: input.Passphrase})
	if err != nil {
		transportError(w, err)
		return
	}
	if len(data) > MaxArchiveBytes {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "archive exceeds size limit")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) importBackup(w http.ResponseWriter, r *http.Request) {
	var input BackupImportRequest
	if !readJSON(w, r, &input, int64(base64JSONLimit(MaxArchiveBytes))) {
		return
	}
	if len(input.Data) == 0 || len(input.Passphrase) > 4096 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "archive bytes and a supported passphrase length are required")
		return
	}
	if len(input.Data) > MaxArchiveBytes {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "archive exceeds size limit")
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
	prepared, err := archive.PrepareRestore(input.Data, input.Passphrase)
	if err != nil {
		if errors.Is(err, archive.ErrBadPassphrase) {
			fail(w, http.StatusUnprocessableEntity, "BadPassphrase", "wrong passphrase or damaged backup")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "ArchiveRejected", "archive did not pass verification")
		return
	}
	settings, err := decodePreferences(prepared.Settings())
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, "ArchiveRejected", "archive contains invalid portable settings")
		return
	}
	if err := s.stopForRestore(ctx); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			transportError(w, err)
			return
		}
		fail(w, http.StatusConflict, "StopFailed", "stop the active session before restoring")
		return
	}
	// Switching: the journal names both sides before anything changes, so
	// RecoverRestore can finish either way after a crash. The SQLite commit
	// is the dividing line, and settings.json is written only after it.
	beforeEpoch, err := s.store.Epoch(ctx)
	if err != nil {
		transportError(w, err)
		return
	}
	journal := restoreJournal{
		Version:        1,
		BeforeEpoch:    beforeEpoch,
		BeforeSettings: s.settings.snapshot().raw,
		TargetSettings: settings.raw,
	}
	if err := s.settings.writeJournal(journal); err != nil {
		fail(w, http.StatusInternalServerError, "RestoreJournalFailed", "could not record the restore")
		return
	}
	if crashed(w, "journaled") {
		return
	}
	committed, applyErr := prepared.Apply(ctx, s.store, archive.Options{})
	if applyErr != nil && committed == nil {
		// Nothing changed: settings.json was never written.
		if err := s.settings.removeJournal(); err != nil {
			fail(w, http.StatusInternalServerError, "RestoreJournalFailed", "archive was not restored and the restore record could not be removed")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "RestoreFailed", "archive was not restored")
		return
	}
	if crashed(w, "committed") {
		return
	}
	if err := s.settings.replace(settings); err != nil {
		// The journal stays: the next start finishes the settings.
		fail(w, http.StatusInternalServerError, "SettingsWriteFailed", "could not write restored settings; they are applied on the next start")
		return
	}
	if crashed(w, "settings") {
		return
	}
	if err := s.settings.removeJournal(); err != nil {
		fail(w, http.StatusInternalServerError, "RestoreJournalFailed", "archive was restored but the restore record could not be removed")
		return
	}
	if applyErr != nil {
		fail(w, http.StatusInternalServerError, "RestoreCleanupFailed", "archive was restored but cleanup is incomplete")
		return
	}
	epoch, err := s.store.Epoch(ctx)
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		CatalogEpoch ID `json:"catalogEpoch"`
	}{ID(epoch)})
}

// crashed ends a restore at stage when a test simulates a killed process.
func crashed(w http.ResponseWriter, stage string) bool {
	if restoreCrashPoint == nil || !restoreCrashPoint(stage) {
		return false
	}
	fail(w, http.StatusServiceUnavailable, "TestCrash", stage)
	return true
}
