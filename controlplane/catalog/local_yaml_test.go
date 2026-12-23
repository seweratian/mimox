package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const localSource = `proxies:
  - {name: A, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: fixture}
proxy-groups:
  - {name: Main, type: select, proxies: [A]}
rules: ["MATCH,Main"]
`

func openAt(t *testing.T, root string) *Store {
	t.Helper()
	s, err := OpenStore(t.Context(), filepath.Join(root, "catalog.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// rawFiles lists everything under root/raw, recursively, as raw/... paths.
func rawFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(root, "raw"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func profileIDs(t *testing.T, s *Store) []int64 {
	t.Helper()
	rows, err := s.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, p := range rows {
		if p.Kind != "library" {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

func TestCreateLocalYAMLCreatesTheProfileAndItsSourceTogether(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	defer s.Close()
	validated := 0
	id, report, err := s.CreateLocalYAML(t.Context(), "Mine", []byte(localSource), RefreshOptions{Validate: func(_ context.Context, snap Snapshot) error {
		validated++
		if snap.Profile.Kind != "local_yaml" || len(snap.Nodes) != 1 || len(snap.Layers.Groups) != 1 {
			t.Errorf("validated an incomplete candidate: %+v", snap.Profile)
		}
		return nil
	}})
	if err != nil || validated != 1 {
		t.Fatalf("create: %v, validated %d", err, validated)
	}
	if !generatedRaw.MatchString(report.RawRelPath) || !strings.HasPrefix(report.RawRelPath, "raw/local-") {
		t.Fatalf("source path %q", report.RawRelPath)
	}
	snap, err := s.Snapshot(t.Context(), id)
	if err != nil || snap.Profile.Name != "Mine" || len(snap.Nodes) != 1 || snap.Nodes[0].UpstreamName != "A" {
		t.Fatalf("snapshot: %+v %v", snap.Profile, err)
	}
	var path string
	var updated sql.NullInt64
	if err := s.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT raw_rel_path,last_updated_at FROM profiles WHERE id=?`, id).Scan(&path, &updated)
	}); err != nil || path != report.RawRelPath || !updated.Valid {
		t.Fatalf("profile row: %q %v %v", path, updated, err)
	}
	if body, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(body) != localSource {
		t.Fatalf("source file: %v", err)
	}
	if _, _, err := s.CreateLocalYAML(t.Context(), "Links", []byte("ss://YWVzLTEyOC1nY206eA@h.invalid:1#n\n"), RefreshOptions{}); err == nil {
		t.Fatal("a share-link list became a local YAML profile")
	}
	if got := rawFiles(t, root); !slices.Equal(got, []string{path}) {
		t.Fatalf("raw = %v", got)
	}
}

// Every failing step — the temporary file, the write, its sync, the
// rename, the directory sync, the transaction (an insert that aborts, a
// validator that refuses) — leaves neither a profile nor a file, and the
// profiles already there untouched.
func TestCreateLocalYAMLFailuresLeaveNothing(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	defer s.Close()
	keep, kept, err := s.CreateLocalYAML(t.Context(), "Keep", []byte(localSource), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected")
	steps := []string{"create", "write", "sync", "rename", "syncdir"}
	for _, step := range steps {
		failpoint = func(at string) error {
			if at == step {
				return injected
			}
			return nil
		}
		_, _, err := s.CreateLocalYAML(t.Context(), "New", []byte(localSource), RefreshOptions{})
		failpoint = func(string) error { return nil }
		if !errors.Is(err, injected) {
			t.Errorf("%s: %v", step, err)
		}
	}
	if _, _, err := s.CreateLocalYAML(t.Context(), "New", []byte(localSource), RefreshOptions{Validate: func(context.Context, Snapshot) error { return injected }}); !errors.Is(err, injected) {
		t.Errorf("validate: %v", err)
	}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TEMP TRIGGER refuse_profile BEFORE INSERT ON profiles BEGIN SELECT RAISE(ABORT,'refused'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateLocalYAML(t.Context(), "New", []byte(localSource), RefreshOptions{}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("insert: %v", err)
	}
	if got := profileIDs(t, s); !slices.Equal(got, []int64{keep}) {
		t.Fatalf("profiles = %v", got)
	}
	if got := rawFiles(t, root); !slices.Equal(got, []string{kept.RawRelPath}) {
		t.Fatalf("raw = %v", got)
	}
	if body, err := os.ReadFile(filepath.Join(root, kept.RawRelPath)); err != nil || string(body) != localSource {
		t.Fatal("an existing source changed")
	}
}

// The first import makes raw/ and syncs it into the data directory; a
// failed sync leaves neither a profile nor raw/, so the next import syncs
// it again. Once raw/ exists the step is not taken.
func TestCreateLocalYAMLSyncsTheRawDirectoryItMakes(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	defer s.Close()
	injected := errors.New("injected")
	var synced int
	failpoint = func(at string) error {
		if at == "syncparent" {
			synced++
			return injected
		}
		return nil
	}
	defer func() { failpoint = func(string) error { return nil } }()
	if _, _, err := s.CreateLocalYAML(t.Context(), "First", []byte(localSource), RefreshOptions{}); !errors.Is(err, injected) || synced != 1 {
		t.Fatalf("first import = %v, %d parent syncs", err, synced)
	}
	_, err := os.Stat(filepath.Join(root, "raw"))
	if got := profileIDs(t, s); len(got) != 0 || !os.IsNotExist(err) {
		t.Fatalf("profiles = %v, raw/ %v", got, err)
	}
	failpoint = func(at string) error {
		if at == "syncparent" {
			synced++
		}
		return nil
	}
	for range 2 {
		if _, _, err := s.CreateLocalYAML(t.Context(), "Next", []byte(localSource), RefreshOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if synced != 2 {
		t.Fatalf("%d parent syncs, want the failed one and one more", synced)
	}
}

// T16 crash points, as a stopped process leaves them, recovered by the
// next OpenStore: ① a staged temporary file, ② a published file no
// committed profile refers to, ③ a committed profile whose answer never
// reached the client, ④ a file two profiles share; and the empty shell
// of the old two-step import. Only what is MimoX's and unreferenced goes.
func TestOpenStoreRecoversAnInterruptedLocalImport(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	a, aReport, err := s.CreateLocalYAML(t.Context(), "A", []byte(localSource), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c, cReport, err := s.CreateLocalYAML(t.Context(), "C", []byte(localSource), RefreshOptions{}) // ③
	if err != nil {
		t.Fatal(err)
	}
	dataRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dataRoot.Close()
	staged, err := stageRaw(dataRoot, "local", []byte(localSource)) // ②: published, never committed
	if err != nil {
		t.Fatal(err)
	}
	var shell, borrower, sharer int64
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `INSERT INTO profiles(kind,name) VALUES('local_yaml','shell') RETURNING id`).Scan(&shell); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `INSERT INTO profiles(kind,name,rule_source,last_updated_at) VALUES('local_yaml','borrower',?,1) RETURNING id`, "borrow:"+strconv.FormatInt(shell, 10)).Scan(&borrower); err != nil {
			return err
		}
		// ④: a second profile refers to A's file (as a restore can leave it).
		return tx.QueryRowContext(t.Context(), `INSERT INTO profiles(kind,name,url,raw_rel_path,last_updated_at) VALUES('subscription','sharer','https://s.invalid',?,1) RETURNING id`, aReport.RawRelPath).Scan(&sharer)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	const hex = "0123456789abcdef0123456789abcdef"
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone := []string{
		"raw/local-" + hex + ".txt.tmp", // ① cut off mid-write
		staged,                          // ②
		"raw/" + strconv.FormatInt(a, 10) + "-" + hex + ".txt.tmp", // a refresh staged and stopped
		"raw/7-" + hex + ".txt", // replaced, never released
	}
	write(gone[0], localSource[:20])
	write(gone[2], localSource)
	write(gone[3], localSource)
	foreign := []string{
		"raw/notes.txt",
		"raw/local-" + strings.ToUpper(hex) + ".txt",
		"raw/local-" + hex + ".txt.bak",
		"raw/restore-" + hex + "/1-" + hex + ".txt",
	}
	for _, f := range foreign {
		write(f, "not ours")
	}

	for range 2 { // the second start finds nothing to do
		s = openAt(t, root)
		want := append([]string{aReport.RawRelPath, cReport.RawRelPath}, foreign...)
		slices.Sort(want)
		if got := rawFiles(t, root); !slices.Equal(got, want) {
			t.Fatalf("raw after recovery = %v\nwant %v", got, want)
		}
		if got := profileIDs(t, s); !slices.Equal(got, []int64{a, c, borrower, sharer}) {
			t.Fatalf("profiles = %v (shell %d)", got, shell)
		}
		for _, id := range []int64{a, c, sharer} {
			if _, err := s.Snapshot(t.Context(), id); err != nil {
				t.Fatalf("profile %d after recovery: %v", id, err)
			}
		}
		snap, err := s.Snapshot(t.Context(), borrower)
		if err != nil || snap.Profile.RuleSource == nil || *snap.Profile.RuleSource != "template:bypass_cn" {
			t.Fatalf("borrower of the deleted shell: %+v %v", snap.Profile.RuleSource, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range append([]string{aReport.RawRelPath, cReport.RawRelPath}, foreign...) {
		if body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err != nil || len(body) == 0 {
			t.Fatalf("%s changed: %v", f, err)
		}
	}
}

// Deleting or refreshing a profile releases its raw/local-* file
// once nothing refers to it.
func TestLocalSourceIsReleasedWithItsProfile(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	defer s.Close()
	url := "https://fixture.invalid/feed"
	a, aReport, err := s.CreateSubscription(t.Context(), ProfileSettings{Name: "A", URL: &url}, FetchResult{Body: []byte(localSource)}, RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, bReport, err := s.CreateLocalYAML(t.Context(), "B", []byte(localSource), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.RefreshSubscription(t.Context(), a, content(localSource), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := rawFiles(t, root); !slices.Contains(got, report.RawRelPath) || slices.Contains(got, aReport.RawRelPath) {
		t.Fatalf("after refresh: %v", got)
	}
	if err := s.DeleteProfile(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if got := rawFiles(t, root); !slices.Equal(got, []string{report.RawRelPath}) || slices.Contains(got, bReport.RawRelPath) {
		t.Fatalf("after delete: %v", got)
	}
}

type fetchFunc func(context.Context, FetchRequest) (FetchResult, error)

func (f fetchFunc) Fetch(ctx context.Context, r FetchRequest) (FetchResult, error) { return f(ctx, r) }

// The first import of a subscription is one commit: until it, neither the
// profile list nor the scheduler sees a row, and after it the source is
// not due again.
func TestCreateSubscriptionPublishesTheRowWithItsContent(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	defer s.Close()
	link, agent, file, interval := "https://sub.example.com/x", "agent/1", "Airport", int64(60)
	settings := ProfileSettings{URL: &link, UserAgent: &agent, AutoUpdate: true}
	res := FetchResult{Body: []byte(localSource)}
	res.FileName, res.IntervalMinutes = &file, &interval
	due := func() []DueSubscription {
		t.Helper()
		rows, err := s.DueSubscriptions(t.Context(), time.Now(), 64)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	id, report, err := s.CreateSubscription(t.Context(), settings, res, RefreshOptions{BeforeCommit: func(context.Context) (func(), error) {
		if ids, rows := profileIDs(t, s), due(); len(ids) != 0 || len(rows) != 0 {
			t.Errorf("before the commit: profiles %v, due %v", ids, rows)
		}
		return func() {}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if rows := due(); len(rows) != 0 {
		t.Fatalf("due right after the import: %v", rows)
	}
	snap, err := s.Snapshot(t.Context(), id)
	if err != nil || snap.Profile.Kind != "subscription" || snap.Profile.Name != file || len(snap.Nodes) != 1 {
		t.Fatalf("snapshot: %+v %v", snap.Profile, err)
	}
	if got := rawFiles(t, root); !slices.Equal(got, []string{report.RawRelPath}) {
		t.Fatalf("raw = %v", got)
	}
	// An ordinary refresh replaces the content and releases the first file.
	next, err := s.RefreshSubscription(t.Context(), id, fetchFunc(func(_ context.Context, r FetchRequest) (FetchResult, error) {
		if r.URL != link || r.UserAgent != agent {
			t.Errorf("refresh request = %+v", r)
		}
		return res, nil
	}), RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := rawFiles(t, root); !slices.Equal(got, []string{next.RawRelPath}) {
		t.Fatalf("raw after refresh = %v", got)
	}

	// Refused content leaves neither a profile nor a file.
	injected := errors.New("injected")
	if _, _, err := s.CreateSubscription(t.Context(), settings, res, RefreshOptions{Validate: func(context.Context, Snapshot) error { return injected }}); !errors.Is(err, injected) {
		t.Fatalf("validate: %v", err)
	}
	if ids, raw := profileIDs(t, s), rawFiles(t, root); !slices.Equal(ids, []int64{id}) || !slices.Equal(raw, []string{next.RawRelPath}) {
		t.Fatalf("after a refused import: profiles %v, raw %v", ids, raw)
	}
}

// A commit can take effect and still report an error. The profile then
// refers to the new source, so the file must stay, for a first import and
// for a refresh, and survive the next start.
func TestAmbiguousCommitKeepsTheReferencedSource(t *testing.T) {
	root := t.TempDir()
	s := openAt(t, root)
	injected := errors.New("injected")
	fetched := localSource
	fetch := fetchFunc(func(context.Context, FetchRequest) (FetchResult, error) {
		// Past the admission, whose own commit must succeed.
		failpoint = func(at string) error {
			if at == "committed" {
				return injected
			}
			return nil
		}
		return FetchResult{Body: []byte(fetched)}, nil
	})
	defer func() { failpoint = func(string) error { return nil } }()
	url := "https://s.invalid/sub"
	body, _ := fetch(t.Context(), FetchRequest{})
	_, _, err := s.CreateSubscription(t.Context(), ProfileSettings{URL: &url, AutoUpdate: true}, body, RefreshOptions{})
	failpoint = func(string) error { return nil }
	if !errors.Is(err, injected) {
		t.Fatalf("import = %v", err)
	}
	ids := profileIDs(t, s)
	if len(ids) != 1 {
		t.Fatalf("profiles = %v", ids)
	}
	check := func(what string) {
		t.Helper()
		if got, _, err := s.SourceText(t.Context(), ids[0]); err != nil || string(got) != fetched {
			t.Errorf("%s: source = %q, %v", what, got, err)
		}
	}
	check("import")
	fetched += "# changed\n"
	_, err = s.RefreshSubscription(t.Context(), ids[0], fetch, RefreshOptions{})
	failpoint = func(string) error { return nil }
	if !errors.Is(err, injected) {
		t.Fatalf("refresh = %v", err)
	}
	check("refresh")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openAt(t, root)
	defer s.Close()
	check("restart")
	if got := rawFiles(t, root); len(got) != 1 {
		t.Errorf("raw = %v", got)
	}
}
