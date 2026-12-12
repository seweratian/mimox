// Package archive reads and writes MimoX ZIP v1 catalog backups.
package archive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

var portableTables = []string{
	"profiles", "nodes", "groups", "group_additions", "selections", "rules", "providers",
	"overrides", "borrow_group_map", "library_picks", "proxifier_rules",
}

// CountPortableData counts the rows of every table a restore replaces, keyed
// by table name, so callers can tell whether a restore would discard data.
func CountPortableData(ctx context.Context, store *catalog.Store) (map[string]int64, error) {
	counts := make(map[string]int64, len(portableTables))
	err := store.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range portableTables {
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
				return fmt.Errorf("count %s: %w", table, err)
			}
			counts[table] = n
		}
		return nil
	})
	return counts, err
}

var booleanColumns = map[string]bool{
	"auto_update": true, "use_proxy_update": true, "is_active": true,
	"favorite": true, "hidden": true, "stale": true, "needs_review": true,
	"orphaned": true, "fixed": true, "enabled": true, "user_set": true, "children": true,
}

// Options supplies portable settings, optional encryption and the path to
// provider cache files. An empty MihomoHome uses <dataDir>/mihomo.
type Options struct {
	Passphrase, MihomoHome string
	Settings               map[string]any
	// OnStage, when set, gets the names a restore will stage before it
	// creates any of them; an error ends the restore with nothing changed.
	// The caller records them for RecoverStage after a crash.
	OnStage func(RestoreStage) error
	// CrashPoint is for tests: when it returns true for a point, Apply
	// ends there with ErrSimulatedCrash as a killed process would, with
	// no rollback or cleanup.
	CrashPoint func(point string) bool
}

// Cache writes during restore share this gate with backup reads. Source files
// referenced by SQLite are immutable and need no lock against refresh.
var archiveGate = make(chan struct{}, 1)

func lockArchive(ctx context.Context) error {
	select {
	case archiveGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func unlockArchive() { <-archiveGate }

// Export captures portable rows and referenced source files under one read
// transaction. The result is a ZIP, or MIMOXBK1 when Passphrase is provided.
func Export(ctx context.Context, store *catalog.Store, opts Options) ([]byte, error) {
	if err := lockArchive(ctx); err != nil {
		return nil, err
	}
	defer unlockArchive()
	c := backupContents{tables: map[string][]map[string]any{}, settings: map[string]any{}, files: map[string][]byte{}}
	maps.Copy(c.settings, opts.Settings)
	delete(c.settings, "webdav.pass")
	err := store.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range portableTables {
			rows, err := dumpRows(ctx, tx, table)
			if err != nil {
				return err
			}
			c.tables[table] = rows
		}
		return collectFiles(ctx, store.DataDir(), opts.MihomoHome, &c)
	})
	if err != nil {
		return nil, err
	}
	data, err := buildZIP(c)
	if err != nil || opts.Passphrase == "" {
		return data, err
	}
	return Seal(data, opts.Passphrase)
}

// PreparedRestore holds a ZIP v1 archive after authentication and format checks.
// It has no live catalog or engine side effects until Apply.
type PreparedRestore struct{ contents backupContents }

// PrepareRestore verifies the archive and its portable references before
// the caller stops its session or writes preferences.
func PrepareRestore(data []byte, passphrase string) (*PreparedRestore, error) {
	contents, err := readBackup(data, passphrase)
	if err != nil {
		return nil, err
	}
	if err := validateNodeReferences(contents); err != nil {
		return nil, err
	}
	return &PreparedRestore{contents: contents}, nil
}

// Settings returns a copy of the portable preferences.
func (p *PreparedRestore) Settings() map[string]any {
	// The shallow copy is sufficient for inspecting a backup. The values
	// remain archive-owned and are never mutated during Apply.
	return maps.Clone(p.contents.settings)
}

// Restore validates and replaces portable catalog rows and source files. The
// caller receives the settings and decides how to apply those preferences.
func Restore(ctx context.Context, store *catalog.Store, data []byte, opts Options) (map[string]any, error) {
	prepared, err := PrepareRestore(data, opts.Passphrase)
	if err != nil {
		return nil, err
	}
	return prepared.Apply(ctx, store, opts)
}

// Apply replaces portable catalog rows and files using the prepared archive.
// A non-nil settings map with an error means SQLite committed but post-commit
// cleanup failed.
func (p *PreparedRestore) Apply(ctx context.Context, store *catalog.Store, opts Options) (_ map[string]any, err error) {
	if err := lockArchive(ctx); err != nil {
		return nil, err
	}
	defer unlockArchive()
	c := p.contents
	c.tables = maps.Clone(c.tables)
	// Restore rewrites raw-path pointers for the destination without
	// changing the original archive or subsequent restore attempts.
	profiles := make([]map[string]any, len(c.tables["profiles"]))
	for i, row := range c.tables["profiles"] {
		profiles[i] = maps.Clone(row)
	}
	c.tables["profiles"] = profiles
	files, err := stageRestore(ctx, store.DataDir(), opts.MihomoHome, &c, opts.OnStage)
	if err != nil {
		return nil, err
	}
	files.crash = opts.CrashPoint
	committed := false
	defer func() {
		if errors.Is(err, ErrSimulatedCrash) {
			err = errors.Join(err, files.close()) // killed: nothing is settled
			return
		}
		err = errors.Join(err, files.finish(committed))
	}()
	err = store.Write(ctx, func(tx *sql.Tx) error {
		if err := restoreRows(ctx, tx, c.tables); err != nil {
			return err
		}
		if err := catalog.BumpEpoch(ctx, tx); err != nil {
			return err
		}
		return files.publishCaches(ctx)
	})
	if err != nil {
		return nil, err
	}
	committed = true
	if files.crashed("committed") {
		return nil, ErrSimulatedCrash
	}
	return p.Settings(), nil
}

func dumpRows(ctx context.Context, tx *sql.Tx, table string) ([]map[string]any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT * FROM "`+table+`" ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("read backup table %s: %w", table, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values, dest := make([]any, len(columns)), make([]any, len(columns))
	for i := range dest {
		dest[i] = &values[i]
	}
	out := []map[string]any{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan backup table %s: %w", table, err)
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			value := values[i]
			if booleanColumns[name] && value != nil {
				n, ok := value.(int64)
				if !ok {
					return nil, fmt.Errorf("invalid boolean in %s.%s", table, name)
				}
				value = n != 0
			}
			row[camel(name)] = value
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func camel(name string) string {
	first, rest, ok := strings.Cut(name, "_")
	if !ok {
		return name
	}
	var out strings.Builder
	out.WriteString(first)
	for p := range strings.SplitSeq(rest, "_") {
		if p != "" {
			out.WriteString(strings.ToUpper(p[:1]) + p[1:])
		}
	}
	return out.String()
}

type column struct{ name, kind string }

func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]column, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]column{}
	for rows.Next() {
		var cid, required, primary int
		var def any
		var c column
		if err := rows.Scan(&cid, &c.name, &c.kind, &required, &def, &primary); err != nil {
			return nil, err
		}
		cols[camel(c.name)] = c
	}
	return cols, rows.Err()
}

func restoreRows(ctx context.Context, tx *sql.Tx, tables map[string][]map[string]any) error {
	for _, table := range slices.Backward(portableTables) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM "`+table+`"`); err != nil {
			return fmt.Errorf("clear backup table %s: %w", table, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM applied_configs`); err != nil {
		return fmt.Errorf("clear run records: %w", err)
	}
	for _, table := range portableTables {
		cols, err := tableColumns(ctx, tx, table)
		if err != nil {
			return fmt.Errorf("read columns for %s: %w", table, err)
		}
		for i, row := range tables[table] {
			if err := insertBackupRow(ctx, tx, table, cols, row); err != nil {
				return fmt.Errorf("restore %s row %d: %w", table, i+1, err)
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("backup contains invalid database references")
	}
	return rows.Err()
}

func insertBackupRow(ctx context.Context, tx *sql.Tx, table string, cols map[string]column, row map[string]any) error {
	names, args, slots := []string{}, []any{}, []string{}
	for _, key := range slices.Sorted(maps.Keys(row)) {
		c, ok := cols[key]
		if !ok {
			return errors.New("unknown backup column")
		}
		v, err := columnValue(c, row[key])
		if err != nil {
			return fmt.Errorf("invalid field %s: %w", key, err)
		}
		names = append(names, `"`+c.name+`"`)
		slots = append(slots, "?")
		args = append(args, v)
	}
	if len(names) == 0 {
		return errors.New("empty backup row")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO "`+table+`" (`+strings.Join(names, ",")+`) VALUES (`+strings.Join(slots, ",")+`)`, args...)
	return err
}

func columnValue(c column, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	if c.kind == "TEXT" {
		if s, ok := v.(string); ok {
			return s, nil
		}
		return nil, errors.New("expected text")
	}
	if booleanColumns[c.name] {
		if b, ok := v.(bool); ok {
			return b, nil
		}
		if n, ok := v.(json.Number); ok && (n == "0" || n == "1") {
			return n.Int64()
		}
		return nil, errors.New("expected boolean")
	}
	if c.kind == "INTEGER" {
		if n, ok := v.(json.Number); ok {
			return n.Int64()
		}
		return nil, errors.New("expected 64-bit integer")
	}
	return nil, errors.New("unexpected database type")
}

func rowID(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	id, err := n.Int64()
	return id, err == nil
}

func validateNodeReferences(c backupContents) error {
	ids := map[int64]bool{}
	owned := map[int64]bool{} // the library's own nodes, by ID
	var library *int64
	for _, row := range c.tables["profiles"] {
		if row["kind"] != "library" {
			if row["soloNode"] != nil {
				return errors.New("only the node library runs a single node")
			}
			continue
		}
		if library != nil {
			return errors.New("backup has more than one node library")
		}
		id, ok := rowID(row["id"])
		if !ok {
			return errors.New("invalid profile ID in backup")
		}
		library = &id
	}
	for _, row := range c.tables["nodes"] {
		n, ok := row["id"].(json.Number)
		if !ok {
			return errors.New("invalid node ID in backup")
		}
		id, err := n.Int64()
		if err != nil || ids[id] {
			return errors.New("invalid or duplicate node ID in backup")
		}
		ids[id] = true
		if owner, ok := rowID(row["ownerProfile"]); ok && library != nil && owner == *library && row["source"] == "user" {
			owned[id] = true
		}
	}
	for _, row := range c.tables["profiles"] {
		if row["kind"] != "library" || row["soloNode"] == nil {
			continue
		}
		if id, ok := rowID(row["soloNode"]); !ok || !owned[id] {
			return errors.New("the library's single node must be one of its own nodes")
		}
	}
	check := func(ref catalog.Member) error {
		if ref.Node != nil && !ids[*ref.Node] {
			return errors.New("backup refers to a missing node")
		}
		return nil
	}
	for _, table := range []string{"selections", "group_additions", "groups", "borrow_group_map"} {
		for _, row := range c.tables[table] {
			switch table {
			case "groups":
				raw, ok := row["membersJson"].(string)
				if !ok {
					return errors.New("invalid group members")
				}
				var members []catalog.Member
				if err := json.Unmarshal([]byte(raw), &members); err != nil {
					return errors.New("invalid group members")
				}
				for _, m := range members {
					if err := check(m); err != nil {
						return err
					}
				}
			case "borrow_group_map":
				if row["memberIdsJson"] == nil {
					continue
				}
				raw, ok := row["memberIdsJson"].(string)
				if !ok {
					return errors.New("invalid borrowed member IDs")
				}
				var picks []int64
				if err := json.Unmarshal([]byte(raw), &picks); err != nil {
					return errors.New("invalid borrowed member IDs")
				}
				for _, id := range picks {
					if !ids[id] {
						return errors.New("backup borrow map refers to a missing node")
					}
				}
			default:
				raw, ok := row["member"].(string)
				if !ok {
					return errors.New("invalid saved member")
				}
				var member catalog.Member
				if err := json.Unmarshal([]byte(raw), &member); err != nil {
					return errors.New("invalid saved member")
				}
				if err := check(member); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
