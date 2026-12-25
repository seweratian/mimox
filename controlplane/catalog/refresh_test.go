package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func sourceBody(name string) []byte {
	return fmt.Appendf(nil, "proxies:\n  - {name: %s, type: ss, server: fixture.invalid, port: 443, cipher: aes-128-gcm, password: fixture}\nproxy-groups:\n  - {name: Main, type: select, proxies: [%s]}\nrules: [\"MATCH,Main\"]\n", name, name)
}

// content is a subscription server that always answers with these bytes.
type content []byte

func (c content) Fetch(context.Context, FetchRequest) (FetchResult, error) {
	return FetchResult{Body: c}, nil
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	root := t.TempDir()
	s, err := OpenStore(t.Context(), filepath.Join(root, "schema #%.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func seedRefresh(t *testing.T, s *Store, url string) (int64, RefreshReport) {
	t.Helper()
	id, report, err := s.CreateSubscription(t.Context(), ProfileSettings{Name: "Fixture", URL: &url}, FetchResult{Body: sourceBody("Initial")}, RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return id, report
}

func TestRefreshRejectsPreviousResponse(t *testing.T) {
	for _, transition := range []struct {
		name   string
		want   error
		change func(context.Context, *Store, int64, RefreshReport, string) error
	}{
		{"newer response commits", ErrSuperseded, func(ctx context.Context, s *Store, id int64, _ RefreshReport, _ string) error {
			_, err := s.RefreshSubscription(ctx, id, HTTPFetcher{}, RefreshOptions{})
			return err
		}},
		{"source URL changes", ErrSourceChanged, func(ctx context.Context, s *Store, id int64, _ RefreshReport, raw string) error {
			updated := ptr(raw + "/new")
			return s.PatchProfile(ctx, id, ProfilePatch{URL: &updated})
		}},
		{"catalog epoch changes", ErrStaleEpoch, func(ctx context.Context, s *Store, _ int64, _ RefreshReport, _ string) error {
			return s.Write(ctx, func(tx *sql.Tx) error { return BumpEpoch(ctx, tx) })
		}},
		{"node patch changes", ErrRevisionConflict, func(ctx context.Context, s *Store, _ int64, seed RefreshReport, _ string) error {
			return s.PatchNode(ctx, seed.Inserted[0], NodePatch{UserPatch: &Config{"udp": true}})
		}},
	} {
		t.Run(transition.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			var first sync.Once
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				isFirst := false
				first.Do(func() { isFirst = true; close(started) })
				name := "Newer"
				if isFirst {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					name = "Older"
				}
				if r.Header.Get("User-Agent") != "clash.meta" {
					t.Error("unexpected user agent")
				}
				if _, err := w.Write(sourceBody(name)); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			defer unblock()
			s := openTestStore(t)
			id, seed := seedRefresh(t, s, srv.URL)
			done := make(chan error, 1)
			go func() { _, err := s.RefreshSubscription(ctx, id, HTTPFetcher{}, RefreshOptions{}); done <- err }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err := transition.change(ctx, s, id, seed, srv.URL); err != nil {
				t.Fatal(err)
			}
			unblock()
			select {
			case err := <-done:
				if !errors.Is(err, transition.want) {
					t.Fatalf("got %v, want %v", err, transition.want)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			snap, err := s.Snapshot(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			want := "Initial"
			rawCount := 1
			if transition.want == ErrSuperseded {
				want = "Newer"
			}
			if len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != want || snap.Nodes[0].ID != seed.Inserted[0] {
				t.Fatalf("unexpected stored nodes: %+v", snap.Nodes)
			}
			if transition.want == ErrRevisionConflict && snap.Nodes[0].UserPatch["udp"] != true {
				t.Fatal("concurrent patch was lost")
			}
			entries, err := os.ReadDir(filepath.Join(s.DataDir(), "raw"))
			if err != nil || len(entries) != rawCount {
				t.Fatalf("uncommitted raw escaped cleanup: %v, %v", entries, err)
			}
		})
	}
}

func TestOpenStoreCreatesTheSchemaAndEnforcesFK(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	check := func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version != 7 {
			return fmt.Errorf("wrong schema version %d", version)
		}
		rows, err := tx.QueryContext(ctx, `SELECT sql FROM sqlite_schema WHERE type='table'
            AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'mimox_%' ORDER BY rowid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var tables int
		for rows.Next() {
			var ddl string
			if err := rows.Scan(&ddl); err != nil {
				return err
			}
			if ddl == "" {
				return errors.New("missing schema definition")
			}
			tables++
		}
		if tables != 11 {
			return fmt.Errorf("wrong table count %d", tables)
		}
		return rows.Err()
	}
	if err := s.Read(ctx, check); err != nil {
		t.Fatal(err)
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO selections(profile_id,group_name,member) VALUES(999,'missing','{"builtin":"DIRECT"}')`)
		return err
	})
	if err == nil {
		t.Fatal("foreign key failure expected")
	}
}

func TestRevisionIgnoresTelemetryAndTracksNodeAllocator(t *testing.T) {
	s := openTestStore(t)
	id, _ := seedRefresh(t, s, "https://fixture.invalid/feed")
	ctx := t.Context()
	read := func() string {
		var revision string
		err := s.Read(ctx, func(tx *sql.Tx) error {
			var err error
			revision, err = Revision(ctx, tx)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return revision
	}
	before := read()
	telemetry := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE profiles SET last_updated_at=1,info_download=12 WHERE id=?`, id)
		return err
	})
	if telemetry != nil {
		t.Fatal(telemetry)
	}
	if after := read(); before != after {
		t.Fatal("telemetry affected revision")
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sqlite_sequence SET seq=seq+1 WHERE name='nodes'`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := read(); after == before {
		t.Fatal("node allocator was omitted from revision")
	}
}

func TestRefreshPreservesMatchedSortOrder(t *testing.T) {
	s := openTestStore(t)
	id, first := seedRefresh(t, s, "https://fixture.invalid/source")
	node := first.Inserted[0]
	ctx := t.Context()
	err := s.Write(ctx, func(tx *sql.Tx) error { return changeRow(ctx, tx, "UPDATE nodes SET sort_order=47 WHERE id=?", node) })
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.RefreshSubscription(ctx, id, content(sourceBody("Renamed")), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if report.Matched[0].ID != node || snap.Nodes[0].SortOrder != 47 {
		t.Fatalf("refresh changed matched identity or order: %+v", snap.Nodes)
	}
}

func TestRefreshPersistsAndUsesUpstreamID(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	url := "https://fixture.invalid/feed"
	raw := func(name, host string) []byte {
		return fmt.Appendf(nil, "proxies: [{name: %s, type: ss, server: %s, port: 443, cipher: aes-128-gcm, password: fixture, x-id: stable}]\n",
			name, host)
	}
	id, first, err := s.CreateSubscription(ctx, ProfileSettings{Name: "Fixture", URL: &url}, FetchResult{Body: raw("Before", "one.invalid")}, RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	remark := ptr("display")
	if err := s.PatchNode(ctx, first.Inserted[0], NodePatch{Remark: &remark}); err != nil {
		t.Fatal(err)
	}
	second, err := s.RefreshSubscription(ctx, id, content(raw("After", "two.invalid")), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if match := second.Matched[0]; match.ID != first.Inserted[0] || match.Step != "upstreamId" {
		t.Fatalf("match = %+v, expected the same stored ID via upstreamId", match)
	}
	snap, err := s.Snapshot(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].Remark == nil || *snap.Nodes[0].Remark != *remark || snap.Nodes[0].UpstreamName != "After" {
		t.Fatal("stable upstream identity did not retain the edited node")
	}
}

func TestRefreshAndDeletePreserveBorrowPicks(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	a, _ := seedRefresh(t, s, "https://example.org/a")
	b, _ := seedRefresh(t, s, "https://example.org/b")
	c, _ := seedRefresh(t, s, "https://example.org/c")
	source := fmt.Sprintf("borrow:%d", b)
	ptr := &source
	if err := s.PatchProfile(ctx, a, ProfilePatch{RuleSource: &ptr}); err != nil {
		t.Fatal(err)
	}
	node := func(id int64) int64 {
		d, err := s.Detail(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d.Nodes[0].ID
	}
	first, second, third := node(a), node(c), node(b)
	if err := s.SetBorrowEntry(ctx, a, b, "Main", BorrowEntry{Mode: "pick", NodeIDs: []int64{first, second, third}, UserSet: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshSubscription(ctx, a, content(sourceBody("Initial")), RefreshOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProfile(ctx, c); err != nil {
		t.Fatal(err)
	}
	d, err := s.Detail(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if d.Profile.RuleSource == nil || *d.Profile.RuleSource != source {
		t.Error("refresh lost rule source")
	}
	if len(d.Borrow) != 1 || !slices.Equal(d.Borrow[0].NodeIDs, []int64{first, third}) {
		t.Fatalf("dangling borrow picks: %+v", d.Borrow)
	}
}

// A node the user hid, or put on an engine, waits for its return as a
// favourite does: leaving the subscription for a while loses neither.
func TestRefreshKeepsHiddenAndEngineChoices(t *testing.T) {
	for name, edit := range map[string]NodePatch{
		"hidden": {Hidden: ptr(true)},
		"engine": {Engine: ptr("mihomo")},
	} {
		t.Run(name, func(t *testing.T) {
			s, ctx := openTestStore(t), t.Context()
			id, first := seedRefresh(t, s, "https://fixture.invalid/source")
			node := first.Inserted[0]
			if err := s.PatchNode(ctx, node, edit); err != nil {
				t.Fatal(err)
			}
			before, err := s.Node(ctx, node)
			if err != nil {
				t.Fatal(err)
			}
			gone := bytes.ReplaceAll(sourceBody("Other"), []byte("fixture.invalid"), []byte("other.invalid"))
			for _, body := range [][]byte{gone, sourceBody("Initial")} {
				if _, err := s.RefreshSubscription(ctx, id, content(body), RefreshOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			after, err := s.Node(ctx, node)
			if err != nil || after.Stale || after.Hidden != before.Hidden || after.Engine != before.Engine {
				t.Fatalf("node after its return = %+v (%v), want the choice kept", after, err)
			}
		})
	}
}
