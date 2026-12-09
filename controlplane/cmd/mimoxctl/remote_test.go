package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
)

// The remote commands run against the real local API and token store.
func TestCLIRemoteStatusPairTokensAndRevoke(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	settings, err := api.OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := remote.OpenTokens(filepath.Join(dir, "remote"))
	if err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("ef", 32)
	product := api.New(store, nil, settings, token)
	product.EnableRemoteAdmin(tokens, remote.Status{Enabled: true, Listen: "192.168.1.1:8443", CertSHA256: fp, Name: "OpenWrt"})
	server := &http.Server{Handler: product}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	ctl := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"--data-dir", dir}, args...), &out, &bytes.Buffer{})
		return out.String(), err
	}
	out, err := ctl("remote", "status")
	if err != nil || !strings.Contains(out, "remote control: on") || !strings.Contains(out, fp) || !strings.Contains(out, "tokens: 0") {
		t.Fatalf("status: %q %v", out, err)
	}
	link, err := ctl("remote", "pair", "--role", "operator", "--name", "Phone")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "mimox" || u.Host != "remote" {
		t.Fatalf("pair link %q %v", link, err)
	}
	q := u.Query()
	if q.Get("addr") != "192.168.1.1:8443" || q.Get("fp") != fp || q.Get("name") != "OpenWrt" || q.Get("token") == "" {
		t.Fatalf("pair link query %v", q)
	}
	if info, ok := tokens.Authenticate(q.Get("token")); !ok || info.Role != remote.Operator || info.Name != "Phone" {
		t.Fatalf("the link's token is not an operator token: %+v %v", info, ok)
	}
	var paired struct{ ID, Addr, Link, Role string }
	out, err = ctl("remote", "pair", "--role", "readonly", "--addr", "router.lan:8443", "--json")
	if err != nil || json.Unmarshal([]byte(out), &paired) != nil || paired.Addr != "router.lan:8443" ||
		!strings.Contains(paired.Link, "addr=router.lan%3A8443") || paired.Role != "readonly" {
		t.Fatalf("pair --json: %q %v", out, err)
	}
	out, err = ctl("remote", "tokens")
	if err != nil || strings.Count(out, "\n") != 2 || !strings.Contains(out, paired.ID) || strings.Contains(out, q.Get("token")) {
		t.Fatalf("tokens: %q %v", out, err)
	}
	if _, err := ctl("remote", "revoke", paired.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ctl("remote", "revoke", paired.ID); err == nil || !strings.Contains(err.Error(), "NotFound") {
		t.Fatalf("revoking twice: %v", err)
	}
	out, err = ctl("remote", "tokens", "--json")
	if err != nil || strings.Contains(out, paired.ID) {
		t.Fatalf("tokens after revoke: %q %v", out, err)
	}
	for _, bad := range [][]string{
		{"remote", "pair", "--role", "root"},
		{"remote", "pair"},
		{"remote", "pair", "--role", "admin", "--addr", "no-port"},
		{"remote", "revoke", "../x"},
		{"remote", "status", "extra"},
	} {
		if _, err := ctl(bad...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestCLIRemotePairNeedsAnAddressForAWildcardListener(t *testing.T) {
	dir := t.TempDir()
	owner, err := localhost.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	listener, token, err := owner.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/remote/tokens" {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"0a","role":"admin","token":"t","certSha256":"` + strings.Repeat("1", 64) + `","listen":"0.0.0.0:8443"}`))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	var out bytes.Buffer
	err = run(t.Context(), []string{"--data-dir", dir, "remote", "pair", "--role", "admin"}, &out, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--addr") {
		t.Fatalf("pair on a wildcard listener: %v (%q)", err, out.String())
	}
}
