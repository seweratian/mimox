package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

// Load opens a schema-v6 database in SQLite read-only mode and reads a single
// consistent snapshot. The database is closed before the snapshot is returned.
func Load(ctx context.Context, path string, profileID int64) (_ Snapshot, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Snapshot{}, err
	}
	name := filepath.ToSlash(abs)
	if len(name) >= 2 && name[1] == ':' {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return Snapshot{}, fmt.Errorf("open catalog: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("begin catalog snapshot: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return Snapshot{}, fmt.Errorf("read catalog schema: %w", err)
	}
	if version != 6 {
		return Snapshot{}, fmt.Errorf("catalog schema %d: expected 6", version)
	}
	snap, err := loadSnapshot(ctx, tx, profileID)
	if err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, fmt.Errorf("finish catalog snapshot: %w", err)
	}
	return snap, nil
}

func loadSnapshot(ctx context.Context, tx *sql.Tx, id int64) (Snapshot, error) {
	s := Snapshot{Selections: map[string]Selection{}, BorrowMap: map[string]BorrowEntry{}}
	var err error
	s.Profile, err = loadProfile(ctx, tx, id, false)
	if err != nil {
		return s, fmt.Errorf("load profile %d: %w", id, err)
	}
	s.Layers, err = loadLayers(ctx, tx, id, false)
	if err != nil {
		return s, err
	}
	if src := s.Profile.RuleSource; src != nil && strings.HasPrefix(*src, "borrow:") {
		if lenderID, e := borrowID((*src)[7:]); e == nil {
			p, e := loadProfile(ctx, tx, lenderID, true)
			if e == nil {
				s.Lender = &p
				s.LenderLayers, err = loadLayers(ctx, tx, lenderID, true)
				if err != nil {
					return s, err
				}
			} else if !errors.Is(e, sql.ErrNoRows) {
				return s, fmt.Errorf("load lender %d: %w", lenderID, e)
			}
		}
	}
	if err := each(ctx, tx, "nodes", `SELECT id, owner_profile, source, type, upstream_name, engine, remark, mihomo_spec, user_patch, xray_outbound, stale, sort_order FROM nodes ORDER BY id`, nil, func(r *sql.Rows) error {
		var n Node
		var spec, patch, xray *string
		if err := r.Scan(&n.ID, &n.OwnerProfile, &n.Source, &n.Type, &n.UpstreamName, &n.Engine, &n.Remark, &spec, &patch, &xray, &n.Stale, &n.SortOrder); err != nil {
			return err
		}
		for _, field := range []struct {
			raw  *string
			dest *Config
			name string
		}{
			{spec, &n.MihomoSpec, "mihomo_spec"}, {patch, &n.UserPatch, "user_patch"}, {xray, &n.XrayOutbound, "xray_outbound"},
		} {
			if field.raw == nil {
				continue
			}
			cfg, err := decodeConfig(*field.raw)
			if err != nil {
				return fmt.Errorf("node %d %s: %w", n.ID, field.name, err)
			}
			*field.dest = cfg
		}
		s.Nodes = append(s.Nodes, n)
		return nil
	}); err != nil {
		return s, err
	}
	if s.Profile.Kind == "library" {
		if err := each(ctx, tx, "library_picks", "SELECT node_id FROM library_picks ORDER BY sort_order, node_id", nil, func(r *sql.Rows) error {
			var node int64
			if err := r.Scan(&node); err != nil {
				return err
			}
			s.LibraryPicks = append(s.LibraryPicks, node)
			return nil
		}); err != nil {
			return s, err
		}
	}
	args := []any{id}
	if err := each(ctx, tx, "group_additions", `SELECT id, group_name, member, position FROM group_additions WHERE profile_id=? ORDER BY id`, args, func(r *sql.Rows) error {
		var a Addition
		var raw, pos string
		if err := r.Scan(&a.ID, &a.GroupName, &raw, &pos); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &a.Member); err != nil {
			return err
		}
		a.Head = pos == "head"
		s.Additions = append(s.Additions, a)
		return nil
	}); err != nil {
		return s, err
	}
	if err := each(ctx, tx, "selections", `SELECT group_name, member, fixed FROM selections WHERE profile_id=? ORDER BY rowid`, args, func(r *sql.Rows) error {
		var name, raw string
		var sel Selection
		if err := r.Scan(&name, &raw, &sel.Fixed); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &sel.Member); err != nil {
			return err
		}
		s.Selections[name] = sel
		return nil
	}); err != nil {
		return s, err
	}
	if err := each(ctx, tx, "overrides", `SELECT id,name,kind,content,priority FROM overrides WHERE enabled=1 AND (scope='global' OR profile_id=?) ORDER BY id`, args, func(r *sql.Rows) error {
		var o Override
		if err := r.Scan(&o.ID, &o.Name, &o.Kind, &o.Content, &o.Priority); err != nil {
			return err
		}
		s.Overrides = append(s.Overrides, o)
		return nil
	}); err != nil {
		return s, err
	}
	if s.Lender != nil {
		if err := each(ctx, tx, "borrow_group_map", `SELECT group_name,mode,member_ids_json,user_set FROM borrow_group_map WHERE profile_id=? ORDER BY rowid`, args, func(r *sql.Rows) error {
			var name string
			var raw *string
			var entry BorrowEntry
			if err := r.Scan(&name, &entry.Mode, &raw, &entry.UserSet); err != nil {
				return err
			}
			if raw != nil {
				if err := json.Unmarshal([]byte(*raw), &entry.NodeIDs); err != nil {
					return err
				}
			}
			s.BorrowMap[name] = entry
			return nil
		}); err != nil {
			return s, err
		}
	}
	if err := each(ctx, tx, "proxifier_rules", `SELECT id,name,match_kind,pattern,children,protocols,action,target_profile_id,target_group,enabled
        FROM proxifier_rules ORDER BY sort_order,id`, nil, func(r *sql.Rows) error {
		var p ProcessRule
		if err := r.Scan(&p.ID, &p.Name, &p.MatchKind, &p.Pattern, &p.Children, &p.Protocols, &p.Action, &p.TargetProfileID, &p.TargetGroup, &p.Enabled); err != nil {
			return err
		}
		s.ProcessRules = append(s.ProcessRules, p)
		return nil
	}); err != nil {
		return s, err
	}
	return s, nil
}

func loadProfile(ctx context.Context, tx *sql.Tx, id int64, lender bool) (Profile, error) {
	query := `SELECT id,kind,name,rule_source,solo_node,base_extra_json FROM profiles WHERE id=?`
	if lender {
		query += ` AND kind IN ('subscription','local_yaml') AND rule_source IS NULL`
	}
	var p Profile
	var raw string
	if err := tx.QueryRowContext(ctx, query, id).Scan(&p.ID, &p.Kind, &p.Name, &p.RuleSource, &p.SoloNode, &raw); err != nil {
		return p, err
	}
	cfg, err := decodeConfig(raw)
	p.BaseExtra = cfg
	return p, err
}

func loadLayers(ctx context.Context, tx *sql.Tx, id int64, lender bool) (Layers, error) {
	out := Layers{Groups: []Group{}, Rules: []string{}, PrependRules: []string{}, AppendRules: []string{}, ProxyProviders: map[string]Config{}, RuleProviders: map[string]Config{}}
	args := []any{id}
	if err := each(ctx, tx, "groups", `SELECT name,spec_json,members_json FROM groups WHERE profile_id=? ORDER BY sort_order,id`, args, func(r *sql.Rows) error {
		var g Group
		var spec, members string
		if err := r.Scan(&g.Name, &spec, &members); err != nil {
			return err
		}
		cfg, err := decodeConfig(spec)
		if err != nil {
			return err
		}
		g.Spec = cfg
		if err := json.Unmarshal([]byte(members), &g.Members); err != nil {
			return err
		}
		out.Groups = append(out.Groups, g)
		return nil
	}); err != nil {
		return out, err
	}
	query := `SELECT profile_id,source,position,raw,enabled FROM rules WHERE profile_id=? OR profile_id IS NULL ORDER BY sort_order,id`
	if err := each(ctx, tx, "rules", query, args, func(r *sql.Rows) error {
		var owner *int64
		var source, pos, raw string
		var enabled bool
		if err := r.Scan(&owner, &source, &pos, &raw, &enabled); err != nil {
			return err
		}
		switch {
		case source == "subscription" && owner != nil && (!lender || enabled):
			out.Rules = append(out.Rules, raw)
		case source == "user" && enabled && (!lender || owner != nil):
			switch pos {
			case "prepend":
				out.PrependRules = append(out.PrependRules, raw)
			case "append":
				out.AppendRules = append(out.AppendRules, raw)
			}
		}
		return nil
	}); err != nil {
		return out, err
	}
	if err := each(ctx, tx, "providers", `SELECT kind,name,spec_json FROM providers WHERE profile_id=? ORDER BY id`, args, func(r *sql.Rows) error {
		var kind, name, raw string
		if err := r.Scan(&kind, &name, &raw); err != nil {
			return err
		}
		if kind != "rule" && (lender || kind != "proxy") {
			return nil
		}
		cfg, err := decodeConfig(raw)
		if err != nil {
			return err
		}
		if kind == "rule" {
			out.RuleProviders[name] = cfg
		} else {
			out.ProxyProviders[name] = cfg
		}
		return nil
	}); err != nil {
		return out, err
	}
	return out, nil
}

func each(ctx context.Context, tx *sql.Tx, table, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return fmt.Errorf("decode %s: %w", table, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read %s: %w", table, err)
	}
	return nil
}

func borrowID(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	unsigned := strings.TrimPrefix(strings.TrimPrefix(raw, "-"), "+")
	if strings.HasPrefix(strings.ToLower(unsigned), "0x") {
		n, err := strconv.ParseUint(unsigned[2:], 16, 64)
		if strings.HasPrefix(raw, "-") {
			return -int64(n), err
		}
		return int64(n), err
	}
	return strconv.ParseInt(raw, 10, 64)
}
