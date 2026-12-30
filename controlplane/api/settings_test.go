package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
	"github.com/seweratian/mimox/controlplane/session"
)

// settingsOf reads a settings document written as v.
func settingsOf(t *testing.T, v any) preferences {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := decodeSettings(data)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// reread is p after it was written and read again.
func reread(t *testing.T, p preferences) preferences {
	t.Helper()
	data, err := encodeSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	p, version, err := decodeSettings(data)
	if err != nil || version != settingsVersion {
		t.Fatal(version, err)
	}
	return p
}

func TestMigrateSettingsV1(t *testing.T) {
	defaults := defaultProductSettings()
	get := func(doc catalog.Config) productSettings { t.Helper(); return settingsOf(t, doc).managed }

	// "managed" replaces a flat field whole: a deleted key stays deleted.
	m := get(catalog.Config{"adv.json": `{"old":true}`, "dns.yaml": "old: true", "managed": catalog.Config{"advanced": catalog.Config{}, "dns": catalog.Config{"enable": true}}})
	if len(m.Advanced) != 0 || len(m.DNS) != 1 || m.DNS["enable"] != true {
		t.Errorf("flat settings leaked into managed: %+v", m)
	}
	m = get(catalog.Config{"adv.json": `{"port":8080,"keep":1,"global-client-fingerprint":"chrome"}`, "dns.yaml": "enable: true", "ui.nodePlaces": `{"5":{"country":"JP","city":"Osaka","lat":34.7,"lon":135.5}}`, "webdav.pass": "secret"})
	if m.Advanced["port"] != nil || m.Advanced["global-client-fingerprint"] != nil || m.Advanced["keep"] != int64(1) || m.DNS["enable"] != true || m.NodePlaces[5].City != "Osaka" {
		t.Errorf("flat documents: %+v", m)
	}

	// Values the client before 3.0 took and the engine does not.
	m = get(catalog.Config{"test.timeout": 30000, "test.url": "invalid", "test.concurrency": 0})
	if m.DelayTimeoutMS != 15000 || m.DelayTestURL != defaults.DelayTestURL || m.DelayConcurrency != defaults.DelayConcurrency {
		t.Errorf("delay test settings: %+v", m)
	}
	for _, doc := range []catalog.Config{
		{"tun.mtu": 1279, "net.mixedPort": 9001},
		{"managed": catalog.Config{"tunMtu": 9001, "mixedPort": 9001}},
		{"tun.mtu": 1400, "managed": catalog.Config{"tunMtu": 0, "mixedPort": 9001}},
	} {
		if m := get(doc); m.TunMtu != 1500 || m.MixedPort != 9001 {
			t.Errorf("%v: MTU %d, port %d", doc, m.TunMtu, m.MixedPort)
		}
	}

	// Only a document with its mark opens to the LAN or takes a random port.
	lan := catalog.Config{"allowLan": true, "lanUser": "u", "lanPassword": "p", "advanced": catalog.Config{"socks-port": 1080}}
	if p := settingsOf(t, catalog.Config{"managed": lan}); p.managed.AllowLan || p.inbounds != (session.Inbounds{Mixed: 7890}) {
		t.Errorf("unmarked LAN sharing started: %+v", p.inbounds)
	}
	if p := settingsOf(t, catalog.Config{"managed": lan, "net.inboundsV1": true}); !p.managed.AllowLan || p.inbounds.SOCKS != 1080 {
		t.Errorf("LAN sharing was lost: %+v", p.inbounds)
	}
	if m := get(catalog.Config{"managed": catalog.Config{"mixedPort": 0}}); m.MixedPort != 7890 {
		t.Errorf("unmarked port %d", m.MixedPort)
	}
	if m := get(catalog.Config{"managed": catalog.Config{"mixedPort": 0}, "net.fixedMixedPortV1": true}); m.MixedPort != 0 {
		t.Errorf("chosen random port became %d", m.MixedPort)
	}
}

func TestOpenSettingsMigratesOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"managed":{"tunMtu":9001,"mixedPort":8100},"net.fixedMixedPortV1":true,"webdav.pass":"secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var first []byte
	for range 2 {
		s, err := OpenSettings(dir)
		if err != nil {
			t.Fatal(err)
		}
		if m := s.snapshot().managed; m.TunMtu != 1500 || m.MixedPort != 8100 {
			t.Fatalf("migrated settings: %+v", m)
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), "net.") || !strings.Contains(string(data), `"version": 2`) {
			t.Fatalf("%s %v", data, err)
		}
		if first == nil {
			first = data
		} else if string(first) != string(data) {
			t.Fatal("a second start rewrote the settings")
		}
	}
}

func TestANewDesktopStartsWithTheFasterTun(t *testing.T) {
	type tun struct {
		stack string
		mtu   int
	}
	read := func(open func(string) (*Settings, error), dir string) tun {
		t.Helper()
		s, err := open(dir)
		if err != nil {
			t.Fatal(err)
		}
		m := s.snapshot().managed
		return tun{m.TunStack, m.TunMtu}
	}
	for goos, want := range map[string]tun{"windows": {"mixed", 1500}, "darwin": {"mixed", 9000}, "linux": {"gvisor", 9000}} {
		if stack, mtu := desktopTun(goos); (tun{stack, mtu}) != want {
			t.Errorf("%s starts with %s and %d", goos, stack, mtu)
		}
	}
	stack, mtu := desktopTun(runtime.GOOS)
	fast, compatible := tun{stack, mtu}, tun{"gvisor", 1500}
	desktop, other := t.TempDir(), t.TempDir()
	for range 2 {
		if got := read(OpenDesktopSettings, desktop); got != fast {
			t.Errorf("new desktop: %+v", got)
		}
		if got := read(OpenSettings, other); got != compatible {
			t.Errorf("new phone or router: %+v", got)
		}
	}
	for doc, want := range map[string]tun{
		`{"version":2,"managed":{"tunStack":"gvisor","tunMtu":1500}}`: compatible,
		`{"version":2,"managed":{"tunStack":"system","tunMtu":1400}}`: {"system", 1400},
		`{"version":2,"managed":{}}`:                                  compatible,
		`{"tun.mtu":1400}`:                                            {"gvisor", 1400},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		if got := read(OpenDesktopSettings, dir); got != want {
			t.Errorf("%s became %+v", doc, got)
		}
	}
}

func TestOpenSettingsRefusesWhatItCannotRead(t *testing.T) {
	for _, doc := range []string{`null`, `[]`, `{`, `{"version":3,"managed":{}}`, `{"version":2}`, `{"version":2,"managed":{"tunMtu":0}}`, `{"managed":[]}`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenSettings(dir); err == nil {
			t.Errorf("opened %s", doc)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != doc {
			t.Errorf("%s was replaced by %s", doc, data)
		}
	}
}

// A number the user sets reaches the engine's YAML as a number: mihomo
// refuses a quoted one.
func TestSettingNumbersStayNumbersInTheEngineConfig(t *testing.T) {
	srv, store := testAPI(t)
	call(t, srv, http.MethodPut, "/v1/settings", json.RawMessage(`{"advanced":{"keep-alive-interval":45,"routing-mark":6666,"port":18080,"tun":{"udp-timeout":300}},
		"dns":{"enable":true,"nameserver":["223.5.5.5"],"cache-max-size":4096}}`), http.StatusOK, nil)
	reopened, err := OpenSettings(filepath.Dir(srv.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	id := catalogtest.LocalYAML(t, store, "numbers")
	for name, settings := range map[string]*Settings{"saved": srv.settings, "reopened": reopened} {
		candidate, err := settings.Plan(t.Context(), store, id)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := candidate.Bindings["managed.port"]; got != int64(18080) {
			t.Errorf("%s: port is %T", name, got)
		}
		text, err := yaml.Marshal(candidate.Plan)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"keep-alive-interval: 45\n", "routing-mark: 6666\n", "udp-timeout: 300\n", "cache-max-size: 4096\n"} {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s: no %q in\n%s", name, want, text)
			}
		}
	}
}

// Clients that change different advanced values keep each other's.
func TestAdvancedValuesAreChangedOneByOne(t *testing.T) {
	srv, _ := testAPI(t)
	set := func(patch string, code int) {
		t.Helper()
		call(t, srv, http.MethodPut, "/v1/settings", json.RawMessage(patch), code, nil)
	}
	set(`{"advanced":{"port":18080,"tun":{"strict-route":true}}}`, http.StatusOK)
	set(`{"advanced.tun.udp-timeout":300}`, http.StatusOK)
	set(`{"advanced.sniffer.sniff.TLS.ports":[443],"advanced.port":null}`, http.StatusOK)
	set(`{"advanced.port":"text"}`, http.StatusBadRequest)
	want := catalog.Config{"tun": catalog.Config{"strict-route": true, "udp-timeout": int64(300)},
		"sniffer": catalog.Config{"sniff": catalog.Config{"TLS": catalog.Config{"ports": []any{int64(443)}}}}}
	if got := srv.settings.snapshot().managed.Advanced; !reflect.DeepEqual(got, want) {
		t.Fatalf("advanced = %#v", got)
	}
	// The mappings a removal leaves empty go with it.
	set(`{"advanced.sniffer.sniff.TLS.ports":null,"advanced.tun.none.x":null}`, http.StatusOK)
	delete(want, "sniffer")
	if got := srv.settings.snapshot().managed.Advanced; !reflect.DeepEqual(got, want) {
		t.Fatalf("advanced = %#v", got)
	}
}
