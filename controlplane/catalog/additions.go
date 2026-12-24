package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var ErrDuplicateAddition = errors.New("member already added to this group")

func loadAdditions(ctx context.Context, tx *sql.Tx, id int64) ([]Addition, error) {
	out := []Addition{}
	err := each(ctx, tx, "group_additions", `SELECT id,group_name,member,position,orphaned FROM group_additions WHERE profile_id=? ORDER BY id`, []any{id}, func(rows *sql.Rows) error {
		a := Addition{ProfileID: id}
		var raw string
		if err := rows.Scan(&a.ID, &a.GroupName, &raw, &a.Position, &a.Orphaned); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &a.Member); err != nil {
			return err
		}
		a.Head = a.Position == "head"
		out = append(out, a)
		return nil
	})
	return out, err
}

func (s *Store) Additions(ctx context.Context, id int64) (out []Addition, err error) {
	err = s.Read(ctx, func(tx *sql.Tx) error {
		if err := checkProfile(ctx, tx, &id); err != nil {
			return err
		}
		var e error
		out, e = loadAdditions(ctx, tx, id)
		return e
	})
	return
}

func (s *Store) AddGroupAddition(ctx context.Context, id int64, name string, m Member, pos string) (Addition, error) {
	var a Addition
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = addGroupAddition(ctx, tx, id, name, m, pos)
		return err
	})
	return a, err
}

func addGroupAddition(ctx context.Context, tx *sql.Tx, id int64, name string, m Member, pos string) (Addition, error) {
	if !cleanLabel(name) || (pos != "head" && pos != "tail") {
		return Addition{}, fmt.Errorf("%w: invalid group or position", ErrInvalidEdit)
	}
	switch {
	case m.Node != nil && *m.Node > 0 && m.Group == nil && m.Builtin == nil:
	case m.Group != nil && cleanLabel(*m.Group) && m.Node == nil && m.Builtin == nil:
	case m.Builtin != nil && BuiltinProxy(*m.Builtin) && m.Node == nil && m.Group == nil:
	default:
		return Addition{}, fmt.Errorf("%w: invalid group member", ErrInvalidEdit)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Addition{}, err
	}
	a := Addition{ProfileID: id, GroupName: name, Member: m, Position: pos, Head: pos == "head"}
	if err := checkProfile(ctx, tx, &id); err != nil {
		return Addition{}, err
	}
	if m.Node != nil {
		var found int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM nodes WHERE id=?", *m.Node).Scan(&found); err != nil {
			return Addition{}, err
		}
	}
	// Compare decoded values so whitespace and escaping in stored JSON don't matter.
	if err := each(ctx, tx, "group_additions", "SELECT member FROM group_additions WHERE profile_id=? AND group_name=?", []any{id, name}, func(rows *sql.Rows) error {
		var data string
		if err := rows.Scan(&data); err != nil {
			return err
		}
		var old Member
		if err := json.Unmarshal([]byte(data), &old); err != nil {
			return err
		}
		if m.Node != nil && old.Node != nil && *m.Node == *old.Node || m.Group != nil && sameString(m.Group, old.Group) || m.Builtin != nil && sameString(m.Builtin, old.Builtin) {
			return ErrDuplicateAddition
		}
		return nil
	}); err != nil {
		return Addition{}, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO group_additions(profile_id,group_name,member,position) VALUES(?,?,?,?) RETURNING id`, id, name, string(raw), pos).Scan(&a.ID)
	if err != nil {
		return Addition{}, err
	}
	return a, nil
}

func (s *Store) DeleteGroupAddition(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error { return changeRow(ctx, tx, "DELETE FROM group_additions WHERE id=?", id) })
}
