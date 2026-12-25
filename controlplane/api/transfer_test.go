package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOnlyTransfersHaveNoTotalLimit(t *testing.T) {
	srv, _ := testAPI(t)
	limited := map[string]bool{}
	for key, r := range srv.routes {
		r.serve = func(_ http.ResponseWriter, req *http.Request) {
			_, limited[r.operation] = req.Context().Deadline()
		}
		srv.routes[key] = r
	}
	for _, path := range []string{"/v1/geodata/update", "/v1/update/download", "/v1/webdav/upload", "/v1/webdav/restore", "/v1/update/check"} {
		srv.dispatch(httptest.NewRecorder(), httptest.NewRequest("POST", path, nil))
	}
	for name := range transferOperations {
		if got, ok := limited[name]; !ok || got {
			t.Errorf("%s: called %v, limited %v", name, ok, got)
		}
	}
	if !limited["update.check"] {
		t.Error("an ordinary request lost its limit")
	}
}

func TestIdleConnEndsOnlyAStall(t *testing.T) {
	const idle = 300 * time.Millisecond
	near, far := net.Pipe()
	defer far.Close()
	conn, err := idleDial(func(context.Context, string, string) (net.Conn, error) { return near, nil })(t.Context(), "tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := conn.(idleConn)
	c.idle = idle

	// A slow upload outlasts the limit, and so does the read for its answer.
	answer := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		answer <- err
	}()
	for range 6 {
		time.Sleep(idle / 3)
		go far.Read(make([]byte, 1))
		if _, err := c.Write([]byte{1}); err != nil {
			t.Fatalf("a moving upload was ended: %v", err)
		}
	}
	far.Write([]byte{1})
	if err := <-answer; err != nil {
		t.Fatalf("the answer to a slow upload was given up: %v", err)
	}

	start := time.Now()
	if _, err := c.Read(make([]byte, 1)); err == nil || time.Since(start) < idle {
		t.Fatalf("a stall ended with %v after %s", err, time.Since(start))
	}
}
