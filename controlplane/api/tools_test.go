package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestProbePreferences(t *testing.T) {
	srv, _ := testAPI(t)
	var view productSettings
	call(t, srv, "GET", "/v1/settings", nil, 200, &view)
	if view.DelayTimeoutMS != 5000 || view.DelayConcurrency != 8 || view.DelayTestURL == "" {
		t.Fatalf("defaults %+v", view)
	}
	for _, bad := range []string{`{"delayTestUrl":"file:///private"}`, `{"delayTestUrl":"https://a:b@host"}`, `{"delayTimeoutMs":15001}`, `{"delayConcurrency":65}`, `{"delayConcurrency":0}`, `{"delayConcurrency":null}`, `{"delayTestUrl":""}`} {
		call(t, srv, "PUT", "/v1/settings", json.RawMessage(bad), 400, nil)
	}
	call(t, srv, "PUT", "/v1/settings", map[string]any{"delayTestUrl": "https://fixture.invalid/ping", "delayTimeoutMs": 600, "delayConcurrency": 1}, 200, &view)
	call(t, srv, "PUT", "/v1/settings", map[string]any{"mode": "global"}, 200, nil)
	loaded, err := OpenSettings(filepath.Dir(srv.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	flat, err := loaded.snapshot().export()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := decodePreferences(flat)
	if err != nil {
		t.Fatal(err)
	}
	p := restored.managed
	if p.DelayTimeoutMS != 600 || p.DelayConcurrency != 1 || p.DelayTestURL != "https://fixture.invalid/ping" || p.Mode != "global" {
		t.Fatalf("not restored %+v", p)
	}
	legacy, err := decodePreferences(catalog.Config{"test.timeout": 30000, "test.url": "invalid"})
	if err != nil || legacy.managed.DelayTimeoutMS != 15000 || legacy.managed.DelayTestURL != defaultProductSettings().DelayTestURL {
		t.Fatalf("legacy %v", err)
	}
}

const privateFixture = `proxies:
  - {name: secretNode, type: socks5, server: 8.8.8.8, port: 1080, username: secretUser, password: secretPassword}
  - {name: other, type: socks5, server: "2001:db8::10", port: 1080}
proxy-groups:
  - {name: Main, type: select, proxies: [secretNode]}
rules:
  - DOMAIN,secretDomain.test,Main
  - MATCH,Main
`

func TestDiagnosticFailureAllowlist(t *testing.T) {
	for _, reason := range []string{"proxy[12]", "dns-config", "relay-unsupported", "unknown"} {
		f := session.Fault{Code: "DeployFailed", Stage: "preflight", Message: "mihomo configuration check: " + reason + ": secret"}
		d := diagnosticFailure(&f)
		if d["engine"] != "mihomo" || d["reason"] != reason || d["stage"] != "preflight" || len(d) != 4 {
			t.Fatal(d)
		}
	}
	if d := diagnosticFailure(&session.Fault{Code: "secret", Stage: "secret", Message: "secret"}); len(d) != 0 {
		t.Fatal(d)
	}
}

func TestRawAndDiagnosticPrivacy(t *testing.T) {
	srv, _ := testAPI(t)
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "secretProfile", Content: []byte(privateFixture)}, 201, nil)
	call(t, srv, "PUT", "/v1/settings", map[string]any{"lanPassword": "secretLan", "advanced": map[string]any{"secretHeader": "secretValue"}}, 200, nil)
	path := "/v1/compile/raw?profileId=1"
	for _, bad := range []string{"/v1/compile/raw", path + "&profileId=2", path + "&redact=0", path + "&redact=false&redact=true", path + "&unknown=false"} {
		call(t, srv, "GET", bad, nil, 400, nil)
	}
	raw := call(t, srv, "GET", path+"&redact=false", nil, 200, nil)
	if !bytes.Contains(raw, []byte("secretPassword")) {
		t.Fatal("missing compiled configuration")
	}
	safe := call(t, srv, "GET", path, nil, 200, nil)
	if !bytes.Contains(safe, []byte("***")) {
		t.Fatal("missing masked structure")
	}
	archive := call(t, srv, "POST", "/v1/diagnostics/export", struct{}{}, 200, nil)
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "diagnostics.json" {
		t.Fatalf("archive %v", err)
	}
	f, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	body, err := io.ReadAll(f)
	if err != nil || !json.Valid(body) {
		t.Fatal("invalid diagnostics")
	}
	for _, s := range []string{"secretNode", "secretProfile", "secretUser", "secretPassword", "secretHeader", "secretValue", "secretDomain", "secretLan", "8.8.8.8", "2001:db8", "test-token"} {
		if bytes.Contains(body, []byte(s)) || bytes.Contains(safe, []byte(s)) {
			t.Errorf("private data escaped: %s", s)
		}
	}
	data := string(call(t, srv, "GET", "/v1/profiles/detail?profileId=1", nil, 200, nil))
	if !strings.Contains(data, `"ipFamily":"v4"`) || !strings.Contains(data, `"ipFamily":"v6"`) || strings.Contains(data, "8.8.8.8") {
		t.Fatal("unexpected IP summary")
	}
	call(t, srv, "GET", "/v1/dns_guard/status?nodeId=1&probe=true", nil, 200, nil)
	call(t, srv, "POST", "/v1/nodes/location", map[string]string{"nodeId": "1"}, 409, nil)
}

func TestDNSGuardEvidence(t *testing.T) {
	ip := func(s string) []netip.Addr { return []netip.Addr{netip.MustParseAddr(s)} }
	ref := ip("1.1.1.1")
	for host, want := range map[string]string{"198.18.0.1": "fake_ip", "10.1.1.1": "suspected_hijack", "1.1.1.1": "consistent", "8.8.8.8": "different"} {
		if got := dnsVerdict(ip(host), ref); got != want {
			t.Fatalf("%s: %s", host, got)
		}
	}
	if dnsVerdict(nil, ref) != "system_failed" || dnsVerdict(ref, nil) != "inconclusive" {
		t.Fatal("missing evidence")
	}
	for _, h := range []string{"localhost", "x.lan", "a.b/", "user@x.org", "x.local", "a..org"} {
		if publicDomain(h) {
			t.Fatalf("accepted %q", h)
		}
	}
}

type logsStub struct {
	probeStub
	sent chan struct{}
}

func (f logsStub) StreamLogs(ctx context.Context, id string, emit func(string, string)) error {
	for range 299 {
		emit("info", "event")
	}
	emit("warning", `[Provider] P pull error: Get "https://alice:p4ss-word@sub.example.com/x?token=abc123def": EOF`)
	close(f.sent)
	<-ctx.Done()
	return ctx.Err()
}
func TestLogsAndConfiguredProbe(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	stub := logsStub{probeStub{delay: func(_ context.Context, id, name, target string, timeout time.Duration) (int, error) {
		if target != "https://fixture.invalid" || timeout != 600*time.Millisecond {
			t.Errorf("unexpected probe %v %v", target, timeout)
		}
		return 45, nil
	}}, make(chan struct{})}
	srv.runtime = stub
	call(t, srv, "GET", "/v1/session/logs", nil, 409, nil)
	call(t, srv, "GET", "/v1/session/logs?after=-1", nil, 400, nil)
	call(t, srv, "PUT", "/v1/settings", map[string]any{"delayTestUrl": "https://fixture.invalid", "delayTimeoutMs": 600, "delayConcurrency": 1}, 200, nil)
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "source", Content: []byte(privateFixture)}, 201, nil)
	req := session.Request{ClientID: "log-test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: 1}}
	call(t, srv, "POST", "/v1/session/submit", req, 202, nil)
	if getTerminal(t, srv, req).Status != session.Succeeded {
		t.Fatal("could not start")
	}
	call(t, srv, "POST", "/v1/session/delay", DelayRequest{Name: "Main"}, 200, nil)
	srv.probes.Store(1)
	call(t, srv, "POST", "/v1/session/delay", DelayRequest{Name: "Main"}, 429, nil)
	call(t, srv, "GET", "/v1/session/logs", nil, 200, nil)
	defer srv.logs.cancel()
	select {
	case <-stub.sent:
	case <-time.After(time.Second):
		t.Fatal("no logs")
	}
	var page struct {
		Entries []logEvent
		Reset   bool
		Next    string
	}
	call(t, srv, "GET", "/v1/session/logs?after=1", nil, 200, &page)
	if len(page.Entries) != 256 || !page.Reset || page.Next != "300" {
		t.Fatal("ring bound")
	}
	call(t, srv, "GET", "/v1/session/logs?after=299", nil, 200, &page)
	if len(page.Entries) != 1 || page.Reset || page.Entries[0].Seq != 300 {
		t.Fatal("bad cursor")
	}
	if msg := page.Entries[0].Message; strings.Contains(msg, "p4ss-word") || strings.Contains(msg, "abc123def") || !strings.Contains(msg, "sub.example.com/<redacted>") {
		t.Fatalf("log entry not sanitized: %q", msg)
	}
}
