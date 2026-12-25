package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const schemaVersion = 7

//go:embed schema_v7.sql
var schemaV7 string

// migrateV6 leaves out what schema 6 stored and nothing reads. The process
// rules that forced a policy group or one protocol, which nothing can run,
// stay as disabled plain rules the user may enable.
//
//go:embed migrate_v6.sql
var migrateV6 string

// prepareSchema creates an empty catalog or brings a schema 6 one, the
// schema of 3.0.x, to schema 7. Earlier versions refuse the result, so a
// copy of the old catalog and its source files is left beside it first.
func prepareSchema(ctx context.Context, db *sql.DB, path, dataDir string) error {
	version, err := storedVersion(ctx, db)
	if err != nil {
		return err
	}
	if version == 6 {
		kept := fmt.Sprintf("%s.v%d", strings.TrimSuffix(path, filepath.Ext(path)), version)
		if err := keepSources(ctx, db, dataDir, kept+".raw"); err != nil {
			return fmt.Errorf("keep the schema 6 sources: %w", err)
		}
		if err := keepCopy(ctx, db, kept+filepath.Ext(path)); err != nil {
			return fmt.Errorf("keep the schema 6 catalog: %w", err)
		}
	}
	return transaction(ctx, db, nil, func(tx *sql.Tx) error {
		version, err := storedVersion(ctx, tx)
		if err != nil {
			return err
		}
		switch version {
		case schemaVersion:
			return nil
		case 0:
			err = createSchema(ctx, tx)
		case 6:
			err = migrateSchema6(ctx, tx)
		default:
			err = fmt.Errorf("catalog schema %d: expected 6 or %d", version, schemaVersion)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
		return err
	})
}

func storedVersion(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (version int, err error) {
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read catalog schema version: %w", err)
	}
	return version, nil
}

func migrateSchema6(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, migrateV6); err != nil {
		return fmt.Errorf("migrate schema 6: %w", err)
	}
	if err := deleteEmptyImports(ctx, tx); err != nil {
		return err
	}
	return SettleChainDNS(ctx, tx)
}

// deleteEmptyImports drops the local YAML profiles that never got their
// content: 3.0.x made the profile first, and could stop before the rest.
func deleteEmptyImports(ctx context.Context, tx *sql.Tx) error {
	var empty []int64
	if err := each(ctx, tx, "empty local profiles", `SELECT id FROM profiles
        WHERE kind='local_yaml' AND raw_rel_path IS NULL AND last_updated_at IS NULL`, nil, func(r *sql.Rows) error {
		var id int64
		err := r.Scan(&id)
		empty = append(empty, id)
		return err
	}); err != nil {
		return err
	}
	for _, id := range empty {
		if _, err := deleteProfile(ctx, tx, id); err != nil {
			return fmt.Errorf("delete empty local profile %d: %w", id, err)
		}
	}
	return nil
}

func createSchema(ctx context.Context, tx *sql.Tx) error {
	var existing int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&existing); err != nil {
		return err
	}
	if existing != 0 {
		return errors.New("schema version 0 is not an empty database")
	}
	if _, err := tx.ExecContext(ctx, schemaV7); err != nil {
		return fmt.Errorf("create catalog schema: %w", err)
	}
	return nil
}

// keepSources copies the source files the catalog refers to into dest, laid
// out as under raw/: the running catalog removes a file once its own
// profiles no longer use it, and a local YAML cannot be fetched again. A
// file that is already missing is left out.
func keepSources(ctx context.Context, db *sql.DB, dataDir, dest string) (err error) {
	var paths []string
	if err := transaction(ctx, db, nil, func(tx *sql.Tx) error {
		return each(ctx, tx, "catalog sources", `SELECT DISTINCT raw_rel_path FROM profiles WHERE raw_rel_path LIKE 'raw/%'`, nil, func(r *sql.Rows) error {
			var path string
			err := r.Scan(&path)
			paths = append(paths, path)
			return err
		})
	}); err != nil {
		return err
	}
	from, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer from.Close()
	// What an interrupted upgrade left.
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	to := diskDir{root}
	for _, source := range paths {
		data, err := from.ReadFile(source)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(source, "raw/")
		if err := to.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		f, err := to.Create(name)
		if err != nil {
			return err
		}
		if _, err = f.Write(data); err == nil {
			err = f.Sync()
		}
		if err := errors.Join(err, f.Close(), to.Sync(path.Dir(name))); err != nil {
			return err
		}
	}
	return to.Sync(".")
}

// keepCopy writes the whole catalog to dest. The copy holds the same
// secrets, so it is private; it appears under its name only when complete.
func keepCopy(ctx context.Context, db *sql.DB, dest string) error {
	part := dest + ".part"
	if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// SQLite accepts an existing empty file, which this creates private.
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", part)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(part))
	}
	if err := os.Rename(part, dest); err != nil {
		return err
	}
	dir, err := openDiskDir(filepath.Dir(dest))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync("."), dir.Close())
}
