package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrEpochMismatch refuses a selection write named for an earlier catalog
// epoch: a choice made before a restore never reaches the restored catalog.
var ErrEpochMismatch = errors.New("the catalog epoch changed")

// WriteSelection stores sel as group's choice in profileID, or deletes the
// group's choice when sel is nil, if the catalog is still in epoch. A stored
// member must be well formed and a stored node one this profile can compile;
// a delete checks neither, so a choice whose group or node is gone can still
// be cleared.
func (s *Store) WriteSelection(ctx context.Context, profileID int64, group string, epoch int64, sel *Selection) error {
	encoded, err := encodeSelection(group, sel)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var current int64
		if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&current); err != nil {
			return fmt.Errorf("read catalog epoch: %w", err)
		}
		if current != epoch {
			return ErrEpochMismatch
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM profiles WHERE id=?)`, profileID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("selection profile: %w", sql.ErrNoRows)
		}
		if sel == nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM selections WHERE profile_id=? AND group_name=?`, profileID, group); err != nil {
				return fmt.Errorf("delete selection: %w", err)
			}
			return nil
		}
		if node := sel.Member.Node; node != nil {
			if err := tx.QueryRowContext(ctx, nodeInScope, *node, profileID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("%w: the node is not part of this profile", ErrInvalidEdit)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO selections(profile_id,group_name,member,fixed) VALUES(?,?,?,?)
            ON CONFLICT(profile_id,group_name) DO UPDATE SET member=excluded.member,fixed=excluded.fixed`,
			profileID, group, encoded, sel.Fixed); err != nil {
			return fmt.Errorf("store selection: %w", err)
		}
		return nil
	})
}

// encodeSelection checks what can be checked without the database.
func encodeSelection(group string, sel *Selection) (string, error) {
	if !cleanLabel(group) {
		return "", fmt.Errorf("%w: invalid selection group", ErrInvalidEdit)
	}
	if sel == nil {
		return "", nil
	}
	m := sel.Member
	switch {
	case m.Group != nil && !cleanLabel(*m.Group), m.Builtin != nil && !BuiltinProxy(*m.Builtin):
		return "", fmt.Errorf("%w: invalid selection member", ErrInvalidEdit)
	case m.RuntimeProxy != nil && (m.RuntimeProxy.Group != group || !m.RuntimeProxy.Valid()):
		return "", fmt.Errorf("%w: a runtime proxy must name this group and a proxy", ErrInvalidEdit)
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidEdit, err)
	}
	return string(encoded), nil
}

const nodeInScope = `SELECT EXISTS(SELECT 1 FROM nodes n WHERE n.id=?1 AND (
    n.owner_profile=?2
    OR EXISTS(SELECT 1 FROM profiles p JOIN library_picks lp ON lp.node_id=n.id WHERE p.id=?2 AND p.kind='library')
    OR EXISTS(SELECT 1 FROM group_additions a WHERE a.profile_id=?2 AND json_valid(a.member) AND json_extract(a.member,'$.node')=n.id)
    OR EXISTS(SELECT 1 FROM borrow_group_map b, json_each(CASE WHEN json_valid(b.member_ids_json) THEN b.member_ids_json ELSE '[]' END) j
        WHERE b.profile_id=?2 AND j.value=n.id)))`
