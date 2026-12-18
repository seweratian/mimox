package main

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

func TestCLINodeCommands(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, _, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(body)
		answer := "{}"
		if r.URL.Path == "/v1/compile/preview" {
			answer = `{"planId":"p1","nodes":[{"name":"A","id":"7","country":"JP","city":"Tokyo","lat":35.7,"lon":139.7}]}`
		}
		_, _ = io.WriteString(w, answer)
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(listener); close(done) }()
	t.Cleanup(func() { _ = server.Close(); <-done })

	var out bytes.Buffer
	for command, want := range map[string]string{
		"profile solo 3 7":                `POST /v1/profiles/update {"profileId":"3","soloNode":"7"}`,
		"profile solo 3 off":              `POST /v1/profiles/update {"profileId":"3","soloNode":null}`,
		"node place 7 auto":               `POST /v1/nodes/place {"nodeId":"7","place":null}`,
		"node place 7 JP":                 `POST /v1/nodes/place {"nodeId":"7","place":{"country":"JP"}}`,
		"node place 7 BR Rio -22.9 -43.2": `POST /v1/nodes/place {"nodeId":"7","place":{"city":"Rio","country":"BR","lat":-22.9,"lon":-43.2}}`,
		"node locate 3 7":                 `POST /v1/nodes/location {"mode":"exit","nodeId":"7","profileId":"3","refresh":false}`,
		"node locate 3 7 --refresh":       `POST /v1/nodes/location {"mode":"exit","nodeId":"7","profileId":"3","refresh":true}`,
		"node try-xray 3 7":               `POST /v1/nodes/try-xray {"nodeId":"7","profileId":"3"}`,
		"profile solo 3":                  "",
		"profile solo 3 0":                "",
		"node place 7 JP Tokyo":           "",
		"node place 7 JP Tokyo north 139": "",
		"node locate 3 7 --force":         "",
		"node try-xray 3 7 --refresh":     "",
	} {
		got = ""
		err := run(t.Context(), append([]string{"--data-dir", dir}, strings.Fields(command)...), &out, io.Discard)
		if strings.TrimSpace(got) != want || (err == nil) != (want != "") {
			t.Errorf("%s sent %q, %v", command, got, err)
		}
	}

	// The panel marks the cities: they must get through.
	out.Reset()
	if err := run(t.Context(), []string{"--data-dir", dir, "profile", "groups", "3"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"city":"Tokyo","lat":35.7,"lon":139.7`) {
		t.Fatalf("profile groups printed %s", out.String())
	}
}
