package api

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

const journalFixture = `proxies:
  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
proxy-groups:
  - {name: Group, type: select, proxies: [Fixture, DIRECT]}
rules: ["MATCH,Group"]
`

// restoreFixture returns a server whose archive holds one profile and port
// 21212, while the live state has two profiles and port 23333. Each
// atExport, when given, runs on the data directory just before the export
// and again, with false, just after it.
func restoreFixture(t *testing.T, atExport ...func(dataDir string, before bool)) (srv *Server, store *catalog.Store, backup []byte, beforeEpoch int64) {
	t.Helper()
	srv, store = testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	setPort := func(port int) {
		p, err := decodePreferences(catalog.Config{"managed": catalog.Config{"mixedPort": port}})
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.settings.replace(p); err != nil {
			t.Fatal(err)
		}
	}
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "archived", Content: []byte(journalFixture)}, http.StatusCreated, nil)
	setPort(21212)
	for _, f := range atExport {
		f(store.DataDir(), true)
	}
	backup = call(t, srv, http.MethodPost, "/v1/backup/export", BackupExportRequest{}, http.StatusOK, nil)
	for _, f := range atExport {
		f(store.DataDir(), false)
	}
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "later", Content: []byte(journalFixture)}, http.StatusCreated, nil)
	setPort(23333)
	epoch, err := store.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return srv, store, backup, epoch
}

// restart reopens the settings as a new process would and runs recovery.
func restart(t *testing.T, srv *Server, store *catalog.Store) (*Settings, error) {
	t.Helper()
	settings, err := OpenSettings(filepath.Dir(srv.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	return settings, RecoverRestore(t.Context(), store, settings)
}

func assertRestoreState(t *testing.T, store *catalog.Store, settings *Settings, port int, profiles int64, epoch int64) {
	t.Helper()
	if got := settings.snapshot().managed.MixedPort; got != port {
		t.Errorf("settings in memory: port %d, want %d", got, port)
	}
	onDisk, err := OpenSettings(filepath.Dir(settings.path))
	if err != nil {
		t.Fatal(err)
	}
	if got := onDisk.snapshot().managed.MixedPort; got != port {
		t.Errorf("settings.json: port %d, want %d", got, port)
	}
	counts, err := archive.CountPortableData(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	if counts["profiles"] != profiles {
		t.Errorf("catalog has %d profiles, want %d", counts["profiles"], profiles)
	}
	if got, err := store.Epoch(t.Context()); err != nil || got != epoch {
		t.Errorf("catalog epoch %d (%v), want %d", got, err, epoch)
	}
	if _, err := os.Stat(settings.journalPath()); !os.IsNotExist(err) {
		t.Errorf("restore journal left behind: %v", err)
	}
}

// DATA-07: a restore killed at each stage restarts as the whole previous
// state or the whole restored one.
func TestRestoreCrashRecoversWholeState(t *testing.T) {
	for _, c := range []struct {
		stage    string
		port     int
		profiles int64
		advanced bool
	}{
		{"journaled", 23333, 2, false}, // before the SQLite commit
		{"committed", 21212, 1, true},  // after it, before settings.json
		{"settings", 21212, 1, true},   // after settings.json, before the journal is removed
	} {
		t.Run(c.stage, func(t *testing.T) {
			srv, store, backup, before := restoreFixture(t)
			restoreCrashPoint = func(stage string) bool { return stage == c.stage }
			t.Cleanup(func() { restoreCrashPoint = nil })
			var crash Error
			call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusServiceUnavailable, &crash)
			if crash.Code != "TestCrash" {
				t.Fatalf("restore did not stop at %s: %+v", c.stage, crash)
			}
			if _, err := os.Stat(srv.settings.journalPath()); err != nil {
				t.Fatalf("no restore journal at the crash: %v", err)
			}
			settings, err := restart(t, srv, store)
			if err != nil {
				t.Fatal(err)
			}
			want := before
			if c.advanced {
				want = before + 1
			}
			assertRestoreState(t, store, settings, c.port, c.profiles, want)
			// Recovery is idempotent: a second start changes nothing.
			if settings, err = restart(t, srv, store); err != nil {
				t.Fatal(err)
			}
			assertRestoreState(t, store, settings, c.port, c.profiles, want)
		})
	}
}

func TestRestoreWithoutCrashLeavesNoJournal(t *testing.T) {
	srv, store, backup, before := restoreFixture(t)
	call(t, srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: backup}, http.StatusOK, nil)
	assertRestoreState(t, store, srv.settings, 21212, 1, before+1)
}

func TestRecoverRestoreRefusesAnUnknownState(t *testing.T) {
	for name, journal := range map[string]string{
		"damaged":      `{"version":1,"beforeEpoch":`,
		"newer":        `{"version":2,"beforeEpoch":0,"beforeSettings":{},"targetSettings":{}}`,
		"incomplete":   `{"version":1,"beforeEpoch":0}`,
		"epoch behind": `{"version":1,"beforeEpoch":99,"beforeSettings":{},"targetSettings":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, store := testAPI(t)
			path := srv.settings.journalPath()
			if err := os.WriteFile(path, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := restart(t, srv, store); err == nil {
				t.Fatal("recovery accepted an unknown restore state")
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("the journal was not kept for inspection: %v", err)
			}
		})
	}
}

func TestRestoreJournalIsNeverExported(t *testing.T) {
	srv, store := testAPI(t)
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "sample", Content: []byte(journalFixture)}, http.StatusCreated, nil)
	counts, err := archive.CountPortableData(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.settings.writeJournal(restoreJournal{Version: 1, BeforeSettings: catalog.Config{}, TargetSettings: catalog.Config{}}); err != nil {
		t.Fatal(err)
	}
	after, err := archive.CountPortableData(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	for table, n := range after {
		if counts[table] != n || strings.Contains(table, "restore") {
			t.Fatalf("the journal changed the portable data: %v -> %v", counts, after)
		}
	}
	data, err := archive.Export(t.Context(), store, archive.Options{Settings: catalog.Config{}})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "restore-journal") {
			t.Fatalf("archive contains %s", f.Name)
		}
	}
	if len(zr.File) == 0 {
		t.Fatal("empty archive")
	}
}

func TestOversizedRestoreRejectedBeforeCommit(t *testing.T) {
	srv, store, _, epoch := restoreFixture(t)
	b, err := archive.Export(t.Context(), store, archive.Options{Settings: map[string]any{"opaque": strings.Repeat("x", maxSettingsBytes)}})
	if err != nil {
		t.Fatal(err)
	}
	call(t, srv, "POST", "/v1/backup/import", BackupImportRequest{Data: b}, 422, nil)
	assertRestoreState(t, store, srv.settings, 23333, 2, epoch)
}

func TestManagedSettingsReplaceFlatMaps(t *testing.T) {
	p, err := decodePreferences(catalog.Config{"adv.json": `{"old":true}`, "dns.yaml": "old: true", "managed": catalog.Config{"advanced": catalog.Config{}, "dns": catalog.Config{"enable": true}}})
	if err != nil || len(p.managed.Advanced) != 0 || len(p.managed.DNS) != 1 || p.managed.DNS["enable"] != true {
		t.Fatalf("flat settings leaked into replacement: %+v %v", p.managed, err)
	}
}
