package archive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrLegacyDBNotFound indicates the supplied legacy SQLite path does not exist or is not a regular file.
	ErrLegacyDBNotFound = errors.New("legacy SQLite database was not found")
	// ErrUnsupportedLegacySchema indicates the legacy SQLite PRAGMA user_version is not 6.
	ErrUnsupportedLegacySchema = errors.New("unsupported legacy database schema")
	// ErrInvalidLegacyPath indicates an unsafe or path-traversing reference in the legacy catalog.
	ErrInvalidLegacyPath = errors.New("invalid legacy source path")
)

// Counts reports row counts for the core portable tables in a prepared archive.
func (p *PreparedRestore) Counts() (profiles, nodes, overrides, rules int) {
	return len(p.contents.tables["profiles"]),
		len(p.contents.tables["nodes"]),
		len(p.contents.tables["overrides"]),
		len(p.contents.tables["rules"])
}

// ExportLegacySQLite reads a legacy Drift schema-v6 SQLite database strictly
// in read-only mode (mode=ro) and produces a standard MimoX ZIP v1 archive
// suitable for PrepareRestore / Restore. It never writes to, upgrades, or
// removes the legacy database or any file inside legacyDataDir.
func ExportLegacySQLite(ctx context.Context, dbPath, legacyDataDir string, opts Options) (_ []byte, err error) {
	if strings.TrimSpace(dbPath) == "" || strings.ContainsRune(dbPath, 0) {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalidLegacyPath)
	}
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLegacyPath, err)
	}
	info, err := os.Lstat(absDB)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrLegacyDBNotFound, absDB)
		}
		return nil, fmt.Errorf("inspect legacy database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: path is not a regular file", ErrLegacyDBNotFound)
	}

	dataRoot := filepath.Dir(absDB)
	if strings.TrimSpace(legacyDataDir) != "" {
		if strings.ContainsRune(legacyDataDir, 0) {
			return nil, fmt.Errorf("%w: invalid legacy data directory", ErrInvalidLegacyPath)
		}
		absDir, err := filepath.Abs(legacyDataDir)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidLegacyPath, err)
		}
		dirInfo, err := os.Stat(absDir)
		if err != nil || !dirInfo.IsDir() {
			return nil, fmt.Errorf("%w: legacy data directory does not exist", ErrInvalidLegacyPath)
		}
		dataRoot = absDir
	}

	slash := filepath.ToSlash(absDB)
	if len(slash) >= 2 && slash[1] == ':' {
		slash = "/" + slash
	}
	q := url.Values{
		"mode":    {"ro"},
		"_pragma": {"query_only(ON)", "busy_timeout(5000)"},
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("open legacy database read-only: %w", err)
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin read-only legacy snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, fmt.Errorf("read legacy schema version: %w", err)
	}
	if version != backupSchema {
		return nil, fmt.Errorf("%w: PRAGMA user_version = %d, expected %d", ErrUnsupportedLegacySchema, version, backupSchema)
	}

	c := backupContents{
		tables:   map[string][]map[string]any{},
		settings: map[string]any{},
		files:    map[string][]byte{},
	}
	maps.Copy(c.settings, opts.Settings)
	delete(c.settings, "webdav.pass")

	for _, table := range portableTables {
		rows, err := dumpRows(ctx, tx, table)
		if err != nil {
			return nil, fmt.Errorf("export legacy table %s: %w", table, err)
		}
		c.tables[table] = rows
	}

	if err := collectLegacyFiles(ctx, dataRoot, opts.MihomoHome, &c); err != nil {
		return nil, err
	}

	data, err := buildZIP(c)
	if err != nil || opts.Passphrase == "" {
		return data, err
	}
	return Seal(data, opts.Passphrase)
}

func collectLegacyFiles(ctx context.Context, dataDir, mihomoHome string, c *backupContents) (err error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	remain := int64(maxExpanded)
	copyFile := func(src *os.Root, local, member string, allowMissing bool) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if len(c.files) >= maxEntries-3 {
			return false, errors.New("legacy export exceeds file count limit")
		}
		if !safePath(member) {
			return false, fmt.Errorf("%w: unsafe archive member %q", ErrInvalidLegacyPath, member)
		}
		f, err := src.Open(local)
		if err != nil {
			if allowMissing && errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, fmt.Errorf("open legacy member %q: %w", local, err)
		}
		info, err := f.Stat()
		if err != nil {
			return false, errors.Join(err, f.Close())
		}
		if !info.Mode().IsRegular() {
			return false, errors.Join(fmt.Errorf("%w: non-regular legacy source %q", ErrInvalidLegacyPath, local), f.Close())
		}
		if info.Size() > remain {
			return false, errors.Join(errors.New("legacy source exceeds size limit"), f.Close())
		}
		data, err := io.ReadAll(io.LimitReader(f, remain+1))
		if err = errors.Join(err, f.Close()); err != nil {
			return false, err
		}
		remain -= int64(len(data))
		if remain < 0 {
			return false, errors.New("legacy source files exceed size limit")
		}
		c.files[member] = data
		return true, nil
	}

	for _, p := range c.tables["profiles"] {
		rawVal := p["rawRelPath"]
		if rawVal == nil {
			continue
		}
		rel, ok := rawVal.(string)
		if !ok {
			return fmt.Errorf("%w: raw_rel_path must be text", ErrInvalidLegacyPath)
		}
		if rel == "" {
			continue
		}
		if !safePath(rel) || (!strings.HasPrefix(rel, "raw/") && !strings.HasPrefix(rel, "sources/")) {
			return fmt.Errorf("%w: %q", ErrInvalidLegacyPath, rel)
		}
		member := rel
		if strings.HasPrefix(rel, "sources/") {
			member = "raw/" + rel
		}
		if _, exists := c.files[member]; exists {
			p["rawRelPath"] = member
			continue
		}
		found, err := copyFile(root, rel, member, true)
		if err != nil {
			return err
		}
		if !found {
			// Legacy raw source is absent on disk; clear the dangling pointer in
			// memory so PrepareRestore succeeds while keeping parsed SQLite rows.
			p["rawRelPath"] = nil
			continue
		}
		p["rawRelPath"] = member
	}

	cache, err := os.OpenRoot(cacheDir(dataDir, mihomoHome))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cache.Close()) }()
	return fs.WalkDir(cache.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if excludedCache(name) {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		_, err = copyFile(cache, name, "mihomo/"+name, false)
		return err
	})
}
