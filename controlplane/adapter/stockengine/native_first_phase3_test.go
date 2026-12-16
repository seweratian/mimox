package stockengine

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// startPhase3 compiles rawYAML and runs it on real stock mihomo.
func startPhase3(t *testing.T, rawYAML string, saved map[string]session.SelectionIntent) (*Adapter, session.Deployment, session.ActivateResult) {
	t.Helper()
	adapter, cand := phase3Candidate(t, rawYAML, saved)
	dep, res := deployPhase3(t, adapter, cand)
	return adapter, dep, res
}

// phase3Candidate compiles rawYAML as one profile and makes an adapter.
func phase3Candidate(t *testing.T, rawYAML string, saved map[string]session.SelectionIntent) (*Adapter, session.Candidate) {
	t.Helper()
	store, profileID := phase3Profile(t, rawYAML)
	adapter, err := New(t.TempDir(), resolveStockMihomo(t), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	cand, _ := phase3Compile(t, store, profileID)
	cand.Selections = saved
	return adapter, cand
}

// phase3Profile stores rawYAML as a local profile in a new catalog.
func phase3Profile(t *testing.T, rawYAML string) (*catalog.Store, int64) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	profileID, err := store.CreateProfile(ctx, catalog.ProfileSettings{Kind: "local_yaml", Name: "phase3-live"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplySubscriptionContent(ctx, profileID, catalog.FetchResult{Body: []byte(rawYAML)}, catalog.RefreshOptions{Validate: compiler.ValidateSource}); err != nil {
		t.Fatal(err)
	}
	return store, profileID
}

// phase3Compile compiles the profile with its saved selections, as the
// planner does.
func phase3Compile(t *testing.T, store *catalog.Store, profileID int64) (session.Candidate, compiler.Result) {
	t.Helper()
	snap, err := store.Snapshot(t.Context(), profileID)
	if err != nil {
		t.Fatal(err)
	}
	managed := compiler.DefaultManagedSettings()
	managed.MixedPort = 0
	// The default DNS template makes `mihomo -t` download geodata; a
	// profile with its own dns section keeps it.
	managed.DNS = catalog.Config{"enable": true, "enhanced-mode": "fake-ip", "nameserver": []any{"223.5.5.5"}}
	compiled, err := compiler.Compile(t.Context(), snap, compiler.Options{Managed: &managed})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	groups, providers := compiled.Providers()
	identity := session.DeploymentIdentity{NodeIDByName: maps.Clone(compiled.NodeIDByName), GroupProviders: groups, Providers: map[string]session.ProviderMeta{}}
	for _, p := range providers {
		identity.Providers[session.ProviderKey(p.Kind, p.Name)] = session.ProviderMeta{Kind: p.Kind, Name: p.Name, VehicleType: p.VehicleType, Interval: p.Interval}
	}
	selections := map[string]session.SelectionIntent{}
	for group, intent := range compiled.Selections {
		selections[group] = session.SelectionIntent{Member: intent.Member, Fixed: intent.Fixed}
	}
	return session.Candidate{PlanID: *compiled.PlanID, ProfileID: profileID, Plan: compiled.Plan, Bindings: compiled.Bindings,
		Unbound: compiled.Unbound, GroupOrder: compiled.Groups, Selections: selections, Identity: identity}, compiled
}

// deployPhase3 prepares and activates cand as the Coordinator does.
func deployPhase3(t *testing.T, adapter *Adapter, cand session.Candidate) (session.Deployment, session.ActivateResult) {
	t.Helper()
	dep, err := adapter.Prepare(t.Context(), cand)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	dep.GroupOrder, dep.Selections, dep.Identity = cand.GroupOrder, cand.Selections, cand.Identity
	res, err := adapter.Activate(t.Context(), dep)
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	return dep, res
}

// T14/T15 on real mihomo: the live rule list, an answer from the engine's
// own resolver, and a disabled DNS section told apart from a failure.
func TestPhase3StockEngineRulesAndDNSQuery(t *testing.T) {
	nameserver := serveDNS(t, [4]byte{192, 0, 2, 7})
	adapter, dep, _ := startPhase3(t, `
dns:
  enable: true
  nameserver: [`+nameserver+`]
proxies: []
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT]}
rules:
  - DOMAIN-SUFFIX,mimox.test,DIRECT
  - MATCH,Main
`, map[string]session.SelectionIntent{})
	ctx := t.Context()
	rules, err := adapter.Rules(ctx, dep.ID)
	if err != nil || len(rules) < 2 || rules[len(rules)-1].Type != "Match" || rules[len(rules)-1].Proxy != "Main" {
		t.Fatalf("live rules = %+v, %v", rules, err)
	}
	res, err := adapter.DNSQuery(ctx, dep.ID, "probe.mimox.test", "A")
	if err != nil || len(res.Answer) != 1 || res.Answer[0].Data != "192.0.2.7" {
		t.Fatalf("DNS answer = %+v, %v", res, err)
	}

	off, offDep, _ := startPhase3(t, `
dns:
  enable: false
proxies: []
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT]}
rules:
  - MATCH,Main
`, map[string]session.SelectionIntent{})
	if _, err := off.DNSQuery(ctx, offDep.ID, "probe.mimox.test", "A"); !errors.Is(err, session.ErrDNSDisabled) {
		t.Fatalf("disabled DNS = %v", err)
	}
}

// serveDNS answers every A query with addr, from a loopback UDP port.
func serveDNS(t *testing.T, addr [4]byte) string {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			q := 12
			for q < n && buf[q] != 0 {
				q += int(buf[q]) + 1
			}
			q += 5 // root label, QTYPE, QCLASS
			if q > n {
				continue
			}
			reply := append([]byte{}, buf[:q]...)
			reply[2], reply[3] = 0x81, 0x80                                                 // response, RD, RA
			reply[6], reply[7], reply[8], reply[9], reply[10], reply[11] = 0, 1, 0, 0, 0, 0 // one answer
			reply = append(reply, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
			reply = append(reply, addr[:]...)
			conn.WriteTo(reply, from)
		}
	}()
	return conn.LocalAddr().String()
}

// T31 on real mihomo: a choice waiting for an HTTP provider whose first
// load failed is reported, not dropped; a manual reconcile fetches the
// provider once and applies the choice.
func TestPhase3StockEngineProviderReconcile(t *testing.T) {
	var serving atomic.Bool
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		if !serving.Load() {
			http.Error(w, "not yet", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("proxies:\n  - {name: Remote-01, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n"))
	}))
	defer server.Close()
	adapter, dep, res := startPhase3(t, `
proxy-providers:
  remote:
    type: http
    url: `+server.URL+`/sub.yaml
    interval: 0
proxies: []
proxy-groups:
  - {name: Sub, type: select, use: [remote], proxies: [DIRECT]}
rules:
  - MATCH,Sub
`, map[string]session.SelectionIntent{"Sub": {Member: "Remote-01"}})
	if len(res.Warnings) != 1 || res.Warnings[0].Code != "ProviderFailed" || !slices.Equal(res.Warnings[0].PendingProviders, []string{"proxy:remote"}) {
		t.Fatalf("first load warnings = %+v", res.Warnings)
	}
	serving.Store(true)
	dep.SelectionWarnings = res.Warnings
	before := fetches.Load()
	res, err := adapter.ReconcileProviders(t.Context(), dep)
	if err != nil || len(res.Warnings) != 0 || res.AppliedSelections["Sub"].Member != "Remote-01" {
		t.Fatalf("reconcile = %+v, %v", res, err)
	}
	if got := fetches.Load() - before; got != 1 {
		t.Fatalf("reconcile fetched the provider %d times", got)
	}
	// The download lands in the profile's own provider cache.
	if cached, _ := filepath.Glob(filepath.Join(adapter.home, "providers", "[1-9]*", "*", "proxy", "*.yaml")); len(cached) != 1 {
		t.Fatalf("provider cache = %v", cached)
	}
	groups, err := adapter.ProxyGroups(t.Context(), dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == "Sub" && g.Current != "Remote-01" {
			t.Fatalf("Sub runs %q", g.Current)
		}
	}
}

// T24 ①: while slow proxy and rule providers download, the deployment is
// not reported ready; once Activate returns, both have loaded.
func TestPhase3StockEngineWaitsForSlowProviders(t *testing.T) {
	const delay = 2 * time.Second
	slow := func(body string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(delay)
			w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	proxies := slow("proxies:\n  - {name: Slow-01, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n")
	rules := slow("payload:\n  - slow.mimox.test\n")
	began := time.Now()
	_, dep, _ := startPhase3(t, `
proxy-providers:
  slow: {type: http, url: `+proxies+`/p.yaml, interval: 0}
rule-providers:
  slow-rules: {type: http, behavior: domain, url: `+rules+`/r.yaml, interval: 0}
proxies: []
proxy-groups:
  - {name: Sub, type: select, use: [slow], proxies: [DIRECT]}
rules:
  - RULE-SET,slow-rules,Sub
  - MATCH,DIRECT
`, map[string]session.SelectionIntent{})
	if took := time.Since(began); took < delay {
		t.Fatalf("ready after %s, before the providers loaded", took)
	}
	c := shared.TCPController(dep)
	for kind, check := range map[string]func(shared.ProviderStatus) bool{
		"proxy": func(p shared.ProviderStatus) bool { return len(p.Members) == 1 },
		"rule":  func(p shared.ProviderStatus) bool { return p.RuleCount == 1 },
	} {
		loaded, err := c.Providers(t.Context(), kind)
		if err != nil {
			t.Fatal(err)
		}
		for name, p := range loaded {
			if p.VehicleType == "http" && !check(p) {
				t.Fatalf("%s provider %s not loaded at ready: %+v", kind, name, p)
			}
		}
	}
}

// P1 audit on the desktop engine: deployment after deployment of one
// profile through Prepare and Activate. A late write into deployment A's
// cache generation never reaches B's; offline, the next deployment runs
// the data B downloaded.
func TestPhase3StockEngineSameProfileProviderCache(t *testing.T) {
	var body atomic.Value
	body.Store("proxies:\n  - {name: Remote-A, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body.Load().(string)))
	}))
	defer server.Close()
	adapter, cand := phase3Candidate(t, `
proxy-providers:
  remote: {type: http, url: `+server.URL+`/sub.yaml, interval: 0}
proxies: []
proxy-groups:
  - {name: Sub, type: select, use: [remote], proxies: [DIRECT]}
rules:
  - MATCH,Sub
`, map[string]session.SelectionIntent{})
	a, _ := deployPhase3(t, adapter, cand)
	ctx := t.Context()
	members := func(d session.Deployment) []string {
		t.Helper()
		loaded, err := shared.TCPController(d).Providers(ctx, "proxy")
		if err != nil {
			t.Fatal(err)
		}
		return loaded["remote"].Members
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	body.Store("proxies:\n  - {name: Remote-B, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n")
	b, _ := deployPhase3(t, adapter, cand)
	if got := members(b); !slices.Equal(got, []string{"Remote-A"}) {
		t.Fatalf("B did not start from the profile cache: %v", got)
	}
	if err := shared.TCPController(b).UpdateProvider(ctx, "proxy", "remote"); err != nil {
		t.Fatal(err)
	}
	// Deployment A's download finishes late, into A's generation.
	lateA := filepath.Join(adapter.home, a.ProviderCache, "proxy")
	cached, _ := filepath.Glob(filepath.Join(lateA, "*.yaml"))
	if len(cached) != 1 {
		t.Fatalf("A's cache = %v", cached)
	}
	if err := os.WriteFile(cached[0], []byte("proxies:\n  - {name: Remote-Evil, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	server.Close()
	c, _ := deployPhase3(t, adapter, cand)
	if got := members(c); !slices.Equal(got, []string{"Remote-B"}) {
		t.Fatalf("the offline start runs %v, want B's data", got)
	}
}

// P2 audit: the GLOBAL that mihomo adds when a profile defines none lists
// DIRECT, REJECT, the profile's own proxies and its groups, never provider
// proxies, and mihomo refuses to select one there. Its choices are a node
// or a group of the profile, saved and restored like any other group's.
func TestPhase3StockEngineSyntheticGlobalSelectionRestores(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("proxies:\n  - {name: Remote-A, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n"))
	}))
	defer server.Close()
	store, profileID := phase3Profile(t, `
proxy-providers:
  remote: {type: http, url: `+server.URL+`/sub.yaml, interval: 0}
proxies:
  - {name: Local, type: ss, server: 198.51.100.8, port: 443, cipher: aes-128-gcm, password: p}
proxy-groups:
  - {name: Sub, type: select, use: [remote], proxies: [DIRECT]}
rules:
  - MATCH,Sub
`)
	adapter, err := New(t.TempDir(), resolveStockMihomo(t), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	ctx := t.Context()
	cand, compiled := phase3Compile(t, store, profileID)
	dep, _ := deployPhase3(t, adapter, cand)
	c := shared.TCPController(dep)
	groups, err := c.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := groups["GLOBAL"].All; !slices.Equal(got, []string{"DIRECT", "REJECT", "Local", "Sub"}) {
		t.Fatalf("synthetic GLOBAL = %v", got)
	}
	if err := c.Select(ctx, "GLOBAL", "Remote-A"); err == nil {
		t.Fatal("mihomo selected a provider proxy in the synthetic GLOBAL")
	}
	if err := c.Select(ctx, "GLOBAL", "Local"); err != nil {
		t.Fatal(err)
	}

	// Saved as the session's persister does: the profile's node by its ID.
	base, err := store.SelectionBase(ctx, profileID, "GLOBAL")
	if err != nil {
		t.Fatal(err)
	}
	local := compiled.NodeIDByName["Local"]
	if _, err := store.WriteSelection(ctx, catalog.SelectionWrite{ProfileID: profileID, Group: "GLOBAL",
		Selection: &catalog.Selection{Member: catalog.Member{Node: &local}}, Base: base}); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	cand, compiled = phase3Compile(t, store, profileID)
	if len(compiled.StaleSelections) != 0 || cand.Selections["GLOBAL"] != (session.SelectionIntent{Member: "Local"}) {
		t.Fatalf("recompiled GLOBAL = %+v, stale %+v", cand.Selections, compiled.StaleSelections)
	}
	dep, res := deployPhase3(t, adapter, cand)
	if len(res.Warnings) != 0 {
		t.Fatalf("restore warnings = %+v", res.Warnings)
	}
	if groups, err = shared.TCPController(dep).Groups(ctx); err != nil || groups["GLOBAL"].Now != "Local" {
		t.Fatalf("restored GLOBAL = %+v, %v", groups["GLOBAL"], err)
	}
}

// Fallback replay on real stock mihomo: a saved pin on a member that fails
// its health check is accepted by the controller (204), URL-tested and
// dropped, so Replay reports fixed_unhealthy and runs the group
// automatically; a pin on a member that cannot be tested is never applied.
func TestPhase3StockEngineFallbackReplayOfAnUnhealthyPin(t *testing.T) {
	_, dep, res := startPhase3(t, `
proxies:
  - {name: Dead, type: ss, server: 127.0.0.1, port: 9, cipher: aes-128-gcm, password: p}
proxy-groups:
  - {name: Backup, type: fallback, url: "http://127.0.0.1:9/generate_204", interval: 0, proxies: [DIRECT, Dead]}
rules:
  - MATCH,Backup
`, map[string]session.SelectionIntent{"Backup": {Member: "Dead", Fixed: true}})
	want := []session.SelectionWarning{{Group: "Backup", Member: "Dead", Fixed: true, Code: "SelectionStale", Reason: "fixed_unhealthy"}}
	if !reflect.DeepEqual(res.Warnings, want) || res.AppliedSelections["Backup"] != (session.SelectionIntent{Member: "Dead"}) {
		t.Fatalf("replay = %+v", res)
	}
	groups, err := shared.TCPController(dep).Groups(t.Context())
	if err != nil || groups["Backup"].Fixed != "" {
		t.Fatalf("engine Backup = %+v, %v", groups["Backup"], err)
	}
}
