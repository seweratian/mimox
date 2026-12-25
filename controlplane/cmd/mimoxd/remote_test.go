package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/capture"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/api/wire"
)

func pinnedClient(fingerprint string) *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || remote.Fingerprint(raw[0]) != fingerprint {
				return errors.New("certificate fingerprint mismatch")
			}
			return nil
		},
	}}}
}

func localJSON(t *testing.T, ctx context.Context, client *localhost.Client, method, path string, body, out any) int {
	t.Helper()
	res, err := client.Do(ctx, method, path, body)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode
}

func TestDaemonServesPinnedRemoteControlBesideItsPrivateEndpoint(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	args := []string{"--data-dir", dir, "--listen", "127.0.0.1:0", "--remote-listen", "127.0.0.1:0"}
	captureAdapter, err := capture.NewWithStore(dir, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runWithAdapters(ctx, args, io.Discard, captureAdapter, nil) }()
	var client *localhost.Client
	for deadline := time.Now().Add(5 * time.Second); client == nil; time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("daemon stopped at startup: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not start")
		}
		client, _ = localhost.Connect(dir)
	}
	defer client.Close()

	var status remote.Status
	if code := localJSON(t, ctx, client, http.MethodGet, "/v1/remote/status", nil, &status); code != http.StatusOK ||
		!status.Enabled || len(status.CertSHA256) != 64 || !strings.HasPrefix(status.Listen, "127.0.0.1:") {
		t.Fatalf("remote status %d %+v", code, status)
	}
	var issued wire.RemoteTokenResponse
	if code := localJSON(t, ctx, client, http.MethodPost, "/v1/remote/tokens", wire.RemoteTokenRequest{Name: "Phone", Role: "admin"}, &issued); code != http.StatusCreated {
		t.Fatalf("issue %d", code)
	}
	remoteDo := func(c *http.Client, method, path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, "https://"+status.Listen+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		return c.Do(req)
	}
	res, err := remoteDo(pinnedClient(status.CertSHA256), http.MethodGet, "/v1/hello")
	if err != nil {
		t.Fatal(err)
	}
	var hello struct {
		Remote     bool     `json:"remote"`
		Role       string   `json:"role"`
		Operations []string `json:"operations"`
	}
	err = json.NewDecoder(res.Body).Decode(&hello)
	res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || !hello.Remote || hello.Role != "admin" || slices.Contains(hello.Operations, "daemon.shutdown") {
		t.Fatalf("remote hello %d %+v %v", res.StatusCode, hello, err)
	}
	if _, err := remoteDo(pinnedClient(strings.Repeat("0", 64)), http.MethodGet, "/v1/hello"); err == nil {
		t.Fatal("a client pinning another certificate connected")
	}
	// Even an admin cannot stop the router's daemon remotely.
	res, err = remoteDo(pinnedClient(status.CertSHA256), http.MethodPost, "/v1/daemon/shutdown")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("remote shutdown %d", res.StatusCode)
	}
	select {
	case err := <-done:
		t.Fatalf("daemon stopped after a remote shutdown request: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	// The private endpoint still answers without TLS.
	if code := localJSON(t, ctx, client, http.MethodGet, "/v1/hello", nil, nil); code != http.StatusOK {
		t.Fatalf("local hello %d", code)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop")
	}
	// A restart keeps the certificate, so paired clients stay paired.
	_, again, err := remote.LoadOrCreateCert(filepath.Join(dir, "remote"), netip.MustParseAddr("127.0.0.1"), time.Now())
	if err != nil || again != status.CertSHA256 {
		t.Fatalf("certificate after restart %q, %v", again, err)
	}
}

func TestDaemonRefusesAnExposedRemoteListener(t *testing.T) {
	for _, args := range [][]string{
		{"--remote-listen", "0.0.0.0:8443"},
		{"--remote-listen", "8.8.8.8:8443"},
		{"--remote-allow-public"},
	} {
		dir := t.TempDir()
		err := run(t.Context(), append([]string{"--data-dir", dir, "--listen", "127.0.0.1:0", "--capture-mode", "none"}, args...), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "remote") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestGatewayKeepsTheRemotePortDirect(t *testing.T) {
	flags := flag.NewFlagSet("mimoxd", flag.ContinueOnError)
	g := addGatewayFlags(flags)
	if err := flags.Parse([]string{"--gateway-lan", "192.168.1.0/24"}); err != nil {
		t.Fatal(err)
	}
	g.remotePort = 8443
	spec, err := g.spec()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(spec.ManagementPorts, 8443) || !slices.Contains(spec.ManagementPorts, 22) {
		t.Fatalf("management ports %v", spec.ManagementPorts)
	}
	g.remotePort = 0
	spec, err = g.spec()
	if err != nil || slices.Contains(spec.ManagementPorts, 8443) {
		t.Fatalf("management ports without remote %v, %v", spec.ManagementPorts, err)
	}
}
