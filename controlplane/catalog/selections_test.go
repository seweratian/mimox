package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

// seedSelectionProfile makes a local profile with one own node, a node of
// another profile, and returns their IDs.
func seedSelectionProfile(t *testing.T, s *Store) (profile, own, foreign int64) {
	t.Helper()
	ctx := t.Context()
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO profiles(kind,name,last_updated_at) VALUES('local_yaml','a',1) RETURNING id`).Scan(&profile); err != nil {
			return err
		}
		var other int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO profiles(kind,name,last_updated_at) VALUES('local_yaml','b',1) RETURNING id`).Scan(&other); err != nil {
			return err
		}
		insert := `INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core) VALUES(?,'yaml','ss',?,?,?) RETURNING id`
		if err := tx.QueryRowContext(ctx, insert, profile, "HK", "f1", "c1").Scan(&own); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, insert, other, "JP", "f2", "c2").Scan(&foreign); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO groups(profile_id,source,name,spec_json,members_json) VALUES(?,'yaml','Main','{"type":"select"}','[]')`, profile)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return profile, own, foreign
}

func stored(t *testing.T, s *Store, profile int64) map[string]Selection {
	t.Helper()
	snap, err := s.Snapshot(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	return snap.Selections
}

func TestRuntimeProxyMemberRoundTripsThroughSQLite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "c.db")
	s, err := OpenStore(t.Context(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	profile, _, _ := seedSelectionProfile(t, s)
	ref := &RuntimeProxyRef{Group: "Main", Name: "sub-a 01", ProviderKind: "proxy", Provider: "sub-a"}
	base, err := s.SelectionBase(t.Context(), profile, "Main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSelection(t.Context(), SelectionWrite{ProfileID: profile, Group: "Main",
		Selection: &Selection{Member: Member{RuntimeProxy: ref}}, Base: base}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(t.Context(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := stored(t, s, profile)["Main"].Member.RuntimeProxy
	if got == nil || *got != *ref {
		t.Fatalf("runtime proxy after reopen = %+v, want %+v", got, ref)
	}
}

func TestMemberRequiresExactlyOneReference(t *testing.T) {
	for _, raw := range []string{`{}`, `{"node":1,"group":"x"}`, `{"runtimeProxy":{"group":"g"}}`,
		`{"runtimeProxy":{"group":"g","name":"n","provider":"p"}}`, `{"runtimeProxy":{"group":"g","name":"n","providerKind":"rule","provider":"p"}}`} {
		var m Member
		if err := m.UnmarshalJSON([]byte(raw)); err == nil {
			t.Errorf("%s decoded as %+v", raw, m)
		}
	}
	if _, err := (Member{}).MarshalJSON(); err == nil {
		t.Error("an empty member encoded")
	}
}

func TestWriteSelectionCAS(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, foreign := seedSelectionProfile(t, s)
	base, err := s.SelectionBase(ctx, profile, "Main")
	if err != nil || base.Version != 0 {
		t.Fatalf("base = %+v, %v", base, err)
	}
	sel := &Selection{Member: Member{Node: &own}}

	// An offline edit between the runtime read and its write supersedes it.
	if err := s.SetSelection(ctx, profile, "Main", Selection{Member: Member{Builtin: ptr("DIRECT")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Main", Selection: sel, Base: base}); !errors.Is(err, ErrSelectionSuperseded) {
		t.Fatalf("stale write = %v, want superseded", err)
	}
	if got := stored(t, s, profile)["Main"].Member.Builtin; got == nil || *got != "DIRECT" {
		t.Fatalf("superseded write changed the newer choice: %+v", stored(t, s, profile))
	}

	base, _ = s.SelectionBase(ctx, profile, "Main")
	version, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Main", Selection: sel, Base: base})
	if err != nil || version != base.Version+1 {
		t.Fatalf("write = %d, %v", version, err)
	}

	// A node of another profile is refused.
	base, _ = s.SelectionBase(ctx, profile, "Main")
	if _, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Main", Selection: &Selection{Member: Member{Node: &foreign}}, Base: base}); !errors.Is(err, ErrInvalidEdit) {
		t.Fatalf("foreign node = %v", err)
	}

	// A structure change refuses a write that read the older structure.
	if _, err := s.writer.ExecContext(ctx, `UPDATE groups SET members_json='["x"]' WHERE profile_id=?`, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Main", Selection: sel, Base: base}); !errors.Is(err, ErrStructureMismatch) {
		t.Fatalf("structure change = %v", err)
	}

	// A new epoch refuses it too and starts a fresh version space.
	base, _ = s.SelectionBase(ctx, profile, "Main")
	if err := s.InvalidateInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Main", Selection: sel, Base: base}); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("epoch change = %v", err)
	}
	fresh, _ := s.SelectionBase(ctx, profile, "Main")
	if fresh.Epoch != base.Epoch+1 || fresh.Version != 0 {
		t.Fatalf("after a new epoch the base is %+v", fresh)
	}
}

func TestDeleteStaleSelectionLeavesTombstone(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, _ := seedSelectionProfile(t, s)
	if err := s.SetSelection(ctx, profile, "Gone", Selection{Member: Member{Node: &own}}); err != nil {
		t.Fatal(err)
	}
	// The node and the group disappear; deleting the choice still works.
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, own); err != nil {
		t.Fatal(err)
	}
	base, _ := s.SelectionBase(ctx, profile, "Gone")
	version, err := s.WriteSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Gone", Base: base})
	if err != nil || version != base.Version+1 {
		t.Fatalf("delete = %d, %v", version, err)
	}
	if _, ok := stored(t, s, profile)["Gone"]; ok {
		t.Fatal("the stale selection is still stored")
	}
	// A pending select that read the version before the delete cannot revive it.
	result, err := s.ApplyPendingSelection(ctx, SelectionWrite{ProfileID: profile, Group: "Gone",
		Selection: &Selection{Member: Member{Builtin: ptr("DIRECT")}}, Base: base})
	if err != nil || result != PendingSuperseded {
		t.Fatalf("pending after tombstone = %v, %v", result, err)
	}
}

func TestApplyPendingSelection(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, _ := seedSelectionProfile(t, s)
	write := func(base SelectionBase, sel *Selection) SelectionWrite {
		return SelectionWrite{ProfileID: profile, Group: "Main", Selection: sel, Base: base}
	}
	sel := &Selection{Member: Member{Node: &own}, Fixed: true}
	apply := func(w SelectionWrite, want PendingResult) {
		t.Helper()
		got, err := s.ApplyPendingSelection(ctx, w)
		if err != nil || got != want {
			t.Fatalf("apply = %v, %v; want %v", got, err, want)
		}
	}
	base, _ := s.SelectionBase(ctx, profile, "Main")
	apply(write(base, sel), PendingApplied)
	// Retrying the same write (its first commit was not observed) is idempotent.
	apply(write(base, sel), PendingAlreadyApplied)
	// Fixed is part of the value: the same member unfixed was not applied.
	apply(write(base, &Selection{Member: sel.Member}), PendingSuperseded)
	// A delete that already happened is idempotent as well.
	base, _ = s.SelectionBase(ctx, profile, "Main")
	apply(write(base, nil), PendingApplied)
	apply(write(base, nil), PendingAlreadyApplied)
	// A version this catalog never issued is left alone.
	ahead := base
	ahead.Version += 10
	apply(write(ahead, sel), PendingUnresolved)
	// A pending write from before a restore is obsolete.
	if err := s.InvalidateInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	apply(write(base, sel), PendingObsolete)
	// So is one for a changed structure or a deleted profile.
	base, _ = s.SelectionBase(ctx, profile, "Main")
	if _, err := s.writer.ExecContext(ctx, `UPDATE profiles SET primary_group='Main' WHERE id=?`, profile); err != nil {
		t.Fatal(err)
	}
	apply(write(base, sel), PendingObsolete)
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM profiles WHERE id=?`, profile); err != nil {
		t.Fatal(err)
	}
	apply(write(base, sel), PendingObsolete)
}

func TestProfileStructureRevisionScope(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, foreign := seedSelectionProfile(t, s)
	revision := func() string {
		t.Helper()
		var out string
		if err := s.Read(ctx, func(tx *sql.Tx) error {
			var err error
			out, err = ProfileStructureRevision(ctx, tx, profile)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.writer.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	before := revision()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE nodes SET last_delay_ms=12, last_tested_at=1, favorite=1 WHERE id=?`, []any{own}},
		{`UPDATE profiles SET last_updated_at=5, info_upload=1, sort_order=9, name='renamed', url='http://x' WHERE id=?`, []any{profile}},
		{`INSERT INTO selections(profile_id,group_name,member) VALUES(?,'Main','{"builtin":"DIRECT"}')`, []any{profile}},
		{`UPDATE nodes SET remark='other profile' WHERE id=?`, []any{foreign}},
		{`INSERT INTO overrides(name,scope,profile_id,kind,content,enabled) VALUES('off','profile',?,'yaml_merge','{}',0)`, []any{profile}},
	} {
		exec(q.sql, q.args...)
		if after := revision(); after != before {
			t.Fatalf("%s changed the structure revision", q.sql)
		}
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE nodes SET remark='renamed' WHERE id=?`, []any{own}},
		{`INSERT INTO group_additions(profile_id,group_name,member) VALUES(?,'Main','{"node":` + itoa(foreign) + `}')`, []any{profile}},
		{`UPDATE nodes SET mihomo_spec='{"server":"b"}' WHERE id=?`, []any{foreign}},
		{`INSERT INTO overrides(name,scope,kind,content) VALUES('g','global','yaml_merge','{}')`, nil},
		{`INSERT INTO providers(profile_id,kind,name,spec_json,source) VALUES(?,'proxy','sub','{}','yaml')`, []any{profile}},
	} {
		exec(q.sql, q.args...)
		after := revision()
		if after == before {
			t.Fatalf("%s did not change the structure revision", q.sql)
		}
		before = after
	}
}

func ptr[T any](v T) *T { return &v }

func itoa(v int64) string {
	b, _ := CanonicalJSON(v)
	return b
}

// T19: a refresh keeps every choice that is still valid: a node by its
// stored ID, a Fixed pin, and a provider node by its runtime identity, even
// when the subscription reorders its nodes and adds one.
func TestRefreshKeepsValidSelections(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	id, err := s.CreateProfile(ctx, ProfileSettings{Kind: "local_yaml", Name: "Fixture"})
	if err != nil {
		t.Fatal(err)
	}
	body := func(names ...string) []byte {
		out := "proxies:\n"
		for _, n := range names {
			out += "  - {name: " + n + ", type: ss, server: " + n + ".invalid, port: 443, cipher: aes-128-gcm, password: fixture}\n"
		}
		return []byte(out + `proxy-providers:
  sub-a: {type: http, url: "https://fixture.invalid/a", interval: 3600}
proxy-groups:
  - {name: Main, type: select, proxies: [A, B]}
  - {name: Auto, type: url-test, proxies: [A, B], url: "https://fixture.invalid/t", interval: 300}
  - {name: Dyn, type: select, use: [sub-a]}
rules: [MATCH,Main]
`)
	}
	first, err := s.ApplySubscriptionContent(ctx, id, FetchResult{Body: body("A", "B")}, RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a, b := first.Inserted[0], first.Inserted[1]
	want := map[string]Selection{
		"Main": {Member: Member{Node: &b}},
		"Auto": {Member: Member{Node: &a}, Fixed: true},
		"Dyn":  {Member: Member{RuntimeProxy: &RuntimeProxyRef{Group: "Dyn", Name: "remote 01", ProviderKind: "proxy", Provider: "sub-a"}}},
	}
	for group, sel := range want {
		if err := s.SetSelection(ctx, id, group, sel); err != nil {
			t.Fatalf("%s: %v", group, err)
		}
	}
	if _, err := s.ApplySubscriptionContent(ctx, id, FetchResult{Body: body("C", "B", "A")}, RefreshOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, s, id); !reflect.DeepEqual(got, want) {
		t.Fatalf("after refresh: %+v, want %+v", got, want)
	}
}
