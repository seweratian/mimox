package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"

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
	data := s.backupBytes(w, r.Context(), input.Passphrase)
	if data == nil {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) backupBytes(w http.ResponseWriter, ctx context.Context, passphrase string) []byte {
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return nil
	}
	defer s.release()
	settings, err := encodeSettings(s.settings.snapshot())
	if err != nil {
		transportError(w, err)
		return nil
	}
	data, err := archive.Export(ctx, s.store, archive.Options{Settings: settings, Passphrase: passphrase, MihomoHome: s.geoDir()})
	if err != nil {
		transportError(w, err)
		return nil
	}
	if len(data) > MaxArchiveBytes {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "archive exceeds size limit")
		return nil
	}
	return data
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
	s.restoreBackup(w, r.Context(), input)
}

func (s *Server) restoreBackup(w http.ResponseWriter, ctx context.Context, input BackupImportRequest) {
	if !s.sessionAvailable(w) {
		return
	}

	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	if s.restorePending(w) {
		return
	}
	prepared, err := archive.PrepareRestore(input.Data, input.Passphrase)
	if err != nil {
		if errors.Is(err, archive.ErrBadPassphrase) {
			fail(w, http.StatusUnprocessableEntity, "BadPassphrase", "wrong passphrase or damaged backup")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "ArchiveRejected", "archive did not pass verification")
		return
	}
	// Fail before stopping the session or crossing the SQLite commit point.
	settings, _, err := decodeSettings(prepared.Settings())
	var target []byte
	if err == nil {
		target, err = encodeSettings(settings)
	}
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, "ArchiveRejected", "archive contains invalid portable settings")
		return
	}
	// The gate blocks new user commands until the restore finishes; one
	// accepted earlier may still be settling.
	if err := s.coordinator.Stop(ctx, "mimoxd-backup"); err != nil {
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
	before, err := encodeSettings(s.settings.snapshot())
	if err != nil {
		transportError(w, err)
		return
	}
	beforeEpoch, err := s.store.Epoch(ctx)
	if err != nil {
		transportError(w, err)
		return
	}
	journal := restoreJournal{
		Version:        1,
		BeforeEpoch:    beforeEpoch,
		BeforeSettings: before,
		TargetSettings: target,
		AndroidCache:   s.geoDir() == filepath.Join(s.store.DataDir(), "engine"),
	}
	if err := s.settings.writeJournal(journal); err != nil {
		fail(w, http.StatusInternalServerError, "RestoreJournalFailed", "could not record the restore")
		return
	}
	if crashed(w, "journaled") {
		return
	}
	committed, applyErr := prepared.Apply(ctx, s.store, archive.Options{
		MihomoHome: journal.cacheHome(s.store.DataDir()),
		// The staged names join the journal before any file is created,
		// so a crash at any point leaves nothing RecoverRestore misses.
		OnStage: func(stage archive.RestoreStage) error {
			journal.Stage = &stage
			return s.settings.writeJournal(journal)
		},
		CrashPoint: restoreCrashPoint,
	})
	if errors.Is(applyErr, archive.ErrSimulatedCrash) {
		fail(w, http.StatusServiceUnavailable, "TestCrash", applyErr.Error())
		return
	}
	if applyErr != nil && !committed && errors.Is(applyErr, archive.ErrStageSettleFailed) {
		// The catalog was not replaced but some files may not be back:
		// one more go from the journal, which removes it; failing that, the
		// journal stays for the next start and nothing may run meanwhile.
		if err := RecoverRestore(ctx, s.store, s.settings); err != nil {
			s.quarantine(w, "archive was not restored and its staged files could not be put back")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "RestoreFailed", "archive was not restored")
		return
	}
	if applyErr != nil && !committed {
		// Nothing changed: settings.json was never written.
		if err := s.settings.removeJournal(); err != nil {
			s.quarantine(w, "archive was not restored and the restore record could not be removed")
			return
		}
		fail(w, http.StatusUnprocessableEntity, "RestoreFailed", "archive was not restored")
		return
	}
	if crashed(w, "committed") {
		return
	}
	replaceErr := s.settings.replace(settings)
	if replaceErr == nil && crashed(w, "settings") {
		return
	}
	if replaceErr != nil || s.settings.removeJournal() != nil {
		// The catalog is committed. One more go from the journal, as the
		// next start would; failing that, nothing may run on this half.
		if err := RecoverRestore(ctx, s.store, s.settings); err != nil {
			s.quarantine(w, "the restored catalog is committed but its settings or restore record could not be finished")
			return
		}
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
