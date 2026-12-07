package compiler

import (
	"context"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestOverrideStorageOrder(t *testing.T) {
	input := catalog.Config{"rules": []any{"MATCH,DIRECT"}}
	overrides := []catalog.Override{
		{ID: 3, Kind: "script", Priority: -100, Content: "script"},
		{ID: 2, Kind: "yaml_merge", Content: "append-rules: [two]"},
		{ID: 5, Kind: "visual", Priority: 10, Content: "appendRules: [visual]"},
		{ID: 1, Kind: "yaml_merge", Content: "append-rules: [one]"},
	}
	run := func(_ context.Context, script string, config catalog.Config, profile string) (ScriptOutcome, error) {
		if script != "script" || profile != "fixture" {
			t.Fatalf("script got (%q, %q)", script, profile)
		}
		if got, want := config["rules"], []any{"visual", "one", "two", "MATCH,DIRECT"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("script saw rules %v, want %v", got, want)
		}
		config["script-ran"] = true
		return ScriptOutcome{Config: config, Logs: []string{"recorded"}}, nil
	}
	out, err := applyOverrides(context.Background(), input, overrides, "fixture", run)
	if err != nil {
		t.Fatal(err)
	}
	if out.Config["script-ran"] != true || !reflect.DeepEqual(out.Logs[3], []string{"recorded"}) {
		t.Fatalf("script result was lost: %+v", out)
	}
	if !reflect.DeepEqual(input, catalog.Config{"rules": []any{"MATCH,DIRECT"}}) {
		t.Fatalf("input changed: %v", input)
	}
}

func TestOverrideYAMLOrderAndScalarResolution(t *testing.T) {
	input := catalog.Config{"proxies": []any{"prior"}, "settings": catalog.Config{"nested": []any{"prior"}}}
	items := []catalog.Override{{Kind: "yaml_merge", Content: `
proxies!: [discarded]
+proxies: [before]
Proxies!: [base]
append-proxies: [after]
settings:
  nested+: [appended]
  nested!: [replaced]
  octal-looking: 012
  leading-zero: 0018
  date: 2020-10-30
  flag: yes
  underscore: 1_000
  <<: {keep: literal}
`}}
	out, err := applyOverrides(context.Background(), input, items, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := catalog.Config{
		"proxies": []any{"before", "base", "after"},
		"settings": catalog.Config{
			"nested": []any{"replaced"}, "octal-looking": int64(12), "leading-zero": int64(18),
			"date": "2020-10-30", "flag": "yes", "underscore": "1_000",
			"<<": catalog.Config{"keep": "literal"},
		},
	}
	if !reflect.DeepEqual(out.Config, want) {
		t.Fatalf("got %#v, want %#v", out.Config, want)
	}
}

func TestVisualOverrideUpdatesGroupReferencesAndTUNParameters(t *testing.T) {
	input := catalog.Config{
		"proxies": []any{
			catalog.Config{"name": "gone"},
			catalog.Config{"name": "keep"},
		},
		"proxy-groups": []any{
			catalog.Config{"name": "Main", "type": "select", "proxies": []any{"gone", "Old", "keep"}},
			catalog.Config{"name": "Old", "type": "select"},
		},
		"rules": []any{"DOMAIN,dropped.example,Main", "MATCH,Main", "DOMAIN,late.example,Main"},
		"tun":   catalog.Config{"enable": false, "stack": "system", "mtu": int64(1500)},
	}
	items := []catalog.Override{{Kind: "visual", Content: `
deleteProxies: [gone]
appendProxies: [{name: new}]
deleteGroups: [Old]
patchGroups:
  Main:
    proxies+: [new, DIRECT]
  Missing:
    type: select
deleteRules: ["DOMAIN,dropped.example,Main"]
appendRules: ["DOMAIN,added.example,Main"]
tun: {enable: true, mtu: 1400}
`}}
	out, err := applyOverrides(context.Background(), input, items, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := catalog.Config{
		"proxies": []any{catalog.Config{"name": "keep"}, catalog.Config{"name": "new"}},
		"proxy-groups": []any{
			catalog.Config{"name": "Main", "type": "select", "proxies": []any{"new", "keep", "DIRECT"}},
		},
		"rules": []any{"DOMAIN,added.example,Main", "MATCH,Main", "DOMAIN,late.example,Main"},
		"tun":   catalog.Config{"enable": false, "stack": "system", "mtu": int64(1400)},
	}
	if !reflect.DeepEqual(out.Config, want) {
		t.Fatalf("got %#v, want %#v", out.Config, want)
	}
	if !reflect.DeepEqual(out.Notes, []string{"可视化覆写：要修改的策略组「Missing」不存在"}) {
		t.Fatalf("unexpected visual diagnostics: %v", out.Notes)
	}
}
