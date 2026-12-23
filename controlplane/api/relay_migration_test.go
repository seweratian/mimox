package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

type checkStub struct {
	probeStub
	checked *[]int64
	err     error
}

func (c checkStub) Check(_ context.Context, cand session.Candidate) error {
	*c.checked = append(*c.checked, cand.ProfileID)
	return c.err
}

type migrationView struct {
	Migrated []compiler.MigratedRelay
	Refused  []compiler.RefusedRelay
}

func profileList(t *testing.T, srv *Server) []int64 {
	t.Helper()
	var rows []struct{ ID ID }
	call(t, srv, "GET", "/v1/profiles", nil, 200, &rows)
	var ids []int64
	for _, p := range rows {
		ids = append(ids, int64(p.ID))
	}
	return ids
}

func stateOf(t *testing.T, store *catalog.Store, id int64) ([]byte, catalog.Snapshot) {
	t.Helper()
	source, _, err := store.SourceText(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return source, snap
}

// Preview writes nothing; a save the engine refuses leaves nothing; a
// save it accepts is a new, independent profile; the original is never
// touched and nothing converts a relay unasked.
func TestRelayMigrationPreviewAndSave(t *testing.T) {
	srv, store := testAPI(t)
	legacy, err := os.ReadFile(filepath.Join("..", "testdata", "native_first", "06_legacy_relay.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var original Profile
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "legacy", Content: legacy}, 201, &original)
	beforeSource, beforeSnap := stateOf(t, store, int64(original.ID))
	if beforeSnap.Layers.Groups[0].Spec["type"] != "relay" {
		t.Fatal("import converted the relay group")
	}
	req := RelayMigrationRequest{ProfileID: original.ID}

	call(t, srv, "POST", "/v1/profiles/migrate-relay/save", req, 503, nil) // no engine to check with
	var checked []int64
	srv.runtime = checkStub{checked: &checked}
	var preview migrationView
	call(t, srv, "POST", "/v1/profiles/migrate-relay/preview", req, 200, &preview)
	if len(preview.Refused) != 0 || !reflect.DeepEqual(preview.Migrated, []compiler.MigratedRelay{{Group: "Relay-Chain", Hops: []string{"Hop-1", "Hop-2"}, Exit: "Relay-Chain » Hop-2"}}) {
		t.Fatalf("preview: %+v", preview)
	}
	if got := profileList(t, srv); !slices.Equal(got, []int64{int64(original.ID)}) || len(checked) != 0 {
		t.Fatalf("preview wrote: %v, checked %v", got, checked)
	}

	refusal := &session.EngineCheckError{Engine: "mihomo", Stage: "preflight", Category: "group[0]", SanitizedMessage: "proxy group[0]: refused"}
	srv.runtime = checkStub{checked: &checked, err: errors.Join(errors.New("prepare"), refusal)}
	body := call(t, srv, "POST", "/v1/profiles/migrate-relay/save", RelayMigrationRequest{ProfileID: original.ID, Name: "Migrated"}, 422, nil)
	if !strings.Contains(string(body), "EngineCheckFailed") || !strings.Contains(string(body), `"reason":"group[0]"`) || len(checked) != 1 || checked[0] == int64(original.ID) {
		t.Fatalf("refused save: %s, checked %v", body, checked)
	}
	if got := profileList(t, srv); !slices.Equal(got, []int64{int64(original.ID)}) {
		t.Fatalf("a refused migration stayed: %v", got)
	}

	srv.runtime = checkStub{checked: &checked}
	var first, second Profile
	call(t, srv, "POST", "/v1/profiles/migrate-relay/save", RelayMigrationRequest{ProfileID: original.ID, Name: "Migrated"}, 201, &first)
	call(t, srv, "POST", "/v1/profiles/migrate-relay/save", req, 201, &second)
	if first.ID == original.ID || second.ID == first.ID || first.Name != "Migrated" || second.Name != "legacy (dialer-proxy)" || first.Kind != "local_yaml" {
		t.Fatalf("saved %+v and %+v from %+v", first, second, original)
	}
	if !slices.Equal(checked[1:], []int64{int64(first.ID), int64(second.ID)}) {
		t.Fatalf("checked %v", checked)
	}
	migrated, err := store.Snapshot(t.Context(), int64(first.ID))
	if err != nil {
		t.Fatal(err)
	}
	own := slices.DeleteFunc(slices.Clone(migrated.Nodes), func(n catalog.Node) bool { return n.OwnerProfile != int64(first.ID) })
	if g := migrated.Layers.Groups; len(g) != 2 || g[0].Name != "Relay-Chain" || g[0].Spec["type"] != "select" || len(own) != 3 {
		t.Fatalf("migrated profile: %+v, %d own nodes", g, len(own))
	}
	if r, err := compiler.Compile(t.Context(), migrated, compiler.Options{}); err != nil || r.Error != nil {
		t.Fatalf("the migrated profile does not compile: %v %v", err, r.Error)
	}

	if err := store.DeleteProfile(t.Context(), int64(first.ID)); err != nil {
		t.Fatal(err)
	}
	afterSource, afterSnap := stateOf(t, store, int64(original.ID))
	owned := func(snap catalog.Snapshot) catalog.Snapshot {
		snap.Nodes = slices.DeleteFunc(slices.Clone(snap.Nodes), func(n catalog.Node) bool { return n.OwnerProfile != int64(original.ID) })
		return snap
	}
	if string(afterSource) != string(beforeSource) || !reflect.DeepEqual(owned(afterSnap), owned(beforeSnap)) {
		t.Fatal("the original profile changed")
	}
	if _, err := store.Snapshot(t.Context(), int64(second.ID)); err != nil {
		t.Fatalf("deleting one migration touched another: %v", err)
	}

	var plain Profile
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "plain", Content: []byte("proxies: []\nproxy-groups:\n  - {name: S, type: select, proxies: [DIRECT]}\nrules: [MATCH,S]\n")}, 201, &plain)
	call(t, srv, "POST", "/v1/profiles/migrate-relay/save", RelayMigrationRequest{ProfileID: plain.ID}, 422, nil)
	call(t, srv, "POST", "/v1/profiles/migrate-relay/preview", RelayMigrationRequest{ProfileID: 999}, 404, nil)
}
