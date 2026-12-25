package compiler

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// A node only Xray ran, which the pinned Xray refuses, is left out with a
// warning and does not take the rest of the profile down.
func TestNodeNoEngineTakesIsLeftOut(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const user = `"id":"11111111-2222-4333-8444-555555555555","encryption":"none"`
	outbound := func(tag, address string) string {
		return `{"protocol":"vless","tag":"` + tag + `","settings":{"vnext":[{"address":"` + address + `","port":80,"users":[{` + user + `}]}]},"streamSettings":{"network":"kcp"}}`
	}
	nodes, _, err := catalog.ParseNodeImport(`{"outbounds":[`+outbound("Public", "edge.example.com")+`,`+outbound("Home", "192.168.1.9")+`]}`, e2eXray)
	if err != nil || len(nodes) != 2 {
		t.Fatal(nodes, err)
	}
	lib, _, err := store.ImportOwnNodes(ctx, nodes, catalog.ImportTarget{Pick: true})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot(ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Compile(ctx, snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("%v %v", err, *r.Error)
	}
	if !slices.ContainsFunc(r.Warnings, func(w catalog.Issue) bool {
		return strings.Contains(w.Message, "Public") && strings.Contains(w.Message, "已跳过")
	}) {
		t.Errorf("nothing says why the node is missing: %v", r.Warnings)
	}
	config, _ := json.Marshal(r.Config)
	if strings.Contains(string(config), "Public") || strings.Contains(string(config), "edge.example.com") || !strings.Contains(string(config), "Home") {
		t.Errorf("config: %s", config)
	}
}
