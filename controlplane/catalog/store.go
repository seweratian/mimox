package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// Store owns Go catalog transactions and the root of immutable source files.
type Store struct {
	writer, reader *sql.DB
	dataDir        string
	requestKey     [32]byte
	openDir        func(path string) (sourceDir, error)
}

// OpenStore opens a catalog, migrating one of 3.0.x, or creates a new one.
func OpenStore(ctx context.Context, dbPath, dataDir string) (_ *Store, err error) {
	if dbPath == "" || dataDir == "" {
		return nil, fmt.Errorf("database path and data directory are required")
	}
	path, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create catalog data directory: %w", err)
	}
	db, err := sql.Open(sqliteDriver, storeDSN(path, "rwc"))
	if err != nil {
		return nil, fmt.Errorf("open catalog: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{writer: db, dataDir: dir, openDir: openDiskDir}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close())
		}
	}()
	if _, err := rand.Read(s.requestKey[:]); err != nil {
		return nil, fmt.Errorf("make refresh request key: %w", err)
	}
	if err := prepareSchema(ctx, db, path, dir); err != nil {
		return nil, err
	}
	if err := s.recoverSources(ctx); err != nil {
		return nil, err
	}
	s.reader, err = sql.Open(sqliteDriver, storeDSN(path, "ro"))
	if err != nil {
		return nil, fmt.Errorf("open catalog reader: %w", err)
	}
	return s, nil
}

func storeDSN(path, mode string) string {
	name := filepath.ToSlash(path)
	if len(name) >= 2 && name[1] == ':' {
		name = "/" + name
	}
	q := sqliteOptions()
	q.Set("mode", mode)
	if mode != "ro" {
		q.Set("_txlock", "immediate")
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: q.Encode()}
	return u.String()
}

// DataDir returns the catalog's source document root.
func (s *Store) DataDir() string { return s.dataDir }

// Close releases the catalog's database handles.
func (s *Store) Close() error {
	if s.reader == nil {
		return s.writer.Close()
	}
	return errors.Join(s.reader.Close(), s.writer.Close())
}

// Read executes fn in a consistent read-only SQLite transaction. It is also
// used to export a single archive snapshot.
func (s *Store) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	return transaction(ctx, s.reader, &sql.TxOptions{ReadOnly: true}, fn)
}

// Write executes fn in an immediate SQLite transaction. The caller should
// keep external I/O outside the transaction, except atomic archive publication.
func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	return transaction(ctx, s.writer, nil, fn)
}

// ErrNotFound means a transaction asked for a row the catalog does not hold.
var ErrNotFound = errors.New("not in the catalog")

func transaction(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin catalog transaction: %w", err)
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("roll back catalog: %w", rollback))
		}
	}()
	if err := fn(tx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit catalog transaction: %w", err)
	}
	return nil
}

// Snapshot returns the compiler's input, frozen in one transaction.
func (s *Store) Snapshot(ctx context.Context, profileID int64) (Snapshot, error) {
	var snap Snapshot
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		snap, err = loadSnapshot(ctx, tx, profileID)
		return err
	})
	return snap, err
}

// BumpEpoch invalidates all earlier refresh tickets in the transaction that
// publishes a restore, or in its own transaction for explicit invalidation.
func BumpEpoch(ctx context.Context, tx *sql.Tx) error {
	res, err := tx.ExecContext(ctx, `UPDATE mimox_control_meta SET catalog_epoch=catalog_epoch+1
        WHERE singleton=1 AND catalog_epoch<9223372036854775807`)
	if err != nil {
		return fmt.Errorf("advance catalog epoch: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("catalog epoch missing or exhausted")
	}
	return nil
}

// Epoch returns the persisted catalog generation fenced by restores.
func (s *Store) Epoch(ctx context.Context) (int64, error) {
	var epoch int64
	err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1").Scan(&epoch)
	})
	if err != nil {
		return 0, fmt.Errorf("read catalog epoch: %w", err)
	}
	return epoch, nil
}
