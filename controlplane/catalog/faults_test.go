package catalog

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

// faultyDir is the data directory with fault asked before each step of a
// source write: "sync ." and "sync raw" for a directory, else create,
// write, sync and rename.
type faultyDir struct {
	sourceDir
	fault func(step string) error
}

type faultyFile struct {
	sourceFile
	fault func(step string) error
}

func injectFaults(s *Store, fault func(step string) error) {
	s.openDir = func(path string) (sourceDir, error) {
		dir, err := openDiskDir(path)
		return faultyDir{dir, fault}, err
	}
}

func (d faultyDir) Create(name string) (sourceFile, error) {
	if err := d.fault("create"); err != nil {
		return nil, err
	}
	f, err := d.sourceDir.Create(name)
	return faultyFile{f, d.fault}, err
}

func (d faultyDir) Rename(from, to string) error {
	if err := d.fault("rename"); err != nil {
		return err
	}
	return d.sourceDir.Rename(from, to)
}

func (d faultyDir) Sync(dir string) error {
	if err := d.fault("sync " + dir); err != nil {
		return err
	}
	return d.sourceDir.Sync(dir)
}

func (f faultyFile) Write(data []byte) (int, error) {
	if err := f.fault("write"); err != nil {
		return 0, err
	}
	return f.sourceFile.Write(data)
}

func (f faultyFile) Sync() error {
	if err := f.fault("sync"); err != nil {
		return err
	}
	return f.sourceFile.Sync()
}

// ambiguousCommits makes every commit of s take effect and then report
// *fault, when that is set.
func ambiguousCommits(t *testing.T, s *Store, dbPath string, fault *error) {
	t.Helper()
	db := sql.OpenDB(ambiguousConnector{s.writer.Driver(), storeDSN(dbPath, "rw"), fault})
	db.SetMaxOpenConns(1)
	if err := errors.Join(s.writer.Close(), db.PingContext(t.Context())); err != nil {
		t.Fatal(err)
	}
	s.writer = db
}

type ambiguousConnector struct {
	driver driver.Driver
	dsn    string
	fault  *error
}

func (c ambiguousConnector) Driver() driver.Driver { return c.driver }

func (c ambiguousConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	return ambiguousConn{conn, c.fault}, err
}

type ambiguousConn struct {
	driver.Conn
	fault *error
}

func (c ambiguousConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	return ambiguousTx{tx, c.fault}, err
}

type ambiguousTx struct {
	driver.Tx
	fault *error
}

func (t ambiguousTx) Commit() error { return errors.Join(t.Tx.Commit(), *t.fault) }
