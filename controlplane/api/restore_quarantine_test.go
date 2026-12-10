package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func journalSum(t *testing.T, srv *Server) [32]byte {
	t.Helper()
	data, err := os.ReadFile(srv.settings.journalPath())
	if err != nil {
		t.Fatalf("restore journal: %v", err)
	}
	return sha256.Sum256(data)
}

// send returns the HTTP status and error code of one request.
func send(srv *Server, method, path string, payload any) (int, string) {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	var e Error
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	return rec.Code, e.Code
}

// assertQuarantined checks that everything but hello and shutdown is
// refused and that the restore journal is never touched.
func assertQuarantined(t *testing.T, srv *Server, backup []byte) {
	t.Helper()
	sum := journalSum(t, srv)
	var hello struct {
		RecoveryRequired string `json:"recoveryRequired"`
	}
	call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &hello)
	if hello.RecoveryRequired == "" {
		t.Error("hello does not report the quarantine")
	}
	start := session.Request{ClientID: "q", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: 1}}
	for _, c := range []struct {
		method, path string
		payload      any
	}{
		{http.MethodPost, "/v1/session/submit", start},
		{http.MethodGet, "/v1/session/inspect", nil},
		{http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: 1}},
		{http.MethodPost, "/v1/backup/export", BackupExportRequest{}},
		{http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}},
		{http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "new", Content: []byte(journalFixture)}},
		{http.MethodPut, "/v1/settings", json.RawMessage(`{"mixedPort":1090}`)},
		{http.MethodGet, "/v1/profiles", nil},
		{http.MethodPost, "/v1/migration/legacy", LegacyMigrationRequest{DBPath: filepath.Join(t.TempDir(), "legacy.db")}},
	} {
		if status, code := send(srv, c.method, c.path, c.payload); status != http.StatusServiceUnavailable || code != "RecoveryRequired" {
			t.Errorf("%s %s while quarantined: HTTP %d %s", c.method, c.path, status, code)
		}
	}
	if journalSum(t, srv) != sum {
		t.Fatal("the restore journal changed while quarantined")
	}
}

// DATA-07: the catalog is committed but settings.json cannot be written.
// The process stops serving until a restart finishes the restore.
func TestRestoreThatCannotWriteSettingsQuarantinesTheProcess(t *testing.T) {
	srv, store, backup, before := restoreFixture(t)
	shutdown := false
	srv.AllowShutdown(func() { shutdown = true })
	// settings.json becomes a directory: no write can replace it.
	path := srv.settings.path
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	var e Error
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, &e)
	if e.Code != "RecoveryRequired" {
		t.Fatalf("import = %+v", e)
	}
	assertQuarantined(t, srv, backup)
	if status, _ := send(srv, http.MethodPost, shutdownPath, nil); status != http.StatusAccepted || !shutdown {
		t.Fatalf("shutdown while quarantined: HTTP %d, called %v", status, shutdown)
	}

	// The fault is gone at the next start, which finishes the restore.
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	settings, err := restart(t, srv, store)
	if err != nil {
		t.Fatal(err)
	}
	assertRestoreState(t, store, settings, 21212, 1, before+1)
	if settings, err = restart(t, srv, store); err != nil {
		t.Fatal(err)
	}
	assertRestoreState(t, store, settings, 21212, 1, before+1)
}

// A restore record left on disk (here by a crash before the commit) is
// never replaced by a second import in the same process.
func TestImportNeverOverwritesAnUnfinishedRestoreRecord(t *testing.T) {
	srv, store, backup, before := restoreFixture(t)
	restoreCrashPoint = func(stage string) bool { return stage == "journaled" }
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, nil)
	restoreCrashPoint = nil
	sum := journalSum(t, srv)
	var e Error
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, &e)
	if e.Code != "RecoveryRequired" || journalSum(t, srv) != sum {
		t.Fatalf("second import = %+v; journal unchanged %v", e, journalSum(t, srv) == sum)
	}
	assertQuarantined(t, srv, backup)
	settings, err := restart(t, srv, store)
	if err != nil {
		t.Fatal(err)
	}
	assertRestoreState(t, store, settings, 23333, 2, before)
}
