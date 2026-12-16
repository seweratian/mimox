package compiler_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func TestData02DartRefresh(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "v3a", "data02")
	var expected struct {
		ProfileID      int64 `json:"profileId,string"`
		RevisionBefore string
		PhaseOne       struct {
			Old struct {
				ID                     int64 `json:"id,string"`
				Type, Name, Core, Full string
				UpstreamID             *string
			}
			Incoming catalog.Config
			ID       int64 `json:"id,string"`
			Step     string
		}
		Compiles []struct {
			ProfileID  int64 `json:"profileId,string"`
			PlanID     string
			Selections map[string]string
		}
	}
	var raw map[string]any
	readJSON(t, filepath.Join(fixture, "expected.json"), &expected)
	readJSON(t, filepath.Join(fixture, "expected.json"), &raw)
	t.Run("Dart upstream ID oracle", func(t *testing.T) {
		p := expected.PhaseOne
		fp, err := catalog.FingerprintOf(p.Incoming)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := p.Incoming["x-id"].(string)
		fresh := catalog.IncomingIdentity{Type: p.Incoming["type"].(string), Name: p.Incoming["name"].(string), Fingerprint: fp, UpstreamID: &id}
		old := catalog.StoredIdentity{ID: p.Old.ID, Type: p.Old.Type, Name: p.Old.Name, UpstreamID: p.Old.UpstreamID,
			Fingerprint: catalog.Fingerprint{Core: p.Old.Core, Full: p.Old.Full}, HasUserData: true}
		if got := catalog.PlanUpdate([]catalog.StoredIdentity{old}, []catalog.IncomingIdentity{fresh}).Matched[0]; got.ID != p.ID || got.Step != p.Step {
			t.Fatalf("upstream ID match = %+v; want %d via %s", got, p.ID, p.Step)
		}
	})
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "catalog.db")
	db, err := os.ReadFile(filepath.Join(fixture, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, db, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.OpenStore(ctx, path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Read(ctx, func(tx *sql.Tx) error {
		revision, err := catalog.Revision(ctx, tx)
		if err == nil && revision != expected.RevisionBefore {
			t.Errorf("revision %s, Dart oracle %s", revision, expected.RevisionBefore)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(fixture, "incoming.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	report, err := store.ApplySubscriptionContent(ctx, expected.ProfileID, catalog.FetchResult{Body: body}, catalog.RefreshOptions{Validate: compiler.ValidateSource})
	if err != nil {
		t.Fatal(err)
	}
	sameGolden(t, "report", map[string]int{"matched": len(report.Matched), "inserted": len(report.Inserted), "deleted": len(report.Deletes),
		"stale": len(report.Stale), "needsReview": len(report.NeedsReview), "duplicates": len(report.Duplicates)}, raw["report"])
	matched := map[string]string{}
	for i, m := range report.Matched {
		matched[strconv.Itoa(i)] = strconv.FormatInt(m.ID, 10)
	}
	inserted := map[string]string{}
	for i, id := range report.Inserted {
		inserted[strconv.Itoa(i)] = strconv.FormatInt(id, 10)
	}
	ids := func(rows []int64) []string {
		out := make([]string, len(rows))
		for i, id := range rows {
			out[i] = strconv.FormatInt(id, 10)
		}
		return out
	}
	sameGolden(t, "identity", map[string]any{"matched": matched, "inserted": inserted, "deleted": ids(report.Deletes), "stale": ids(report.Stale),
		"needsReview": ids(report.NeedsReview)}, raw["identity"])
	if err := store.Read(ctx, func(tx *sql.Tx) error {
		for _, projection := range []struct{ key, sql string }{
			{"nodes", `SELECT json_object('id',CAST(id AS TEXT),'ownerProfile',CAST(owner_profile AS TEXT),'type',type,'upstreamName',upstream_name,
                'fpFull',fp_full,'fpCore',fp_core,'userPatch',json(user_patch),'engine',engine,'remark',remark,'sortOrder',sort_order,
                'stale',json(CASE stale WHEN 1 THEN 'true' ELSE 'false' END),
                'needsReview',json(CASE needs_review WHEN 1 THEN 'true' ELSE 'false' END)) FROM nodes ORDER BY id`},
			{"selections", `SELECT json_object('profileId',CAST(profile_id AS TEXT),'groupName',group_name,'member',json(member),
                'fixed',json(CASE fixed WHEN 1 THEN 'true' ELSE 'false' END)) FROM selections ORDER BY profile_id,group_name`},
			{"borrowMap", `SELECT json_object('profileId',CAST(profile_id AS TEXT),'sourceProfileId',CAST(source_profile_id AS TEXT),'groupName',group_name,
                'mode',mode,'memberIds',json(member_ids_json),'userSet',json(CASE user_set WHEN 1 THEN 'true' ELSE 'false' END))
                FROM borrow_group_map ORDER BY profile_id,group_name`},
		} {
			got, err := readProjection(ctx, tx, projection.sql)
			if err != nil {
				return err
			}
			sameGolden(t, projection.key, got, raw[projection.key])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range expected.Compiles {
		snap, err := store.Snapshot(ctx, want.ProfileID)
		if err != nil {
			t.Fatal(err)
		}
		result, err := compiler.Compile(ctx, snap, compiler.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if result.Error != nil {
			t.Fatalf("profile %d rejected: %s", want.ProfileID, *result.Error)
		}
		if result.PlanID == nil || *result.PlanID != want.PlanID {
			gotID := "<nil>"
			if result.PlanID != nil {
				gotID = *result.PlanID
			}
			t.Errorf("profile %d plan ID differs from expected: got %s, want %s", want.ProfileID, gotID, want.PlanID)
		}
		members := map[string]string{}
		for group, intent := range result.Selections {
			members[group] = intent.Member
		}
		sameGolden(t, "selections", members, want.Selections)
	}
}

func readProjection(ctx context.Context, tx *sql.Tx, query string) ([]any, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var row any
		if err := compiler.DecodeJSON([]byte(raw), &row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sameGolden(t *testing.T, field string, got, want any) {
	t.Helper()
	normalize := func(value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var decoded any
		if err := compiler.DecodeJSON(data, &decoded); err != nil {
			t.Fatal(err)
		}
		canonical, err := compiler.CanonicalJSON(decoded)
		if err != nil {
			t.Fatal(err)
		}
		return canonical
	}
	a, b := normalize(got), normalize(want)
	if a != b {
		t.Errorf("%s\n got %s\nwant %s", field, a, b)
	}
}

func TestData02DartShareLinks(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "v3a", "data02", "links.json")
	var oracle struct {
		Body  string
		Nodes []any
	}
	readJSON(t, fixture, &oracle)
	parsed, err := catalog.ParseSubscription([]byte(oracle.Body))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Format != catalog.FormatBase64Links || len(parsed.Nodes) != len(oracle.Nodes) || len(parsed.Warnings) != 0 {
		t.Fatalf("unexpected subscription projection: %s, %d nodes, %d warnings", parsed.Format, len(parsed.Nodes), len(parsed.Warnings))
	}
	for i, n := range parsed.Nodes {
		fp, err := catalog.SubscriptionFingerprint(n)
		if err != nil {
			t.Fatal(err)
		}
		sameGolden(t, n.Name, catalog.Config{
			"spec": n.Spec, "xray": n.XrayOutbound, "name": n.Name, "type": n.Type,
			"caps": n.Caps, "core": fp.Core, "full": fp.Full,
		}, oracle.Nodes[i])
	}
}
