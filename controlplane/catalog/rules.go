package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Four self-program bypasses precede the user's rules in winsvc protocol v6.
const maxProcessRules = 512 - 4

var ErrNotUserRule = errors.New("subscription rules cannot be edited")

type UserRule struct {
	ID, SortOrder int64
	ProfileID     *int64
	Position, Raw string
	Enabled       bool
}

func cleanLabel(s string) bool {
	return strings.TrimSpace(s) != "" && singleLine(s)
}

func singleLine(s string) bool {
	return !strings.ContainsFunc(s, unicode.IsControl) && !strings.ContainsAny(s, "\u2028\u2029")
}

func checkProfile(ctx context.Context, tx *sql.Tx, id *int64) error {
	if id == nil {
		return nil
	}
	if *id <= 0 {
		return fmt.Errorf("%w: positive profile ID required", ErrInvalidEdit)
	}
	var found int
	return tx.QueryRowContext(ctx, "SELECT 1 FROM profiles WHERE id=?", *id).Scan(&found)
}

func loadProcessRules(ctx context.Context, tx *sql.Tx) ([]ProcessRule, error) {
	out := []ProcessRule{}
	err := each(ctx, tx, "proxifier_rules", `SELECT id,name,match_kind,pattern,children,protocols,action,target_profile_id,target_group,enabled,sort_order
 FROM proxifier_rules ORDER BY sort_order,id`, nil, func(rows *sql.Rows) error {
		var p ProcessRule
		if err := rows.Scan(&p.ID, &p.Name, &p.MatchKind, &p.Pattern, &p.Children, &p.Protocols, &p.Action, &p.TargetProfileID, &p.TargetGroup, &p.Enabled, &p.SortOrder); err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

func (s *Store) ProcessRules(ctx context.Context) (out []ProcessRule, err error) {
	err = s.Read(ctx, func(tx *sql.Tx) error {
		var e error
		out, e = loadProcessRules(ctx, tx)
		return e
	})
	return
}

func (s *Store) SaveProcessRule(ctx context.Context, p ProcessRule) (ProcessRule, error) {
	if len(p.Name) > 512 || !singleLine(p.Name) {
		return ProcessRule{}, fmt.Errorf("%w: invalid process rule name", ErrInvalidEdit)
	}
	switch p.MatchKind {
	case "exe_name", "exe_path", "name_glob", "path_glob":
	default:
		return ProcessRule{}, fmt.Errorf("%w: invalid matchKind", ErrInvalidEdit)
	}
	if !cleanLabel(p.Pattern) || strings.ContainsAny(p.Pattern, ",\"'") || len(strings.TrimSpace(p.Pattern)) > 512 {
		return ProcessRule{}, fmt.Errorf("%w: invalid pattern", ErrInvalidEdit)
	}
	p.Pattern = strings.TrimSpace(p.Pattern)
	switch p.Protocols {
	case "tcp", "udp", "tcp,udp":
	default:
		return ProcessRule{}, fmt.Errorf("%w: invalid protocols", ErrInvalidEdit)
	}
	switch p.Action {
	case "follow_rules", "direct", "reject":
		p.TargetProfileID, p.TargetGroup = nil, nil
	case "force_group":
		if p.TargetGroup == nil || !cleanLabel(*p.TargetGroup) || p.TargetProfileID == nil {
			return ProcessRule{}, fmt.Errorf("%w: force_group requires a profile and group", ErrInvalidEdit)
		}
	default:
		return ProcessRule{}, fmt.Errorf("%w: invalid action", ErrInvalidEdit)
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := checkProfile(ctx, tx, p.TargetProfileID); err != nil {
			return err
		}
		args := []any{p.Name, p.MatchKind, p.Pattern, p.Children, p.Protocols, p.Action, p.TargetProfileID, p.TargetGroup, p.Enabled}
		if p.ID != 0 {
			return tx.QueryRowContext(ctx, `UPDATE proxifier_rules SET name=?,match_kind=?,pattern=?,children=?,protocols=?,action=?,target_profile_id=?,target_group=?,enabled=? WHERE id=? RETURNING sort_order`, append(args, p.ID)...).Scan(&p.SortOrder)
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*),coalesce(max(sort_order),-1)+1 FROM proxifier_rules").Scan(&count, &p.SortOrder); err != nil {
			return err
		}
		if count >= maxProcessRules {
			return fmt.Errorf("%w: maximum %d process rules", ErrInvalidEdit, maxProcessRules)
		}
		return tx.QueryRowContext(ctx, `INSERT INTO proxifier_rules(name,match_kind,pattern,children,protocols,action,target_profile_id,target_group,enabled,sort_order) VALUES(?,?,?,?,?,?,?,?,?,?) RETURNING id`, append(args, p.SortOrder)...).Scan(&p.ID)
	})
	if err != nil {
		return ProcessRule{}, err
	}
	return p, nil
}

func (s *Store) DeleteProcessRule(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error { return changeRow(ctx, tx, "DELETE FROM proxifier_rules WHERE id=?", id) })
}

// UserRules lists all scopes if profileID is nil, otherwise only that profile.
func (s *Store) UserRules(ctx context.Context, profileID *int64) ([]UserRule, error) {
	out := []UserRule{}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, "rules", `SELECT id,profile_id,position,sort_order,raw,enabled FROM rules WHERE source='user' AND (? IS NULL OR profile_id=?) ORDER BY position,sort_order,id`, []any{profileID, profileID}, func(rows *sql.Rows) error {
			var r UserRule
			if err := rows.Scan(&r.ID, &r.ProfileID, &r.Position, &r.SortOrder, &r.Raw, &r.Enabled); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

func requireUserRule(ctx context.Context, tx *sql.Tx, id int64) error {
	var source string
	if err := tx.QueryRowContext(ctx, "SELECT source FROM rules WHERE id=?", id).Scan(&source); err != nil {
		return err
	}
	if source != "user" {
		return ErrNotUserRule
	}
	return nil
}

const userScope = "source='user' AND profile_id IS ? AND position=?"

func (s *Store) SaveUserRule(ctx context.Context, r UserRule) (UserRule, error) {
	if (r.Position != "prepend" && r.Position != "append") || !ValidUserRule(r.Raw) {
		return UserRule{}, fmt.Errorf("%w: invalid position or rule syntax", ErrInvalidEdit)
	}
	r.Raw = strings.TrimSpace(r.Raw)
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if r.ID != 0 {
			if err := requireUserRule(ctx, tx, r.ID); err != nil {
				return err
			}
		}
		if err := checkProfile(ctx, tx, r.ProfileID); err != nil {
			return err
		}
		// Keep the existing order on edits, append when moving between scopes.
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(CASE WHEN id=? THEN sort_order END),max(sort_order)+1,0) FROM rules WHERE `+userScope, r.ID, r.ProfileID, r.Position).Scan(&r.SortOrder); err != nil {
			return err
		}
		if r.ID != 0 {
			return changeRow(ctx, tx, `UPDATE rules SET profile_id=?,position=?,sort_order=?,raw=?,enabled=? WHERE id=? AND source='user'`, r.ProfileID, r.Position, r.SortOrder, r.Raw, r.Enabled, r.ID)
		}
		return tx.QueryRowContext(ctx, `INSERT INTO rules(profile_id,source,position,sort_order,raw,enabled) VALUES(?,'user',?,?,?,?) RETURNING id`, r.ProfileID, r.Position, r.SortOrder, r.Raw, r.Enabled).Scan(&r.ID)
	})
	if err != nil {
		return UserRule{}, err
	}
	return r, nil
}

func (s *Store) DeleteUserRule(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := requireUserRule(ctx, tx, id); err != nil {
			return err
		}
		return changeRow(ctx, tx, "DELETE FROM rules WHERE id=? AND source='user'", id)
	})
}

func (s *Store) ReorderProcessRules(ctx context.Context, ids []int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error { return reorderRules(ctx, tx, "proxifier_rules", "1", nil, ids) })
}

func (s *Store) ReorderUserRules(ctx context.Context, profileID *int64, position string, ids []int64) error {
	if position != "prepend" && position != "append" {
		return fmt.Errorf("%w: invalid position", ErrInvalidEdit)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := checkProfile(ctx, tx, profileID); err != nil {
			return err
		}
		return reorderRules(ctx, tx, "rules", userScope, []any{profileID, position}, ids)
	})
}

// Only internal SQL constants are accepted for table and scope.
func reorderRules(ctx context.Context, tx *sql.Tx, table, scope string, args []any, ids []int64) error {
	remaining := map[int64]bool{}
	if err := each(ctx, tx, table, "SELECT id FROM "+table+" WHERE "+scope, args, func(rows *sql.Rows) error {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		remaining[id] = true
		return nil
	}); err != nil {
		return err
	}
	if len(ids) != len(remaining) {
		return fmt.Errorf("%w: incomplete order", ErrInvalidEdit)
	}
	for _, id := range ids {
		if !remaining[id] {
			return fmt.Errorf("%w: duplicate or unknown rule", ErrInvalidEdit)
		}
		delete(remaining, id)
	}
	for i, id := range ids {
		if err := changeRow(ctx, tx, "UPDATE "+table+" SET sort_order=? WHERE id=?", i, id); err != nil {
			return err
		}
	}
	return nil
}
