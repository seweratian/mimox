package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

// restoreJournalName is the installation's record of a restore in progress
// (data contract §4, Switching). It lives beside settings.json; archives
// carry only catalog rows, the files they reference and the portable
// settings, so none exports or overwrites it.
const restoreJournalName = "restore-journal.json"

// Two settings snapshots plus bounded stage metadata.
const maxJournalBytes = 3 * maxSettingsBytes

// restoreJournal records both sides of a restore. The SQLite commit, which
// moves the catalog epoch past BeforeEpoch, is the single dividing line:
// before it the previous settings and files stand, after it the target
// ones do. Stage, once the restore named its files, says which; journals
// written before it existed have none.
type restoreJournal struct {
	Version        int                   `json:"version"`
	BeforeEpoch    int64                 `json:"beforeEpoch"`
	BeforeSettings json.RawMessage       `json:"beforeSettings"`
	TargetSettings json.RawMessage       `json:"targetSettings"`
	AndroidCache   bool                  `json:"androidCache,omitempty"`
	Stage          *archive.RestoreStage `json:"stage,omitempty"`
}

type recoveryError struct{ reason string }

func (e *recoveryError) Error() string { return "recovery required: " + e.reason }

func recoveryRequired(w http.ResponseWriter, reason string) {
	fail(w, http.StatusServiceUnavailable, "RecoveryRequired", reason+"; restart the daemon to finish the restore")
}

func (s *Server) recoveryReason() string {
	if reason := s.recovery.Load(); reason != nil {
		return *reason
	}
	return ""
}

// quarantine stops this process serving anything but hello and shutdown.
// The catalog, settings.json and the restore journal no longer agree, and
// only RecoverRestore at the next start may settle them: compiling,
// connecting, editing, exporting or restoring again would build on, or
// overwrite, the record it needs.
func (s *Server) quarantine(w http.ResponseWriter, reason string) {
	s.recovery.CompareAndSwap(nil, &reason)
	recoveryRequired(w, s.recoveryReason())
}

// restorePending refuses, inside the gate, an operation that would move
// the catalog epoch or replace the journal while a restore record is on
// disk: RecoverRestore decides by that epoch which side the record keeps.
func (s *Server) restorePending(w http.ResponseWriter) bool {
	if _, err := os.Lstat(s.settings.journalPath()); errors.Is(err, os.ErrNotExist) {
		return false
	}
	s.quarantine(w, "an unfinished restore record is on disk")
	return true
}

// restoreCrashPoint, when set by a test, ends a restore at the named stage
// as a killed process would: nothing after it runs.
var restoreCrashPoint func(stage string) bool

// A journal may select only the two fixed host directories. Older
// journals always used the default, including on Android.
func (j restoreJournal) cacheHome(root string) string {
	if j.AndroidCache {
		return filepath.Join(root, "engine")
	}
	return ""
}

func (s *Settings) journalPath() string {
	return filepath.Join(filepath.Dir(s.path), restoreJournalName)
}

func (s *Settings) writeJournal(j restoreJournal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("encode restore journal: %w", err)
	}
	if len(data)+1 > maxJournalBytes {
		return errors.New("restore journal exceeds size limit")
	}
	return localhost.WritePrivate(s.journalPath(), append(data, '\n'))
}

func (s *Settings) removeJournal() error {
	if err := os.Remove(s.journalPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove restore journal: %w", err)
	}
	return nil
}

// RecoverRestore finishes a restore that a crash interrupted. Run it after
// opening the store and settings and before the session or any listener
// serves: until it returns nil the data directory may hold a half restore.
// A damaged journal or an epoch older than the journal's is an error, and
// the journal is kept for a person to look at.
func RecoverRestore(ctx context.Context, store *catalog.Store, settings *Settings) error {
	path := settings.journalPath()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open restore journal: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxJournalBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return fmt.Errorf("read restore journal: %w", err)
	}
	if len(data) > maxJournalBytes {
		return errors.New("restore journal exceeds size limit")
	}
	var j restoreJournal
	if err := compiler.DecodeJSON(data, &j); err != nil {
		return fmt.Errorf("restore journal %s is damaged: %w", path, err)
	}
	if j.Version != 1 || j.BeforeSettings == nil || j.TargetSettings == nil {
		return fmt.Errorf("restore journal %s is damaged or from a newer version", path)
	}
	epoch, err := store.Epoch(ctx)
	if err != nil {
		return err
	}
	var keep json.RawMessage
	switch {
	case epoch == j.BeforeEpoch:
		keep = j.BeforeSettings // the catalog was never replaced
	case epoch > j.BeforeEpoch:
		keep = j.TargetSettings // the catalog was replaced; finish the settings
	default:
		return fmt.Errorf("restore journal %s expects catalog epoch %d or later, found %d", path, j.BeforeEpoch, epoch)
	}
	p, _, err := decodeSettings(keep)
	if err != nil {
		return fmt.Errorf("restore journal %s holds invalid settings: %w", path, err)
	}
	if j.Stage != nil {
		// The files follow the catalog: undone before the commit, finished after.
		if err := archive.RecoverStage(store.DataDir(), j.cacheHome(store.DataDir()), *j.Stage, epoch > j.BeforeEpoch); err != nil {
			return fmt.Errorf("restore journal %s: settle the restored files: %w", path, err)
		}
	}
	if err := settings.replace(p); err != nil {
		return err
	}
	return settings.removeJournal()
}
