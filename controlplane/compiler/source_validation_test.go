package compiler_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func TestRejectedSourceKeepsLastGoodCatalog(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	id, err := store.CreateProfile(ctx, catalog.ProfileSettings{Kind: "local_yaml", Name: "Fixture"})
	if err != nil {
		t.Fatal(err)
	}
	const valid = `proxies:
  - {name: A, type: ss, server: sample.invalid, port: 443, cipher: aes-128-gcm, password: fixture}
proxy-groups:
  - {name: Main, type: select, proxies: [A]}
rules: ["MATCH,Main"]
`
	opts := catalog.RefreshOptions{Validate: compiler.ValidateSource}
	old, err := store.ApplySubscriptionContent(ctx, id, catalog.FetchResult{Body: []byte(valid)}, opts)
	if err != nil {
		t.Fatal(err)
	}
	const invalid = `proxies:
  - {name: Replacement, type: ss, server: other.invalid, port: 443, cipher: aes-128-gcm, password: fixture}
proxy-groups:
  - {name: Main, type: select, proxies: [Missing]}
rules: ["MATCH,Main"]
`
	if _, err := store.ApplySubscriptionContent(ctx, id, catalog.FetchResult{Body: []byte(invalid)}, opts); err == nil {
		t.Fatal("accepted a subscription with a broken group reference")
	}
	snap, err := store.Snapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].ID != old.Inserted[0] || snap.Nodes[0].UpstreamName != "A" {
		t.Fatal("rejected subscription modified the old catalog")
	}
	files, err := os.ReadDir(filepath.Join(dir, "raw"))
	if err != nil || len(files) != 1 {
		t.Fatalf("staged source leaked: %v, %v", files, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, old.RawRelPath))
	if err != nil || string(body) != valid {
		t.Fatalf("old source changed: %v", err)
	}
}
