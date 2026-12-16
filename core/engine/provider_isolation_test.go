package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	C "github.com/metacubex/mihomo/constant"
	P "github.com/metacubex/mihomo/constant/provider"
	T "github.com/metacubex/mihomo/tunnel"
)

// providerConfig is a deployment of one profile with an HTTP proxy
// provider and an HTTP rule provider, cached in that profile's own
// directory as the control plane renders them.
func providerConfig(profile int, proxies, rules string) []byte {
	return []byte(fmt.Sprintf(`mode: rule
log-level: silent
proxy-providers:
  pp: {type: http, url: %q, path: ./providers/%d/proxy/pp.yaml, interval: 3600}
rule-providers:
  rp: {type: http, behavior: domain, url: %q, path: ./providers/%d/rule/rp.yaml, interval: 3600}
proxy-groups:
  - {name: Sub, type: select, use: [pp]}
rules:
  - RULE-SET,rp,Sub
  - MATCH,DIRECT
`, proxies, profile, rules, profile))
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
	home := mixedTempHome(t)
	if err := Start(Options{HomeDir: home}, providerConfig(1,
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

	if err := Start(Options{HomeDir: home}, providerConfig(2,
		serveText(t, ssProxy("Remote-B")), serveText(t, "payload:\n  - b.mimox.test\n"))); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	var emitted []P.RuleProvider
	closer := T.Tunnel.RuleUpdateCallback().Register(func(p P.RuleProvider) { emitted = append(emitted, p) })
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
	match := func(host string) bool {
		metadata := &C.Metadata{Host: host}
		for _, rule := range T.Rules() {
			if ok, adapter := rule.Match(metadata, C.RuleMatchHelper{}); ok {
				return adapter == "Sub"
			}
		}
		return false
	}
	if !match("b.mimox.test") || match("evil.mimox.test") || match("a.mimox.test") {
		t.Fatal("the running rules match the old provider's content")
	}
	// The old instance still announces its own update (mihomo emits its
	// inner provider); nothing above changed because of it.
	if len(emitted) != 1 || emitted[0].Name() != "rp" {
		t.Fatalf("callback subscribers saw %d updates", len(emitted))
	}
	// Each profile's cache holds only its own downloads.
	newCache, _ := os.ReadFile(filepath.Join(home, "providers", "2", "rule", "rp.yaml"))
	oldCache, _ := os.ReadFile(filepath.Join(home, "providers", "1", "rule", "rp.yaml"))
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
