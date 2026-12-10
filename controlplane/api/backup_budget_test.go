package api

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"runtime"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// costlyBackup is a MIMOXBK1 header asking Argon2id for 1 GiB, 16 passes
// and 16 lanes, followed by junk: a few dozen bytes anyone can send.
func costlyBackup() []byte {
	b := make([]byte, 45+64)
	copy(b, "MIMOXBK1")
	binary.BigEndian.PutUint32(b[8:], 16)
	binary.BigEndian.PutUint32(b[12:], 1024*1024)
	b[16] = 16
	return b
}

func TestImportRefusesACostlyBackupHeaderAtOnce(t *testing.T) {
	f := newRemoteFixture(t)
	setCoordinator(t, f.srv, f.srv.store, &testDriver{}, session.State{})
	body, err := json.Marshal(BackupImportRequest{Data: costlyBackup(), Passphrase: "x"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, send func() (int, []byte)) {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			start := time.Now()
			code, out := send()
			took := time.Since(start)
			runtime.ReadMemStats(&after)
			var e Error
			_ = json.Unmarshal(out, &e)
			if code != http.StatusUnprocessableEntity || e.Code != "ArchiveRejected" {
				t.Fatalf("HTTP %d %s", code, out)
			}
			if grew := after.TotalAlloc - before.TotalAlloc; grew > 16<<20 || took > time.Second {
				t.Fatalf("refusal allocated %d bytes in %s", grew, took)
			}
		})
	}
	check("remote admin", func() (int, []byte) {
		rec := f.do("POST", "/v1/backup/import", string(body), f.secrets["admin"], "192.168.1.20")
		return rec.Code, rec.Body.Bytes()
	})
	check("local", func() (int, []byte) {
		out := call(t, f.srv, http.MethodPost, "/v1/backup/import", BackupImportRequest{Data: costlyBackup(), Passphrase: "x"}, http.StatusUnprocessableEntity, nil)
		return http.StatusUnprocessableEntity, out
	})
}
