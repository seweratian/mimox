package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
)

var revisionTables = []string{
	"profiles", "nodes", "groups", "group_additions", "selections", "rules",
	"providers", "overrides", "borrow_group_map", "library_picks", "proxifier_rules",
}

var volatileColumns = map[string][]string{
	"profiles": {"last_updated_at", "last_error", "info_upload", "info_download", "info_total", "info_expire", "web_page_url", "is_active", "sort_order"},
	"nodes":    {"last_delay_ms", "last_tested_at"},
}

// Revision hashes the Dart v6 projection, including the node ID allocator.
// Its transaction must already hold the catalog snapshot to compare.
func Revision(ctx context.Context, tx *sql.Tx) (string, error) {
	h := sha256.New()
	add := func(value any) error {
		line, err := CanonicalJSON(value)
		if err != nil {
			return err
		}
		_, err = h.Write([]byte(line + "\n"))
		return err
	}
	for _, table := range revisionTables {
		if err := add(table); err != nil {
			return "", err
		}
		if err := hashRows(ctx, tx, table, add); err != nil {
			return "", err
		}
	}
	var seq *int64
	err := tx.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name='nodes'`).Scan(&seq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read node allocator: %w", err)
	}
	if err := add([]any{"nodes-seq", seq}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashRows(ctx context.Context, tx *sql.Tx, table string, add func(any) error) error {
	rows, err := tx.QueryContext(ctx, `SELECT * FROM "`+table+`" ORDER BY rowid`)
	if err != nil {
		return fmt.Errorf("read revision table %s: %w", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	order := []int{}
	for i, col := range cols {
		if !slices.Contains(volatileColumns[table], col) {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(a, b int) int {
		if cols[a] < cols[b] {
			return -1
		}
		if cols[a] > cols[b] {
			return 1
		}
		return 0
	})
	vals, dst := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		dst[i] = &vals[i]
	}
	projected := make([]any, len(order))
	for rows.Next() {
		if err := rows.Scan(dst...); err != nil {
			return fmt.Errorf("scan revision table %s: %w", table, err)
		}
		for i, idx := range order {
			projected[i] = vals[idx]
		}
		if err := add(projected); err != nil {
			return fmt.Errorf("encode revision table %s: %w", table, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read revision table %s: %w", table, err)
	}
	return nil
}
