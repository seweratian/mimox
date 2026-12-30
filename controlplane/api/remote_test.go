package api

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/remote"
)

type remoteFixture struct {
	srv     *Server
	handler http.Handler
	tokens  *remote.Tokens
	secrets map[remote.Role]string
	ids     map[remote.Role]string
}

func newRemoteFixture(t *testing.T) remoteFixture {
	t.Helper()
	srv, _ := testAPI(t)
	srv.AllowShutdown(func() { t.Error("a remote request shut the daemon down") })
	tokens, err := remote.OpenTokens(filepath.Join(t.TempDir(), "remote"))
	if err != nil {
		t.Fatal(err)
	}
	srv.EnableRemoteAdmin(tokens, remote.Status{Enabled: true, Listen: "192.168.1.1:8443", CertSHA256: strings.Repeat("ab", 32), Name: "router"})
	f := remoteFixture{srv: srv, handler: srv.RemoteHandler(tokens, remote.NewLimiter()), tokens: tokens,
		secrets: map[remote.Role]string{}, ids: map[remote.Role]string{}}
	for _, role := range []remote.Role{remote.Readonly, remote.Operator, remote.Admin} {
		info, secret, err := tokens.Issue(string(role), role, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		f.secrets[role], f.ids[role] = secret, info.ID
	}
	return f
}

func (f remoteFixture) do(method, path, body, token, peer string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	r.RemoteAddr = peer + ":40000"
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, r)
	return rec
}

// The expected matrix is written out here rather than derived from the
// tables it checks. "" means never remotely, whatever the role.
func TestRemoteRolesGateEveryRoute(t *testing.T) {
	f := newRemoteFixture(t)
	f.srv.routes["GET /v1/apps/scan"] = route{serve: func(http.ResponseWriter, *http.Request) { t.Fatal("remote scan reached handler") }}
	cases := []struct {
		method, path, body string
		least              remote.Role
	}{
		{"GET", "/v1/proxifier-rules", "", remote.Operator},
		{"POST", "/v1/proxifier-rules/upsert", "{}", remote.Admin},
		{"POST", "/v1/proxifier-rules/delete", "{}", remote.Admin},
		{"PUT", "/v1/proxifier-rules/order", "{}", remote.Admin},
		{"GET", "/v1/rules", "", remote.Readonly},
		{"POST", "/v1/rules/upsert", "{}", remote.Admin},
		{"POST", "/v1/rules/delete", "{}", remote.Admin},
		{"PUT", "/v1/rules/order", "{}", remote.Admin},
		{"GET", "/v1/additions?profileId=1", "", remote.Readonly},
		{"POST", "/v1/additions/add", "{}", remote.Admin},
		{"POST", "/v1/additions/delete", "{}", remote.Admin},
		{"GET", "/v1/apps/scan", "", ""},
		{"GET", "/v1/compile/raw?profileId=1&redact=false", "", remote.Admin},
		{"POST", "/v1/diagnostics/export", "{}", remote.Admin},
		{"GET", "/v1/session/logs", "", remote.Admin},
		{"GET", "/v1/system/versions", "", remote.Readonly},
		{"GET", "/v1/geodata/status", "", remote.Readonly},
		{"POST", "/v1/geodata/update", `{"name":"invalid"}`, remote.Admin},
		{"GET", "/v1/dns_guard/status", "", remote.Admin},
		{"GET", "/v1/nodes/location", "", remote.Admin},
		{"POST", "/v1/nodes/location", "{}", remote.Admin},
		{"GET", "/v1/hello", "", remote.Readonly},
		{"GET", "/v1/profiles", "", remote.Readonly},
		{"GET", "/v1/profiles/detail?profileId=1", "", remote.Readonly},
		{"GET", "/v1/settings", "", remote.Readonly},
		{"GET", "/v1/settings/dns", "", remote.Readonly},
		{"GET", "/v1/session/inspect", "", remote.Readonly},
		{"GET", "/v1/session/watch", "", remote.Readonly},
		{"POST", "/v1/session/result", `{}`, remote.Readonly},
		{"GET", "/v1/session/proxies", "", remote.Readonly},
		{"GET", "/v1/session/connections", "", remote.Readonly},
		{"GET", "/v1/session/traffic", "", remote.Readonly},
		{"GET", "/v1/session/rules", "", remote.Readonly},
		{"GET", "/v1/session/rule-providers", "", remote.Readonly},
		{"POST", "/v1/session/rule-providers/update", `{}`, remote.Operator},
		{"POST", "/v1/library/provider-node", `{}`, remote.Admin},
		{"POST", "/v1/session/dns/query", `{}`, remote.Operator},

		{"POST", "/v1/session/submit", `{"command":"start"}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"switch"}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"select"}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"stop"}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"start","payload":{"profileId":"1","privileged":{"mode":"off"}}}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"setSystemProxy"}`, remote.Operator},
		{"POST", "/v1/session/submit", `{"command":"repairSystemProxy"}`, remote.Operator},
		{"POST", "/v1/session/delay", `{}`, remote.Operator},
		{"GET", "/v1/session/memory", "", remote.Readonly},
		{"GET", "/v1/traffic/days", "", remote.Readonly},
		{"POST", "/v1/session/mode", `{}`, remote.Operator},
		{"DELETE", "/v1/session/connections", "", remote.Operator},
		{"DELETE", "/v1/session/connections/abc", "", remote.Operator},
		{"POST", "/v1/profiles/refresh", `{}`, remote.Operator},
		{"POST", "/v1/selections/set", `{}`, remote.Operator},
		{"POST", "/v1/selections/exit", `{}`, remote.Operator},

		{"POST", "/v1/session/submit", `{"command":"set_privileged"}`, remote.Admin},
		// An operator cannot reach a privileged takeover through start or switch.
		{"POST", "/v1/session/submit", `{"command":"start","payload":{"profileId":"1","privileged":{"mode":"tun"}}}`, remote.Admin},
		{"POST", "/v1/session/submit", `{"command":"switch","payload":{"profileId":"1","privileged":{"mode":"process"}}}`, remote.Admin},
		{"POST", "/v1/profiles/import", `{}`, remote.Admin},
		{"POST", "/v1/profiles/update", `{}`, remote.Admin},
		{"POST", "/v1/profiles/delete", `{}`, remote.Admin},
		{"POST", "/v1/compile/preview", `{}`, remote.Admin},
		{"POST", "/v1/profiles/yaml", `{}`, remote.Admin},
		{"POST", "/v1/profiles/yaml/save", `{}`, remote.Admin},
		{"POST", "/v1/profiles/migrate-relay/preview", `{}`, remote.Admin},
		{"POST", "/v1/profiles/migrate-relay/save", `{}`, remote.Admin},
		{"PUT", "/v1/settings", `{}`, remote.Admin},
		{"POST", "/v1/nodes/update", `{}`, remote.Admin},
		{"POST", "/v1/nodes/try-xray", `{}`, remote.Admin},
		{"POST", "/v1/nodes/place", `{}`, remote.Admin},
		{"GET", "/v1/session/udp-health", "", ""},
		{"POST", "/v1/overrides/content", `{"id":"1"}`, ""},
		{"POST", "/v1/overrides/upsert", `{}`, remote.Admin},
		{"POST", "/v1/overrides/test", `{}`, remote.Admin},
		{"POST", "/v1/overrides/delete", `{}`, remote.Admin},
		{"POST", "/v1/borrow/set", `{}`, remote.Admin},
		{"POST", "/v1/webdav/test", `{}`, remote.Admin},
		{"POST", "/v1/webdav/list", `{}`, remote.Admin},
		{"POST", "/v1/webdav/upload", `{}`, remote.Admin},
		{"POST", "/v1/webdav/restore", `{}`, remote.Admin},
		{"POST", "/v1/update/check", `{}`, remote.Admin},
		{"POST", "/v1/update/download", `{}`, remote.Admin},
		{"POST", "/v1/backup/export", `{}`, remote.Admin},
		{"POST", "/v1/backup/import", `{}`, remote.Admin},
		{"POST", "/v1/library/ensure", `{}`, remote.Admin},
		{"POST", "/v1/library/import", `{}`, remote.Admin},
		{"POST", "/v1/library/preview", `{}`, remote.Admin},
		{"POST", "/v1/library/picks", `{}`, remote.Admin},
		{"DELETE", "/v1/library/picks/1", "", remote.Admin},
		{"PUT", "/v1/library/picks/order", `{}`, remote.Admin},
		{"POST", "/v1/library/node", `{}`, remote.Admin},
		// Node secrets: viewer and operator get 403 for every form.
		{"POST", "/v1/nodes/detail", `{"nodeId":"1"}`, remote.Admin},
		{"POST", "/v1/nodes/export", `{"nodeId":"1"}`, remote.Admin},
		{"POST", "/v1/profiles/source", `{"profileId":"1"}`, remote.Admin},
		{"POST", "/v1/nodes/archive", `{"nodeId":"1"}`, remote.Admin},
		{"POST", "/v1/nodes/delete", `{"nodeId":"1"}`, remote.Admin},
		{"POST", "/v1/nodes/cleanup", `{}`, remote.Admin},
		{"GET", "/v1/nodes/detail?nodeId=1", "", ""},
		{"GET", "/v1/nodes/export?nodeId=1", "", ""},

		{"POST", "/v1/daemon/shutdown", "", ""},
		{"GET", "/v1/remote/status", "", ""},
		{"GET", "/v1/remote/tokens", "", ""},
		{"POST", "/v1/remote/tokens", `{"name":"x","role":"admin"}`, ""},
		{"DELETE", "/v1/remote/tokens/0000000000000000", "", ""},
		{"GET", "/v1/unknown", "", ""},
	}
	unlisted := maps.Clone(f.srv.routes)
	for _, c := range cases {
		path, _, _ := strings.Cut(c.path, "?")
		delete(unlisted, c.method+" "+path)
		delete(unlisted, c.method+" "+path[:strings.LastIndex(path, "/")+1])
	}
	for route := range unlisted {
		t.Errorf("%s is not in the matrix", route)
	}
	for _, c := range cases {
		for _, role := range []remote.Role{remote.Readonly, remote.Operator, remote.Admin} {
			rec := f.do(c.method, c.path, c.body, f.secrets[role], "192.168.1.20")
			allowed := c.least != "" && role.Allows(c.least)
			if denied := rec.Code == http.StatusForbidden; denied == allowed || rec.Code == http.StatusUnauthorized {
				t.Errorf("%s %s %s as %s: HTTP %d, allowed %v: %s", c.method, c.path, c.body, role, rec.Code, allowed, rec.Body)
			}
		}
	}
	if n := f.tokens.Count(); n != 3 {
		t.Fatalf("a remote request changed the tokens: %d", n)
	}
}

func TestRemoteHelloListsOnlyTheCallersOperations(t *testing.T) {
	f := newRemoteFixture(t)
	f.srv.runtime = idleProbe{}
	if response := f.do("POST", "/v1/session/delay", `{"profileId":"1","name":"test"}`, f.secrets[remote.Operator], "192.168.1.20"); response.Code != 403 {
		t.Fatalf("operator offline probe: %d", response.Code)
	}
	hello := func(role remote.Role) (out struct {
		Operations []string `json:"operations"`
		Remote     bool     `json:"remote"`
		Role       string   `json:"role"`
	}) {
		rec := f.do("GET", "/v1/hello", "", f.secrets[role], "192.168.1.20")
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("hello as %s: %d %v", role, rec.Code, err)
		}
		return out
	}
	ro, op, admin := hello(remote.Readonly), hello(remote.Operator), hello(remote.Admin)
	for _, name := range []string{"rule.list", "addition.list"} {
		if !slices.Contains(ro.Operations, name) {
			t.Errorf("readonly missing %s", name)
		}
	}
	if slices.Contains(ro.Operations, "proxifierRule.list") || !slices.Contains(op.Operations, "proxifierRule.list") {
		t.Error("wrong process rule visibility")
	}
	for _, name := range []string{"session.offlineDelay", "proxifierRule.upsert", "proxifierRule.delete", "proxifierRule.reorder", "rule.upsert", "rule.delete", "rule.reorder", "addition.add", "addition.delete"} {
		if slices.Contains(ro.Operations, name) || slices.Contains(op.Operations, name) || !slices.Contains(admin.Operations, name) {
			t.Errorf("wrong write visibility for %s", name)
		}
	}
	if !ro.Remote || ro.Role != "readonly" || op.Role != "operator" || admin.Role != "admin" {
		t.Fatalf("hello remote fields: %+v %+v %+v", ro, op, admin)
	}
	if !slices.Contains(ro.Operations, "session.inspect") || slices.Contains(ro.Operations, "session.submit") ||
		slices.Contains(ro.Operations, "profile.refresh") {
		t.Fatalf("readonly operations %v", ro.Operations)
	}
	if !slices.Contains(op.Operations, "session.submit") || !slices.Contains(op.Operations, "profile.refresh") ||
		slices.Contains(op.Operations, "backup.export") || slices.Contains(op.Operations, "profile.update") ||
		slices.Contains(op.Operations, "node.detail") || slices.Contains(op.Operations, "node.export") {
		t.Fatalf("operator operations %v", op.Operations)
	}
	for _, never := range []string{"daemon.shutdown", "migration.legacy", "apps.scan"} {
		if slices.Contains(admin.Operations, never) {
			t.Fatalf("admin hello lists %s", never)
		}
	}
	if !slices.Contains(admin.Operations, "backup.export") || !slices.Contains(admin.Operations, "settings.set") {
		t.Fatalf("admin operations %v", admin.Operations)
	}
	// Locally hello is unchanged: no remote fields, every operation.
	body := call(t, f.srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, nil)
	if bytes.Contains(body, []byte(`"remote"`)) || bytes.Contains(body, []byte(`"role"`)) ||
		bytes.Contains(body, []byte("apps.scan")) != (runtime.GOOS == "windows") || !bytes.Contains(body, []byte("daemon.shutdown")) || bytes.Contains(body, []byte("migration.legacy")) {
		t.Fatalf("local hello changed: %s", body)
	}
}

func TestRemoteRefusesBrowsersBadTokensAndRevokedTokens(t *testing.T) {
	f := newRemoteFixture(t)
	admin := f.secrets[remote.Admin]
	if rec := f.do("GET", "/v1/hello", "", admin, "192.168.1.30", "Origin", "http://192.168.1.1"); rec.Code != http.StatusForbidden {
		t.Fatalf("a request with Origin got %d", rec.Code)
	}
	if rec := f.do("GET", "/v1/hello", "", "", "192.168.1.30"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token got %d", rec.Code)
	}
	// The local credential is not a remote token.
	if rec := f.do("GET", "/v1/hello", "", "test-token", "192.168.1.30"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the local token got %d remotely", rec.Code)
	}

	// Revocation through the local API takes effect on the next request.
	ro := f.secrets[remote.Readonly]
	if rec := f.do("GET", "/v1/hello", "", ro, "192.168.1.31"); rec.Code != http.StatusOK {
		t.Fatalf("readonly hello %d", rec.Code)
	}
	call(t, f.srv, http.MethodDelete, "/v1/remote/tokens/"+f.ids[remote.Readonly], nil, http.StatusOK, nil)
	if rec := f.do("GET", "/v1/hello", "", ro, "192.168.1.31"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a revoked token got %d", rec.Code)
	}

	// Repeated failures lock the peer out, even with a good token, and
	// leave other peers alone.
	var last int
	for range 6 {
		last = f.do("GET", "/v1/hello", "", "wrong", "192.168.1.40").Code
	}
	rec := f.do("GET", "/v1/hello", "", admin, "192.168.1.40")
	if last != http.StatusTooManyRequests || rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("lockout: last failure %d, then good token %d", last, rec.Code)
	}
	if rec := f.do("GET", "/v1/hello", "", admin, "192.168.1.41"); rec.Code != http.StatusOK {
		t.Fatalf("another peer got %d", rec.Code)
	}
}

func TestLocalRemoteAdminIssuesListsAndRevokes(t *testing.T) {
	srv, _ := testAPI(t)
	dir := filepath.Join(t.TempDir(), "remote")
	tokens, err := remote.OpenTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.EnableRemoteAdmin(tokens, remote.Status{})
	var st remote.Status
	call(t, srv, http.MethodGet, "/v1/remote/status", nil, http.StatusOK, &st)
	if st.Enabled || st.TokenCount != 0 {
		t.Fatalf("status %+v", st)
	}
	call(t, srv, http.MethodPost, "/v1/remote/tokens", map[string]string{"name": "x", "role": "admin"}, http.StatusConflict, nil)

	srv, _ = testAPI(t)
	fp := strings.Repeat("cd", 32)
	srv.EnableRemoteAdmin(tokens, remote.Status{Enabled: true, Listen: "192.168.1.1:8443", CertSHA256: fp, Name: "router"})
	call(t, srv, http.MethodPost, "/v1/remote/tokens", map[string]string{"name": "x", "role": "root"}, http.StatusBadRequest, nil)
	var issued struct {
		ID, Role, Token, CertSHA256, Listen, DeviceName string
	}
	call(t, srv, http.MethodPost, "/v1/remote/tokens", map[string]string{"name": "Phone", "role": "operator"}, http.StatusCreated, &issued)
	if issued.Token == "" || issued.CertSHA256 != fp || issued.Listen != "192.168.1.1:8443" || issued.Role != "operator" || issued.DeviceName != "router" {
		t.Fatalf("issued %+v", issued)
	}
	list := call(t, srv, http.MethodGet, "/v1/remote/tokens", nil, http.StatusOK, nil)
	if bytes.Contains(list, []byte(issued.Token)) || !bytes.Contains(list, []byte(issued.ID)) {
		t.Fatalf("token list %s", list)
	}
	file, err := os.ReadFile(filepath.Join(dir, "tokens.json"))
	if err != nil || bytes.Contains(file, []byte(issued.Token)) {
		t.Fatalf("tokens.json holds the token in clear (%v)", err)
	}
	call(t, srv, http.MethodGet, "/v1/remote/status", nil, http.StatusOK, &st)
	if !st.Enabled || st.TokenCount != 1 || st.CertSHA256 != fp {
		t.Fatalf("status %+v", st)
	}
	call(t, srv, http.MethodDelete, "/v1/remote/tokens/"+issued.ID, nil, http.StatusOK, nil)
	call(t, srv, http.MethodDelete, "/v1/remote/tokens/"+issued.ID, nil, http.StatusNotFound, nil)
}
