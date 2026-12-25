package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
)

// CreateLocalYAML makes a local YAML profile from content (createSource).
func (s *Store) CreateLocalYAML(ctx context.Context, name string, content []byte, opts RefreshOptions) (int64, RefreshReport, error) {
	if name == "" {
		name = "Local YAML"
	}
	// AutoUpdate is the column's default; only subscriptions act on it.
	return s.createSource(ctx, ProfileSettings{Kind: "local_yaml", Name: name, AutoUpdate: true}, FetchResult{Body: content}, opts)
}

// CreateSubscription makes a subscription from its first download
// (createSource). The scheduler never sees it without content, so an
// automatic refresh cannot supersede the import.
func (s *Store) CreateSubscription(ctx context.Context, p ProfileSettings, res FetchResult, opts RefreshOptions) (int64, RefreshReport, error) {
	p.Kind = "subscription"
	return s.createSource(ctx, p, res, opts)
}

// createSource makes a profile and its first content in one step: the
// source file is written and synced first (stageRaw), then one transaction
// creates the profile with its nodes, groups, rules and the file's path,
// and validates the candidate. The commit decides: a profile never refers to
// a file that is not there, and a file no profile refers to is removed, at
// once when the transaction fails (discardRaw) or by OpenStore when the
// process stopped first.
func (s *Store) createSource(ctx context.Context, p ProfileSettings, res FetchResult, opts RefreshOptions) (int64, RefreshReport, error) {
	if err := validateProfile(&p); err != nil {
		return 0, RefreshReport{}, err
	}
	sub, incoming, err := parseContent(p.Kind, res.Body)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	release, err := opts.beforeCommit(ctx)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	defer release()
	root, err := s.openDir(s.dataDir)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	// Closing the directory handle cannot lose data (stageRaw synced it), and an
	// error there must not turn a committed import into a failure.
	defer root.Close()
	path, err := stageRaw(root, "local", res.Body)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	report := RefreshReport{IdentityPlan: PlanUpdate(nil, identitiesOf(incoming)), Inserted: map[int]int64{},
		Warnings: append([]string{}, sub.Warnings...), RawRelPath: path}
	var id int64
	err = s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if id, err = insertProfile(ctx, tx, p); err != nil {
			return err
		}
		return writeContent(ctx, tx, id, refreshSource{kind: p.Kind, name: p.Name, url: p.URL, ruleSource: p.RuleSource}, sub, incoming,
			report.IdentityPlan, res, path, opts, &report)
	})
	if err != nil {
		s.discardRaw(context.WithoutCancel(ctx), &path)
		return 0, RefreshReport{}, err
	}
	return id, report, nil
}

// ReplaceLocalYAML gives a local YAML profile the content of an edit to
// revision (Source). Nodes keep their identity as in a refresh, and with it
// the user's choices and changes. ErrSourceChanged: revision is no longer
// the profile's source.
func (s *Store) ReplaceLocalYAML(ctx context.Context, id int64, revision string, content []byte, opts RefreshOptions) (RefreshReport, error) {
	return s.applyContent(ctx, id, "local_yaml", FetchResult{Body: content}, opts, func(ctx context.Context, tx *sql.Tx) (refreshSource, error) {
		src, err := readRefreshSource(ctx, tx, id)
		if err == nil && (src.kind != "local_yaml" || src.rawPath == nil || *src.rawPath != revision) {
			err = ErrSourceChanged
		}
		return src, err
	})
}

// recoverSources removes what a stopped process left behind, before the
// store serves anything: every generated source file no profile refers to,
// whether staged, published but not committed, or replaced but not yet
// released. A file a profile refers to, shared or not, and anything under
// raw/ that MimoX did not name are left alone. It runs again on every
// start, so a removal that fails now is retried then.
func (s *Store) recoverSources(ctx context.Context) error {
	used := map[string]bool{}
	if err := transaction(ctx, s.writer, nil, func(tx *sql.Tx) error {
		return each(ctx, tx, "catalog sources", `SELECT raw_rel_path FROM profiles WHERE raw_rel_path IS NOT NULL`, nil, func(r *sql.Rows) error {
			var path string
			err := r.Scan(&path)
			used[path] = true
			return err
		})
	}); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return fmt.Errorf("open catalog data root: %w", err)
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), "raw")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list catalog sources: %w", err)
	}
	for _, e := range entries {
		path := "raw/" + e.Name()
		if e.Type().IsRegular() && generatedRaw.MatchString(path) && !used[path] {
			_ = root.Remove(path)
		}
	}
	return nil
}

// sourceDir is the data directory as stageRaw writes to it.
type sourceDir interface {
	Stat(name string) (fs.FileInfo, error)
	Mkdir(name string, perm fs.FileMode) error
	Create(name string) (sourceFile, error)
	Rename(from, to string) error
	Remove(name string) error
	// Sync makes an entry made in dir (a rename, a new directory) durable.
	Sync(dir string) error
	Close() error
}

type sourceFile interface {
	io.WriteCloser
	Sync() error
}

type diskDir struct{ *os.Root }

func openDiskDir(path string) (sourceDir, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open catalog data root: %w", err)
	}
	return diskDir{root}, nil
}

func (d diskDir) Create(name string) (sourceFile, error) {
	return d.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

// Sync does nothing on Windows, which has no directory handle to flush:
// NTFS journals the change itself, and SQLite, whose commit this follows,
// does not sync directories there either.
func (d diskDir) Sync(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := d.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Source is what a subscription or local profile was last imported from.
type Source struct {
	Name, Kind string
	Text       []byte
	Revision   string // of the text: each one stored has its own
}

// ReadSource returns the stored source of a profile; with ErrNoSource only
// its name and kind.
func (s *Store) ReadSource(ctx context.Context, id int64) (Source, error) {
	var out Source
	var path *string
	if err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT name,kind,raw_rel_path FROM profiles WHERE id=? AND kind IN ('subscription','local_yaml')`, id).Scan(&out.Name, &out.Kind, &path)
	}); err != nil {
		return Source{}, err
	}
	if path == nil {
		return out, ErrNoSource
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return Source{}, fmt.Errorf("open catalog data root: %w", err)
	}
	defer root.Close()
	out.Revision = *path
	out.Text, err = fs.ReadFile(root.FS(), *path)
	return out, err
}

// ErrNoSource is a profile that has no stored source yet.
var ErrNoSource = errors.New("the profile has no stored source")
