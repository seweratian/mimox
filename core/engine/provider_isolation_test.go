package engine

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	T "github.com/metacubex/mihomo/tunnel"
)

// providerConfig is a deployment of one profile with an HTTP proxy
// provider and an HTTP rule provider, cached in that profile's own
// directory as the control plane renders them.
// providerConfig is a deployment with an HTTP proxy provider and an HTTP
// rule provider, cached in the generation directory cache (relative to the
// engine home) as the control plane renders them: providers/<profile>/<gen>.
func providerConfig(cache, proxies, rules string) []byte {
	return []byte(fmt.Sprintf(`mode: rule
log-level: silent
proxy-providers:
  pp: {type: http, url: %q, path: ./%s/proxy/pp.yaml, interval: 3600}
rule-providers:
  rp: {type: http, behavior: domain, url: %q, path: ./%s/rule/rp.yaml, interval: 3600}
proxy-groups:
  - {name: Sub, type: select, use: [pp]}
rules:
  - RULE-SET,rp,Sub
  - MATCH,DIRECT
`, proxies, cache, rules, cache))
}

func serveText(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func ssProxy(name string) string {
	return fmt.Sprintf("proxies:\n  - {name: %s, type: ss, server: 198.51.100.9, port: 443, cipher: aes-128-gcm, password: p}\n", name)
}

// sideUpdate hands provider p a download that already finished, as a fetch
// that completed just before Stop would: mihomo then parses it, writes its
// cache file and runs onUpdate, on the old instance.
func sideUpdate(t *testing.T, p any, body string) {
	t.Helper()
	out := reflect.ValueOf(p).MethodByName("SideUpdate").Call([]reflect.Value{reflect.ValueOf([]byte(body))})
	if err, _ := out[2].Interface().(error); err != nil {
		t.Fatalf("late update of the old provider: %v", err)
	}
}

// T24 ⑤ / T18: on Android one :core process runs deployment after
// deployment. A provider of the old deployment that is cancelled mid
// download, or finishes late and calls onUpdate after the switch, never
// reaches the new deployment's providers, rules or cache.
func TestOldProvidersNeverPolluteTheNextDeployment(t *testing.T) {
	home := engineHome(t)
	if err := Start(Options{HomeDir: home}, providerConfig("providers/1/a",
		serveText(t, ssProxy("Remote-A")), serveText(t, "payload:\n  - a.mimox.test\n"))); err != nil {
		t.Fatal(err)
	}
	oldRule, oldProxy := T.RuleProviders()["rp"], T.Providers()["pp"]
	if oldRule == nil || oldProxy == nil || len(oldProxy.Proxies()) != 1 {
		t.Fatalf("deployment A did not load its providers")
	}
	Stop() // Android stops the core before it starts the next deployment
	// A fetch running at Stop is cancelled and lands nothing.
	if err := oldProxy.Update(); err == nil {
		t.Fatal("the old provider still fetches after Stop")
	}

	if err := Start(Options{HomeDir: home}, providerConfig("providers/2/a",
		serveText(t, ssProxy("Remote-B")), serveText(t, "payload:\n  - b.mimox.test\n"))); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	emitted := make(chan string, 8) // mihomo calls back on a new goroutine
	closer := T.Tunnel.RuleUpdateCallback().Register(func(p P.RuleProvider) { emitted <- p.Name() })
	defer closer.Close()

	// Downloads of the old deployment that finished late.
	sideUpdate(t, oldRule, "payload:\n  - evil.mimox.test\n")
	sideUpdate(t, oldProxy, ssProxy("Remote-Evil"))

	newRule, newProxy := T.RuleProviders()["rp"], T.Providers()["pp"]
	if newRule == oldRule || newProxy == oldProxy {
		t.Fatal("the new deployment runs the old provider instances")
	}
	if names := proxyNames(newProxy.Proxies()); !reflect.DeepEqual(names, []string{"Remote-B"}) {
		t.Fatalf("new proxy provider = %v", names)
	}
	if !matches("b.mimox.test") || matches("evil.mimox.test") || matches("a.mimox.test") {
		t.Fatal("the running rules match the old provider's content")
	}
	// The old instance still announces its own update (mihomo emits its
	// inner provider); nothing above changed because of it.
	select {
	case name := <-emitted:
		if name != "rp" {
			t.Fatalf("callback subscribers saw %q", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("callback subscribers saw no update")
	}
	// Each profile's cache holds only its own downloads.
	newCache, _ := os.ReadFile(filepath.Join(home, "providers", "2", "a", "rule", "rp.yaml"))
	oldCache, _ := os.ReadFile(filepath.Join(home, "providers", "1", "a", "rule", "rp.yaml"))
	if !strings.Contains(string(newCache), "b.mimox.test") || strings.Contains(string(newCache), "evil") ||
		!strings.Contains(string(oldCache), "evil.mimox.test") {
		t.Fatalf("provider caches crossed: new %q, old %q", newCache, oldCache)
	}
}

func proxyNames(proxies []C.Proxy) []string {
	var names []string
	for _, p := range proxies {
		names = append(names, p.Name())
	}
	return names
}

// switchable serves whatever body holds now; closing it takes it offline.
type switchable struct {
	body   atomic.Value
	server *httptest.Server
}

func serveSwitchable(t *testing.T, body string) *switchable {
	t.Helper()
	s := &switchable{}
	s.body.Store(body)
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(s.body.Load().(string)))
	}))
	t.Cleanup(s.server.Close)
	return s
}

// seedGeneration copies generation from into to with file times kept, as
// controlplane/adapter/shared.SeedProviderCache does before a deployment.
func seedGeneration(t *testing.T, home, from, to string) {
	t.Helper()
	src := filepath.Join(home, from)
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, _ := entry.Info()
		dst := filepath.Join(home, to, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return err
		}
		return os.Chtimes(dst, info.ModTime(), info.ModTime())
	})
	if err != nil {
		t.Fatal(err)
	}
}

// matches reports whether the running rules send host to the provider group.
func matches(host string) bool {
	metadata := &C.Metadata{Host: host}
	for _, rule := range T.Rules() {
		if ok, adapter := rule.Match(metadata, C.RuleMatchHelper{}); ok {
			return adapter == "Sub"
		}
	}
	return false
}

// P1 audit: deployment after deployment of the same profile. Deployment A
// finishes a download late, after B of the same profile took over and
// refreshed both providers. B's running providers and its cache keep B's
// data, and an offline start of the profile afterwards reads B's data.
func TestSameProfileLateProviderWriteNeverReachesTheNextDeployment(t *testing.T) {
	home := engineHome(t)
	proxies, rules := serveSwitchable(t, ssProxy("Remote-A")), serveSwitchable(t, "payload:\n  - a.mimox.test\n")
	config := func(gen string) []byte {
		return providerConfig("providers/1/"+gen, proxies.server.URL, rules.server.URL)
	}

	// 1-3. Deployment A of profile 1 runs and stops.
	if err := Start(Options{HomeDir: home}, config("a")); err != nil {
		t.Fatal(err)
	}
	oldRule, oldProxy := T.RuleProviders()["rp"], T.Providers()["pp"]
	Stop()

	// 4. Deployment B of the same profile, the providers serving new data.
	proxies.body.Store(ssProxy("Remote-B"))
	rules.body.Store("payload:\n  - b.mimox.test\n")
	seedGeneration(t, home, "providers/1/a", "providers/1/b")
	if err := Start(Options{HomeDir: home}, config("b")); err != nil {
		t.Fatal(err)
	}
	// B starts from the cached data at once, then refreshes it.
	if !matches("a.mimox.test") {
		t.Fatal("deployment B did not start from the profile's cache")
	}
	for _, p := range []interface{ Update() error }{T.Providers()["pp"], T.RuleProviders()["rp"]} {
		if err := p.Update(); err != nil {
			t.Fatal(err)
		}
	}

	// 5. Deployment A's downloads finish late.
	sideUpdate(t, oldProxy, ssProxy("Remote-Evil"))
	sideUpdate(t, oldRule, "payload:\n  - evil.mimox.test\n")

	// 6. B runs B's data.
	if names := proxyNames(T.Providers()["pp"].Proxies()); !reflect.DeepEqual(names, []string{"Remote-B"}) {
		t.Fatalf("B's proxy provider = %v", names)
	}
	if !matches("b.mimox.test") || matches("evil.mimox.test") {
		t.Fatal("B's rules match the late download")
	}
	// 7. B's cache holds B's data; A's late write stayed in A's generation.
	for _, c := range []struct{ file, want, not string }{
		{"providers/1/b/proxy/pp.yaml", "Remote-B", "Evil"},
		{"providers/1/b/rule/rp.yaml", "b.mimox.test", "evil"},
		{"providers/1/a/proxy/pp.yaml", "Remote-Evil", ""},
		{"providers/1/a/rule/rp.yaml", "evil.mimox.test", ""},
	} {
		data, _ := os.ReadFile(filepath.Join(home, c.file))
		if !strings.Contains(string(data), c.want) || c.not != "" && strings.Contains(string(data), c.not) {
			t.Fatalf("%s = %q", c.file, data)
		}
	}

	// 8. Offline, the next start of profile 1 seeds from B and runs B's data.
	Stop()
	proxies.server.Close()
	rules.server.Close()
	seedGeneration(t, home, "providers/1/b", "providers/1/c")
	if err := Start(Options{HomeDir: home}, config("c")); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	if names := proxyNames(T.Providers()["pp"].Proxies()); !reflect.DeepEqual(names, []string{"Remote-B"}) {
		t.Fatalf("offline proxy provider = %v", names)
	}
	if !matches("b.mimox.test") || matches("evil.mimox.test") || matches("a.mimox.test") {
		t.Fatal("the offline start does not run B's rules")
	}
}
