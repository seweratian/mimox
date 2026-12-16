package catalog

import (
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

// setSelection writes sel in the current epoch.
func setSelection(t *testing.T, s *Store, profile int64, group string, sel *Selection) error {
	t.Helper()
	epoch, err := s.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s.WriteSelection(t.Context(), profile, group, epoch, sel)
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
	if err := setSelection(t, s, profile, "Main", &Selection{Member: Member{RuntimeProxy: ref}}); err != nil {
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

// The catalog keeps the last choice written: a write is refused only for
// an earlier epoch, a node outside the profile or a missing profile.
func TestWriteSelection(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, foreign := seedSelectionProfile(t, s)
	direct := &Selection{Member: Member{Builtin: ptr("DIRECT")}}
	if err := setSelection(t, s, profile, "Main", direct); err != nil {
		t.Fatal(err)
	}
	pin := &Selection{Member: Member{Node: &own}, Fixed: true}
	if err := setSelection(t, s, profile, "Main", pin); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, s, profile)["Main"]; !reflect.DeepEqual(got, *pin) {
		t.Fatalf("stored = %+v", got)
	}
	if err := setSelection(t, s, profile, "Main", &Selection{Member: Member{Node: &foreign}}); !errors.Is(err, ErrInvalidEdit) {
		t.Fatalf("foreign node = %v", err)
	}
	if err := setSelection(t, s, profile+100, "Main", direct); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing profile = %v", err)
	}
	epoch, _ := s.Epoch(ctx)
	if err := s.InvalidateInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteSelection(ctx, profile, "Main", epoch, direct); !errors.Is(err, ErrEpochMismatch) {
		t.Fatalf("earlier epoch = %v", err)
	}
	if got := stored(t, s, profile)["Main"]; !reflect.DeepEqual(got, *pin) {
		t.Fatalf("a refused write changed the choice: %+v", got)
	}
}

// A choice whose group and node are gone can still be deleted.
func TestDeleteAStaleSelection(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	profile, own, _ := seedSelectionProfile(t, s)
	if err := setSelection(t, s, profile, "Gone", &Selection{Member: Member{Node: &own}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, own); err != nil {
		t.Fatal(err)
	}
	if err := setSelection(t, s, profile, "Gone", nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored(t, s, profile)["Gone"]; ok {
		t.Fatal("the stale selection is still stored")
	}
}

func ptr[T any](v T) *T { return &v }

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
		if err := setSelection(t, s, id, group, &sel); err != nil {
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
