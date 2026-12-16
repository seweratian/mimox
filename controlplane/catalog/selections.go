package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Selection writes are versioned per (profile, group) inside one catalog
// epoch. A runtime write names the epoch, structure revision and version it
// read before touching the engine; a write that finds any of them moved is
// refused, so an older choice never overwrites a newer one. Deleting keeps
// the version row as a tombstone. A new epoch (a restore) starts a fresh
// version space.
var (
	ErrSelectionSuperseded = errors.New("a newer selection was saved for this group")
	ErrEpochMismatch       = errors.New("the catalog epoch changed")
	ErrStructureMismatch   = errors.New("the profile structure changed")
)

// SelectionBase is what a runtime selection read before its side effect.
type SelectionBase struct {
	Epoch    int64
	Revision string
	Version  int64
}

// SelectionWrite stores Selection, or deletes the group's choice when
// Selection is nil, if Base still holds.
type SelectionWrite struct {
	ProfileID int64
	Group     string
	Selection *Selection
	Base      SelectionBase
}

// PendingResult is how a deferred selection write settled.
type PendingResult int

const (
	PendingApplied PendingResult = iota
	PendingAlreadyApplied
	PendingSuperseded
	PendingObsolete
	PendingUnresolved
)

// SelectionBase reads the epoch, structure revision and version a runtime
// selection of group must still find when it is persisted.
func (s *Store) SelectionBase(ctx context.Context, profileID int64, group string) (SelectionBase, error) {
	var base SelectionBase
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		base, err = readSelectionBase(ctx, tx, profileID, group)
		return err
	})
	return base, err
}

func readSelectionBase(ctx context.Context, tx *sql.Tx, profileID int64, group string) (SelectionBase, error) {
	var base SelectionBase
	if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&base.Epoch); err != nil {
		return base, fmt.Errorf("read catalog epoch: %w", err)
	}
	revision, err := ProfileStructureRevision(ctx, tx, profileID)
	if err != nil {
		return base, err
	}
	base.Revision = revision
	if err := tx.QueryRowContext(ctx, `SELECT version FROM mimox_selection_versions WHERE profile_id=? AND group_name=?`,
		profileID, group).Scan(&base.Version); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return base, fmt.Errorf("read selection version: %w", err)
	}
	return base, nil
}

// WriteSelection applies w in one transaction if its epoch, the profile's
// structure revision and the group's version are unchanged, and returns the
// new version.
func (s *Store) WriteSelection(ctx context.Context, w SelectionWrite) (int64, error) {
	encoded, err := encodeSelection(w)
	if err != nil {
		return 0, err
	}
	var version int64
	err = s.Write(ctx, func(tx *sql.Tx) error {
		current, err := readSelectionBase(ctx, tx, w.ProfileID, w.Group)
		if err != nil {
			return err
		}
		switch {
		case current.Epoch != w.Base.Epoch:
			return ErrEpochMismatch
		case current.Revision != w.Base.Revision:
			return ErrStructureMismatch
		case current.Version != w.Base.Version:
			return ErrSelectionSuperseded
		}
		version, err = storeSelection(ctx, tx, w, encoded)
		return err
	})
	return version, err
}

// ApplyPendingSelection settles a write that a runtime selection could not
// persist when it ran. Its epoch is checked first: a write from before a
// restore never reaches the restored catalog.
func (s *Store) ApplyPendingSelection(ctx context.Context, w SelectionWrite) (PendingResult, error) {
	encoded, err := encodeSelection(w)
	if err != nil {
		return 0, err
	}
	result := PendingUnresolved
	err = s.Write(ctx, func(tx *sql.Tx) error {
		var epoch int64
		if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&epoch); err != nil {
			return fmt.Errorf("read catalog epoch: %w", err)
		}
		if epoch != w.Base.Epoch {
			result = PendingObsolete
			return nil
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM profiles WHERE id=?)`, w.ProfileID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			result = PendingObsolete
			return nil
		}
		current, err := readSelectionBase(ctx, tx, w.ProfileID, w.Group)
		if err != nil {
			return err
		}
		switch {
		case current.Revision != w.Base.Revision:
			result = PendingObsolete
		case current.Version == w.Base.Version:
			if _, err := storeSelection(ctx, tx, w, encoded); err != nil {
				return err
			}
			result = PendingApplied
		case current.Version == w.Base.Version+1:
			// The write may have committed before its caller saw an error.
			same, err := selectionEquals(ctx, tx, w, encoded)
			if err != nil {
				return err
			}
			result = PendingSuperseded
			if same {
				result = PendingAlreadyApplied
			}
		case current.Version > w.Base.Version:
			result = PendingSuperseded
		}
		return nil
	})
	return result, err
}

// SetSelection stores a choice made outside a running session, such as an
// offline edit. It advances the group's version, so a runtime write that
// read the older version is refused.
func (s *Store) SetSelection(ctx context.Context, profileID int64, group string, selection Selection) error {
	w := SelectionWrite{ProfileID: profileID, Group: group, Selection: &selection}
	encoded, err := encodeSelection(w)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := storeSelection(ctx, tx, w, encoded)
		return err
	})
}

// DeleteSelection clears a choice made outside a running session and leaves
// a tombstone version. The group and its old member need not exist any more.
func (s *Store) DeleteSelection(ctx context.Context, profileID int64, group string) error {
	w := SelectionWrite{ProfileID: profileID, Group: group}
	if _, err := encodeSelection(w); err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := storeSelection(ctx, tx, w, "")
		return err
	})
}

// encodeSelection checks what can be checked without the database.
func encodeSelection(w SelectionWrite) (string, error) {
	if !cleanLabel(w.Group) {
		return "", fmt.Errorf("%w: invalid selection group", ErrInvalidEdit)
	}
	if w.Selection == nil {
		return "", nil
	}
	m := w.Selection.Member
	switch {
	case m.Group != nil && !cleanLabel(*m.Group), m.Builtin != nil && !builtinRef(*m.Builtin):
		return "", fmt.Errorf("%w: invalid selection member", ErrInvalidEdit)
	case m.RuntimeProxy != nil && (m.RuntimeProxy.Group != w.Group || !cleanLabel(m.RuntimeProxy.Name)):
		return "", fmt.Errorf("%w: a runtime proxy must name this group and a proxy", ErrInvalidEdit)
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidEdit, err)
	}
	return string(encoded), nil
}

// storeSelection writes or deletes the row and advances the version. A
// stored node must be one this profile can compile: its own, a library
// pick, one added to its groups, or one borrowed into a lender group.
func storeSelection(ctx context.Context, tx *sql.Tx, w SelectionWrite, encoded string) (int64, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM profiles WHERE id=?)`, w.ProfileID).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, fmt.Errorf("selection profile: %w", sql.ErrNoRows)
	}
	if w.Selection == nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM selections WHERE profile_id=? AND group_name=?`, w.ProfileID, w.Group); err != nil {
			return 0, fmt.Errorf("delete selection: %w", err)
		}
	} else {
		if node := w.Selection.Member.Node; node != nil {
			if err := tx.QueryRowContext(ctx, nodeInScope, *node, w.ProfileID).Scan(&exists); err != nil {
				return 0, err
			}
			if !exists {
				return 0, fmt.Errorf("%w: the node is not part of this profile", ErrInvalidEdit)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO selections(profile_id,group_name,member,fixed) VALUES(?,?,?,?)
            ON CONFLICT(profile_id,group_name) DO UPDATE SET member=excluded.member,fixed=excluded.fixed`,
			w.ProfileID, w.Group, encoded, w.Selection.Fixed); err != nil {
			return 0, fmt.Errorf("store selection: %w", err)
		}
	}
	var version int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO mimox_selection_versions(profile_id,group_name,version) VALUES(?,?,1)
        ON CONFLICT(profile_id,group_name) DO UPDATE SET version=version+1 RETURNING version`,
		w.ProfileID, w.Group).Scan(&version); err != nil {
		return 0, fmt.Errorf("advance selection version: %w", err)
	}
	return version, nil
}

const nodeInScope = `SELECT EXISTS(SELECT 1 FROM nodes n WHERE n.id=?1 AND (
    n.owner_profile=?2
    OR EXISTS(SELECT 1 FROM profiles p JOIN library_picks lp ON lp.node_id=n.id WHERE p.id=?2 AND p.kind='library')
    OR EXISTS(SELECT 1 FROM group_additions a WHERE a.profile_id=?2 AND json_valid(a.member) AND json_extract(a.member,'$.node')=n.id)
    OR EXISTS(SELECT 1 FROM borrow_group_map b, json_each(CASE WHEN json_valid(b.member_ids_json) THEN b.member_ids_json ELSE '[]' END) j
        WHERE b.profile_id=?2 AND j.value=n.id)))`

func selectionEquals(ctx context.Context, tx *sql.Tx, w SelectionWrite, encoded string) (bool, error) {
	var raw string
	var fixed bool
	err := tx.QueryRowContext(ctx, `SELECT member,fixed FROM selections WHERE profile_id=? AND group_name=?`, w.ProfileID, w.Group).Scan(&raw, &fixed)
	if errors.Is(err, sql.ErrNoRows) {
		return w.Selection == nil, nil
	}
	if err != nil || w.Selection == nil {
		return false, err
	}
	var stored Member
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return false, nil
	}
	again, err := json.Marshal(stored)
	return err == nil && string(again) == encoded && fixed == w.Selection.Fixed, err
}

// ProfileStructureRevision hashes the stored inputs that decide which groups
// and members a profile compiles to: its own structure columns, the nodes
// it can reach, its groups, providers, additions and borrow map, its lender's
// groups and providers, and the overrides in effect. Statistics, timestamps,
// delays and selections are left out. It reads rows only; it does not
// compile.
func ProfileStructureRevision(ctx context.Context, tx *sql.Tx, profileID int64) (string, error) {
	h := sha256.New()
	add := func(value any) error {
		line, err := CanonicalJSON(value)
		if err != nil {
			return err
		}
		_, err = h.Write([]byte(line + "\n"))
		return err
	}
	var kind string
	var ruleSource *string
	if err := tx.QueryRowContext(ctx, `SELECT kind,rule_source FROM profiles WHERE id=?`, profileID).Scan(&kind, &ruleSource); err != nil {
		return "", fmt.Errorf("read profile structure: %w", err)
	}
	queries := []structureQuery{
		{"profile", `SELECT id,kind,rule_source,solo_node,base_extra_json,primary_group FROM profiles WHERE id=?`, []any{profileID}},
		{"nodes", `SELECT id,owner_profile,upstream_name,remark,type,engine,stale,hidden,mihomo_spec,user_patch,xray_outbound,sort_order
            FROM nodes n WHERE n.owner_profile=?1
            OR (?2='library' AND EXISTS(SELECT 1 FROM library_picks lp WHERE lp.node_id=n.id))
            OR EXISTS(SELECT 1 FROM group_additions a WHERE a.profile_id=?1 AND json_valid(a.member) AND json_extract(a.member,'$.node')=n.id)
            OR EXISTS(SELECT 1 FROM borrow_group_map b, json_each(CASE WHEN json_valid(b.member_ids_json) THEN b.member_ids_json ELSE '[]' END) j
                WHERE b.profile_id=?1 AND j.value=n.id)
            ORDER BY id`, []any{profileID, kind}},
		{"library_picks", `SELECT node_id,sort_order FROM library_picks WHERE ?='library' ORDER BY node_id`, []any{kind}},
		{"groups", `SELECT id,name,spec_json,members_json,hidden,sort_order FROM groups WHERE profile_id=? ORDER BY id`, []any{profileID}},
		{"providers", `SELECT id,kind,name,spec_json FROM providers WHERE profile_id=? ORDER BY id`, []any{profileID}},
		{"group_additions", `SELECT id,group_name,member,position,orphaned FROM group_additions WHERE profile_id=? ORDER BY id`, []any{profileID}},
		{"borrow_group_map", `SELECT profile_id,source_profile_id,group_name,mode,member_ids_json,user_set FROM borrow_group_map
            WHERE profile_id=? ORDER BY group_name`, []any{profileID}},
		{"overrides", `SELECT id,scope,kind,content,priority FROM overrides WHERE enabled=1 AND (scope='global' OR profile_id=?) ORDER BY id`, []any{profileID}},
	}
	if ruleSource != nil {
		if raw, ok := strings.CutPrefix(*ruleSource, "borrow:"); ok {
			if lender, err := strconv.ParseInt(raw, 10, 64); err == nil {
				queries = append(queries,
					structureQuery{"lender", `SELECT id,kind,base_extra_json FROM profiles WHERE id=?`, []any{lender}},
					structureQuery{"lender_groups", `SELECT id,name,spec_json,members_json,hidden,sort_order FROM groups WHERE profile_id=? ORDER BY id`, []any{lender}},
					structureQuery{"lender_providers", `SELECT id,kind,name,spec_json FROM providers WHERE profile_id=? ORDER BY id`, []any{lender}})
			}
		}
	}
	for _, q := range queries {
		if err := add(q.label); err != nil {
			return "", err
		}
		if err := hashQuery(ctx, tx, q.label, q.query, q.args, add); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type structureQuery struct {
	label, query string
	args         []any
}

func hashQuery(ctx context.Context, tx *sql.Tx, label, query string, args []any, add func(any) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("read profile structure %s: %w", label, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	vals, dst := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		dst[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(dst...); err != nil {
			return fmt.Errorf("scan profile structure %s: %w", label, err)
		}
		if err := add(vals); err != nil {
			return fmt.Errorf("encode profile structure %s: %w", label, err)
		}
	}
	return rows.Err()
}
