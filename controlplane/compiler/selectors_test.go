package compiler

import "testing"

func TestGlobalSelectorUsesMatchExitAndHonorsCustomGlobal(t *testing.T) {
	main := "Main"
	groups := []any{map[string]any{"type": "select", "name": "Domestic", "proxies": []any{"DIRECT", "Main"}}, map[string]any{"type": "select", "name": main, "proxies": []any{"vir jp", "us"}}}
	result := Result{MatchTarget: &main, Config: map[string]any{"proxy-groups": groups}}
	options, target := result.Selectors()
	if target != main || len(options[main]) != 2 {
		t.Fatal(options, target)
	}
	result.Config["proxy-groups"] = append(groups, map[string]any{"type": "select", "name": "GLOBAL"})
	if _, target = result.Selectors(); target != "" {
		t.Fatal("custom GLOBAL overridden")
	}
}
