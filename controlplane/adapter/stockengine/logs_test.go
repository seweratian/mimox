package stockengine

import (
	"context"
	"fmt"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogStreamPrivateController(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" || r.URL.RequestURI() != "/logs?level=info" {
			t.Error("unauthenticated or wrong log route")
			w.WriteHeader(403)
			return
		}
		fmt.Fprintln(w, `{"type":"warning","payload":"fixture"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c := shared.TCPController(session.Deployment{ControllerAddr: strings.TrimPrefix(srv.URL, "http://"), ControllerSecret: "test"})
	seen := false
	err := c.StreamLogs(ctx, func(level, msg string) { seen = level == "warning" && msg == "fixture"; cancel() })
	if !seen || err == nil || ctx.Err() != context.Canceled {
		t.Fatalf("stream %v %v", seen, err)
	}
}

func TestInstalledVersionsDoesNotExecuteUnknownFiles(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "fixture.exe")
	if err := os.WriteFile(name, []byte("unapproved"), 0700); err != nil {
		t.Fatal(err)
	}
	a, err := New(dir, name, filepath.Join(dir, "not-installed.exe"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result := a.InstalledVersions()
		if result["mihomo"] != "unverified" || result["xray"] != "missing" {
			t.Fatalf("version attribution %+v", result)
		}
	}
}
