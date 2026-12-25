package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func TestDNSSettings(t *testing.T) {
	srv, _ := testAPI(t)
	type view struct {
		Current string
		Config  catalog.Config
		Presets []compiler.DNSPreset
	}
	read := func() (v view) {
		t.Helper()
		call(t, srv, "GET", "/v1/settings/dns", nil, http.StatusOK, &v)
		return v
	}
	save := func(dns any) {
		t.Helper()
		call(t, srv, "PUT", "/v1/settings", map[string]any{"dns": dns}, http.StatusOK, nil)
	}

	first := read()
	if first.Current != "system" || len(first.Presets) != 3 || len(first.Config) == 0 {
		t.Fatalf("default = %+v", first)
	}
	for _, p := range first.Presets {
		if save(p.Config); read().Current != p.ID {
			t.Errorf("saved preset %s reads back as %q", p.ID, read().Current)
		}
	}
	text, err := json.MarshalIndent(first.Presets[0].Config, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if save(string(text)); srv.settings.snapshot().managed.DNS != nil {
		t.Error("the default was stored as the user's own")
	}

	save("enable: true\nnameserver:\n  - https://dns.example/dns-query\nfallback-filter:\n  geoip: true")
	if v := read(); v.Current != "" || v.Config["nameserver"].([]any)[0] != "https://dns.example/dns-query" {
		t.Errorf("own = %+v", v)
	}
	for _, bad := range []any{"", "{}", "[]", "broken", "enable: false", "a: 1\na: 2", `{"nameserver":null}`, "nameserver: []",
		"nameserver: [1]", "dns:\n  enable: true", "a: .nan", map[string]any{"enable": false}, 5} {
		var e Error
		call(t, srv, "PUT", "/v1/settings", map[string]any{"dns": bad}, http.StatusBadRequest, &e)
		if e.Code != "InvalidDNS" {
			t.Errorf("%v: %+v", bad, e)
		}
	}
	if read().Config["nameserver"].([]any)[0] != "https://dns.example/dns-query" {
		t.Error("a refused write changed the setting")
	}
	if save(nil); read().Current != "system" {
		t.Error("null did not restore the default")
	}
}
