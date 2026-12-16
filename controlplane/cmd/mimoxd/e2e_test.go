package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/capture"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestStockEnginesE2E(t *testing.T) {
	mihomo, xray := os.Getenv("MIMOX_MIHOMO_BIN"), os.Getenv("MIMOX_XRAY_BIN")
	if mihomo == "" && xray == "" && os.Getenv("MIMOX_REQUIRE_STOCK") == "" {
		t.Skip("set MIMOX_MIHOMO_BIN and MIMOX_XRAY_BIN to run stock-engine acceptance")
	}
	if mihomo == "" || xray == "" {
		t.Fatal("stock-engine acceptance requires both original executables")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodHead {
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "target reached")
	}))
	defer target.Close()
	var nativeCalls atomic.Int64
	forward := httptest.NewServer(fixtureTunnel(strings.TrimPrefix(target.URL, "http://"), &nativeCalls))
	defer forward.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(forward.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	aBody := fmt.Sprintf(`proxies:
  - {name: Native, type: http, server: 127.0.0.1, port: %s}
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT, Native]}
rules: ["MATCH,Main"]
dns: {enable: false}
`, port)
	const badBody = `proxies:
  - {name: Bad, type: fixture-unrecognized, server: 127.0.0.1, port: 1}
proxy-groups:
  - {name: Main, type: select, proxies: [Bad]}
rules: ["MATCH,Main"]
dns: {enable: false}
`
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a":
			_, _ = io.WriteString(w, aBody)
		case "/b":
			_, _ = io.WriteString(w, badBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer feed.Close()

	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	daemonCtx, interrupt := context.WithCancel(ctx)
	// The stock-engine path never reads the real Internet Settings.
	noCapture, err := capture.NewWithStore(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	terminated := make(chan error, 1)
	go func() {
		terminated <- runWithCapture(daemonCtx, []string{"--data-dir", root, "--mihomo-bin", mihomo, "--xray-bin", xray}, io.Discard, noCapture)
	}()
	defer func() {
		interrupt()
		select {
		case err := <-terminated:
			if err != nil {
				t.Errorf("daemon shutdown: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Error("daemon failed to exit")
		}
	}()
	client := connectStock(t, ctx, root)
	defer client.Close()
	call := func(method, path string, payload any, code int, out any) {
		t.Helper()
		data := stockRequest(t, ctx, client, method, path, payload, code)
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
	}
	inspect := func() session.Snapshot {
		var snap session.Snapshot
		call("GET", "/v1/session/inspect", nil, 200, &snap)
		return snap
	}
	flow := func(port int, native bool) {
		t.Helper()
		before := nativeCalls.Load()
		checkTraffic(t, ctx, port, target.URL)
		if (nativeCalls.Load() > before) != native {
			t.Fatalf("unexpected native outbound use, wanted %t", native)
		}
	}
	var requestSeq int
	submit := func(action string, payload session.Payload) session.Receipt {
		t.Helper()
		current := inspect()
		requestSeq++
		req := session.Request{ClientID: "stock-e2e", RequestID: strconv.Itoa(requestSeq), CatalogEpoch: current.CatalogEpoch,
			ExpectedGeneration: current.Generation, Command: action, Payload: payload}
		var receipt session.Receipt
		call("POST", "/v1/session/submit", req, 202, &receipt)
		for receipt.Status == session.Accepted {
			waitTick(t, ctx)
			var resolved session.Receipt
			call("POST", "/v1/session/result", api.ResultRequest{ClientID: req.ClientID, RequestID: req.RequestID, CatalogEpoch: req.CatalogEpoch}, 200, &resolved)
			receipt = resolved
		}
		return receipt
	}

	var a, b api.Profile
	call("POST", "/v1/profiles/import", api.ImportRequest{URL: feed.URL + "/a", Name: "Fixture A"}, 201, &a)
	call("POST", "/v1/profiles/import", api.ImportRequest{URL: feed.URL + "/b", Name: "Fixture B"}, 201, &b)
	var preview struct {
		PlanID string `json:"planId"`
	}
	call("POST", "/v1/compile/preview", api.ProfileRequest{ProfileID: a.ID}, 200, &preview)
	baseline := preview.PlanID
	if baseline == "" {
		t.Fatal("preview omitted plan identity")
	}
	script := `function main(config, profileName) {
        if (profileName !== "Fixture A") throw new Error("unexpected profile");
        console.log("synthetic override");
        config["proxy-groups"][0].proxies = ["Native", "DIRECT"];
        return config;
    }`
	call("POST", "/v1/overrides/upsert", map[string]any{
		"name": "Fixture script", "kind": "script", "profileId": a.ID, "enabled": true, "content": script,
	}, 200, nil)
	preview.PlanID = ""
	call("POST", "/v1/compile/preview", api.ProfileRequest{ProfileID: a.ID}, 200, &preview)
	if preview.PlanID == "" || preview.PlanID == baseline {
		t.Fatal("live script did not modify the preview plan")
	}
	started := submit("start", session.Payload{ProfileID: a.ID})
	if started.Status != session.Succeeded || started.Active == nil || started.Active.PlanID != preview.PlanID {
		t.Fatalf("stock mihomo start failed: %+v, %v", started, started.Failure)
	}
	original := *started.Active
	flow(original.MixedPort, true)
	direct := submit("select", session.Payload{Group: "Main", Member: "DIRECT"})
	if direct.Status != session.Succeeded {
		t.Fatalf("selecting DIRECT failed: %+v", direct)
	}
	flow(original.MixedPort, false)
	runtimeState, err := statefile.New(filepath.Join(root, "session", "state.json")).Load(ctx)
	if err != nil || runtimeState.Active == nil {
		t.Fatalf("read private deployed receipt: %v", err)
	}
	checkPrivate := func(body []byte) {
		t.Helper()
		for _, private := range []string{"controllerAddr", "external-controller", runtimeState.Active.ControllerAddr, runtimeState.Active.ControllerSecret} {
			if private != "" && strings.Contains(string(body), private) {
				t.Fatal("product runtime response exposed controller credentials or address")
			}
		}
	}
	// Start the bounded subscriber before generating local fixture traffic.
	call("GET", "/v1/session/logs", nil, 200, nil)
	rawGroups := stockRequest(t, ctx, client, "GET", "/v1/session/proxies", nil, 200)
	checkPrivate(rawGroups)
	var groups struct {
		DeploymentID string
		Groups       []session.ProxyGroup
	}
	if err := json.Unmarshal(rawGroups, &groups); err != nil {
		t.Fatal(err)
	}
	seenMain := false
	for _, group := range groups.Groups {
		if group.Name == "Main" {
			seenMain = true
			if group.Current != "DIRECT" || strings.Join(group.Options, ",") != "Native,DIRECT" {
				t.Fatalf("wrong active group: %+v", group)
			}
		}
	}
	if !seenMain || groups.DeploymentID != original.ID {
		t.Fatal("active group readback did not include verified Main")
	}
	for _, node := range []string{"Native", "Main"} {
		body := stockRequest(t, ctx, client, "POST", "/v1/session/delay", api.DelayRequest{Name: node, URL: target.URL + "/fixture", TimeoutMS: 2500}, 200)
		checkPrivate(body)
		var delay struct {
			DelayMS      int
			DeploymentID string
		}
		if err := json.Unmarshal(body, &delay); err != nil || delay.DelayMS < 1 || delay.DeploymentID != original.ID {
			t.Fatalf("stock delay failed: %s, %v", body, err)
		}
	}
	flow(original.MixedPort, false)
	for deadline := time.Now().Add(4 * time.Second); ; {
		data := stockRequest(t, ctx, client, "GET", "/v1/session/logs", nil, 200)
		checkPrivate(data)
		var page struct {
			DeploymentID string
			Entries      []struct{ Level, Message string }
			StreamFailed bool
		}
		if json.Unmarshal(data, &page) != nil || page.DeploymentID != original.ID || page.StreamFailed {
			t.Fatal("invalid stock log page")
		}
		if len(page.Entries) > 0 && page.Entries[0].Message != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no stock logs received for fixture traffic")
		}
		time.Sleep(100 * time.Millisecond)
		flow(original.MixedPort, false)
	}
	selection := submit("select", session.Payload{Group: "Main", Member: "Native"})
	if selection.Status != session.Succeeded || selection.Active == nil || selection.Active.Selections["Main"] != "Native" {
		t.Fatalf("stock selection was not read back: %+v, %v", selection, selection.Failure)
	}
	flow(original.MixedPort, true)
	failure := submit("switch", session.Payload{ProfileID: b.ID})
	if failure.Status != session.Failed || failure.Failure == nil || failure.Failure.Stage != "preflight" || failure.RecoveryFailure != nil ||
		failure.Active == nil || failure.Active.ID != original.ID || failure.Active.Selections["Main"] != "Native" {
		t.Fatalf("replacement did not retain exact deployment A: %+v, %v", failure, failure.Failure)
	}
	flow(original.MixedPort, true)

	call("POST", "/v1/profiles/refresh", api.ProfileRequest{ProfileID: a.ID}, 200, nil)
	var pending struct{ PendingApply bool }
	call("GET", "/v1/session/inspect", nil, 200, &pending)
	if !pending.PendingApply {
		t.Fatal("active refresh did not publish pending application status")
	}

	passphrase := "synthetic stock acceptance"
	encrypted := stockRequest(t, ctx, client, "POST", "/v1/backup/export", api.BackupExportRequest{Passphrase: passphrase}, 200)
	if !strings.HasPrefix(string(encrypted), "MIMOXBK1") {
		t.Fatal("export did not seal the archive")
	}
	epoch := inspect().CatalogEpoch
	var restored struct {
		CatalogEpoch session.Counter `json:"catalogEpoch"`
	}
	call("POST", "/v1/backup/import", api.BackupImportRequest{Data: encrypted, Passphrase: passphrase}, 200, &restored)
	if s := inspect(); restored.CatalogEpoch != epoch+1 || s.CatalogEpoch != restored.CatalogEpoch || s.Status != session.Idle || s.Active != nil {
		t.Fatalf("restore did not stop and fence the old session: %+v", s)
	}
	checkPortFree(t, original.MixedPort)

	// Import a portable Xray-only fixture through the same daemon backup API.
	// The Xray freedom exit keeps the entire test inside the local HTTP loop.
	xrayData, xrayID := xrayFixture(t, ctx)
	call("POST", "/v1/backup/import", api.BackupImportRequest{Data: xrayData}, 200, &restored)
	var combined struct {
		XrayRequired bool `json:"xrayRequired"`
	}
	call("POST", "/v1/compile/preview", api.ProfileRequest{ProfileID: xrayID}, 200, &combined)
	if !combined.XrayRequired {
		t.Fatal("fixture did not request Xray")
	}
	dual := submit("start", session.Payload{ProfileID: xrayID})
	if dual.Status != session.Succeeded || dual.Active == nil || !dual.Active.XrayActive {
		t.Fatalf("stock dual-engine start failed: %+v, %v", dual, dual.Failure)
	}
	ports := stockPorts(t, ctx, root)
	flow(dual.Active.MixedPort, false)
	if stopped := submit("stop", session.Payload{}); stopped.Status != session.Succeeded || stopped.Active != nil {
		t.Fatalf("stop did not verify process release: %+v", stopped)
	}
	for _, p := range ports {
		checkPortFree(t, p)
	}
	if s := inspect(); s.Status != session.Idle || s.Operation != nil {
		t.Fatalf("stop left incorrect session: %+v", s)
	}

	// Exercise daemon-owned draining with a live stack as well as explicit Stop.
	live := submit("start", session.Payload{ProfileID: xrayID})
	if live.Status != session.Succeeded || live.Active == nil {
		t.Fatalf("restart failed: %v", live.Failure)
	}
	lastPorts := stockPorts(t, ctx, root)
	interrupt()
	select {
	case err := <-terminated:
		if err != nil {
			t.Fatal(err)
		}
		// Return the observed outcome for the deferred failure cleanup.
		terminated <- nil
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not drain")
	}
	for _, p := range lastPorts {
		checkPortFree(t, p)
	}
}

func connectStock(t *testing.T, ctx context.Context, dir string) *localhost.Client {
	t.Helper()
	for {
		if c, err := localhost.Connect(dir); err == nil {
			if res, err := c.Do(ctx, "GET", "/v1/hello", nil); err == nil {
				res.Body.Close()
				if res.StatusCode == 200 {
					return c
				}
			}
			c.Close()
		}
		waitTick(t, ctx)
	}
}

func waitTick(t *testing.T, ctx context.Context) {
	t.Helper()
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-timer.C:
	}
}

func stockRequest(t *testing.T, ctx context.Context, c *localhost.Client, method, path string, payload any, status int) []byte {
	t.Helper()
	res, err := c.Do(ctx, method, path, payload)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, status, body)
	}
	return body
}

func checkTraffic(t *testing.T, ctx context.Context, mixed int, target string) {
	t.Helper()
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(mixed))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	api := http.Client{Transport: transport, Timeout: 10 * time.Second}
	r, err := http.NewRequestWithContext(ctx, "GET", target+"/fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := api.Do(r)
	if err != nil {
		t.Fatalf("real proxy traffic failed: %v", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK || string(body) != "target reached" {
		t.Fatalf("unexpected proxy path, status %d, body %q: %v", res.StatusCode, body, err)
	}
}

func checkPortFree(t *testing.T, port int) {
	t.Helper()
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("owned listener %d was not released: %v", port, err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func xrayFixture(t *testing.T, ctx context.Context) ([]byte, session.Counter) {
	t.Helper()
	root := t.TempDir()
	s, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.CreateProfile(ctx, catalog.ProfileSettings{Kind: "local_yaml", Name: "Fixture Xray"})
	if err != nil {
		t.Fatal(err)
	}
	const source = `proxies:
  - {name: Xray Exit, type: socks5, server: 127.0.0.1, port: 1080}
proxy-groups:
  - {name: Main, type: select, proxies: [Xray Exit, DIRECT]}
rules: ["MATCH,Main"]
dns: {enable: false}
`
	rep, err := s.ApplySubscriptionContent(ctx, id, catalog.FetchResult{Body: []byte(source)}, catalog.RefreshOptions{Validate: compiler.ValidateSource})
	if err != nil {
		t.Fatal(err)
	}
	node := rep.Inserted[0]
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE nodes SET mihomo_spec=NULL,xray_outbound='{"protocol":"freedom","settings":{}}',
             engine='xray' WHERE id=?`, node)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	group, member := "Main", node
	epoch, err := s.Epoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteSelection(ctx, id, group, epoch, &catalog.Selection{Member: catalog.Member{Node: &member}, Fixed: true}); err != nil {
		t.Fatal(err)
	}
	data, err := archive.Export(ctx, s, archive.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return data, session.Counter(id)
}

func fixtureTunnel(address string, calls *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != address {
			http.Error(w, "wrong fixture target", http.StatusBadRequest)
			return
		}
		target, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			http.Error(w, "fixture target unavailable", http.StatusBadGateway)
			return
		}
		defer target.Close()
		client, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		_ = target.SetDeadline(time.Now().Add(12 * time.Second))
		_ = client.SetDeadline(time.Now().Add(12 * time.Second))
		if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if err := rw.Flush(); err != nil {
			return
		}
		calls.Add(1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(target, rw)
			_ = target.Close()
		}()
		_, _ = io.Copy(client, target)
		_ = client.Close()
		<-done
	})
}

func stockPorts(t *testing.T, ctx context.Context, root string) []int {
	t.Helper()
	state, err := statefile.New(filepath.Join(root, "session", "state.json")).Load(ctx)
	if err != nil || state.Active == nil {
		t.Fatalf("read actual deployment file receipt: %v", err)
	}
	_, controller, err := net.SplitHostPort(state.Active.ControllerAddr)
	if err != nil {
		t.Fatal(err)
	}
	controllerPort, err := strconv.Atoi(controller)
	if err != nil {
		t.Fatal(err)
	}
	ports := []int{state.Active.MixedPort, controllerPort}
	for key, value := range state.Active.Bindings {
		if strings.HasPrefix(key, "xray.") && strings.HasSuffix(key, ".port") {
			n, ok := value.(json.Number)
			if !ok {
				t.Fatal("Xray binding receipt lost its port")
			}
			p, err := n.Int64()
			if err != nil {
				t.Fatal(err)
			}
			ports = append(ports, int(p))
		}
	}
	if len(ports) != 3 {
		t.Fatal("Xray child is missing its loopback binding")
	}

	return ports
}
