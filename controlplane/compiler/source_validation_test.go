package compiler_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

// A candidate the validator rejects leaves the last good catalog and no
// staged file. A broken group reference is not the compiler's to reject
// (§5.3): it is stored as the source has it, for mihomo to refuse.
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
	const broken = `proxies:
  - {name: Replacement, type: ss, server: other.invalid, port: 443, cipher: aes-128-gcm, password: fixture}
proxy-groups:
  - {name: Main, type: select, proxies: [Missing]}
rules: ["MATCH,Main"]
`
	refuse := catalog.RefreshOptions{Validate: func(context.Context, catalog.Snapshot) error { return errors.New("refused") }}
	if _, err := store.ApplySubscriptionContent(ctx, id, catalog.FetchResult{Body: []byte(broken)}, refuse); err == nil {
		t.Fatal("a refused candidate was stored")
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

	report, err := store.ApplySubscriptionContent(ctx, id, catalog.FetchResult{Body: []byte(broken)}, opts)
	if err != nil {
		t.Fatalf("the compiler rejected a broken group reference: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(dir, report.RawRelPath)); err != nil || string(body) != broken {
		t.Fatalf("source not stored as given: %v", err)
	}
	snap, err = store.Snapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile(ctx, snap, compiler.Options{})
	if err != nil || compiled.Error != nil {
		t.Fatalf("compile: %v %v", err, compiled.Error)
	}
	if got := compiled.Config["proxy-groups"].([]any)[0].(catalog.Config)["proxies"]; !reflect.DeepEqual(got, []any{"Missing"}) && !reflect.DeepEqual(got, []string{"Missing"}) {
		t.Fatalf("Main members = %#v, want the source's [Missing]", got)
	}
}
