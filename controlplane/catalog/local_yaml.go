package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
)

// failpoint lets tests fail a named step of a source write: syncparent,
// create, write, sync, rename, syncdir. It is never set outside tests.
var failpoint = func(string) error { return nil }

// CreateLocalYAML makes a local YAML profile from content in one step: the
// source file is written and synced first (stageRaw), then one transaction
// creates the profile with its nodes, groups, rules and the file's path,
// and validates the candidate. Either both exist or neither does: if the
// transaction fails the file is removed, and if the process stops before
// the commit, OpenStore removes the file nobody refers to.
func (s *Store) CreateLocalYAML(ctx context.Context, name string, content []byte, opts RefreshOptions) (int64, RefreshReport, error) {
	if name == "" {
		name = "Local YAML"
	}
	sub, incoming, err := parseContent(content)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	if sub.Format != FormatClashYAML {
		return 0, RefreshReport{}, fmt.Errorf("local YAML source requires Clash YAML")
	}
	release, err := opts.beforeCommit(ctx)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	defer release()
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return 0, RefreshReport{}, fmt.Errorf("open catalog data root: %w", err)
	}
	// Closing the directory handle cannot lose data (stageRaw synced it), and an
	// error there must not turn a committed import into a failure.
	defer root.Close()
	path, err := stageRaw(root, "local", content)
	if err != nil {
		return 0, RefreshReport{}, err
	}
	report := RefreshReport{IdentityPlan: PlanUpdate(nil, identitiesOf(incoming)), Inserted: map[int]int64{},
		Warnings: append([]string{}, sub.Warnings...), RawRelPath: path}
	var id int64
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO profiles(kind,name) VALUES('local_yaml',?) RETURNING id`, name).Scan(&id); err != nil {
			return fmt.Errorf("insert profile: %w", err)
		}
		return writeContent(ctx, tx, id, refreshSource{kind: "local_yaml", name: name}, sub, incoming, report.IdentityPlan,
			FetchResult{Body: content}, path, opts, &report)
	})
	if err != nil {
		if removeErr := root.Remove(path); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove uncommitted source: %w", removeErr))
		}
		return 0, RefreshReport{}, err
	}
	return id, report, nil
}

// recoverSources finishes what a stopped process left behind, before the
// store serves anything: a local YAML profile that never got its content
// (an empty shell of the old two-step import) is deleted, and every
// generated source file no profile refers to — staged, published but not
// committed, or replaced but not yet released — is removed. A file a
// profile refers to, shared or not, and anything under raw/ that MimoX did
// not name are left alone. It runs again on every start, so a removal that
// fails now is retried then.
func (s *Store) recoverSources(ctx context.Context) error {
	used := map[string]bool{}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM profiles WHERE kind='local_yaml' AND raw_rel_path IS NULL AND last_updated_at IS NULL`)
		if err != nil {
			return err
		}
		var shells []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return errors.Join(err, rows.Close())
			}
			shells = append(shells, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range shells {
			if _, err := deleteProfile(ctx, tx, id); err != nil {
				return fmt.Errorf("delete empty local profile %d: %w", id, err)
			}
		}
		rows, err = tx.QueryContext(ctx, `SELECT raw_rel_path FROM profiles WHERE raw_rel_path IS NOT NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				return errors.Join(err, rows.Close())
			}
			used[path] = true
		}
		return errors.Join(rows.Err(), rows.Close())
	})
	if err != nil {
		return fmt.Errorf("recover catalog sources: %w", err)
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

// syncDir makes an entry made in dir (a rename, a new directory) durable.
// Windows has no directory handle to flush: NTFS journals the change
// itself, and SQLite, whose commit this follows, does not sync directories
// there either.
func syncDir(root *os.Root, dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// SourceText returns the source a subscription or local profile was last
// imported from, as stored, and the profile's name.
func (s *Store) SourceText(ctx context.Context, id int64) ([]byte, string, error) {
	var path *string
	var name string
	if err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT raw_rel_path,name FROM profiles WHERE id=? AND kind IN ('subscription','local_yaml')`, id).Scan(&path, &name)
	}); err != nil {
		return nil, "", err
	}
	if path == nil {
		return nil, name, ErrNoSource
	}
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return nil, "", fmt.Errorf("open catalog data root: %w", err)
	}
	defer root.Close()
	data, err := fs.ReadFile(root.FS(), *path)
	return data, name, err
}

// ErrNoSource is a profile that has no stored source yet.
var ErrNoSource = errors.New("the profile has no stored source")
