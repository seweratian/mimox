package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/seweratian/mimox/controlplane/archive"
)

// BackupExportRequest optionally seals the exported ZIP.
type BackupExportRequest struct {
	Passphrase string `json:"passphrase,omitempty"`
}

// BackupImportRequest supplies a ZIP or sealed backup and its optional passphrase.
type BackupImportRequest struct {
	Data       []byte `json:"data"`
	Passphrase string `json:"passphrase,omitempty"`
}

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
	previous := s.settings.snapshot()
	// Stage settings before touching SQLite. No command or backup export can
	// observe the temporary mismatch. An ordinary archive failure restores
	// the previous settings. A crash across these two files is not atomic.
	if err := s.settings.replace(settings); err != nil {
		fail(w, http.StatusInternalServerError, "SettingsWriteFailed", "could not write restored settings")
		return
	}
	committed, err := prepared.Apply(ctx, s.store, archive.Options{})
	if err != nil {
		if committed != nil {
			fail(w, http.StatusInternalServerError, "RestoreCleanupFailed", "archive was restored but cleanup is incomplete")
			return
		}
		if undoErr := s.settings.replace(previous); undoErr != nil {
			fail(w, http.StatusInternalServerError, "RestoreRollbackFailed", "archive failed and previous settings could not be restored")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "RestoreFailed", "archive was not restored")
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
