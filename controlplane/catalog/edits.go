package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ProfileSettings are the editable settings for a subscription or local YAML.
type ProfileSettings struct {
	Kind, Name                               string
	URL, UserAgent, RuleSource, PrimaryGroup *string
	AutoUpdate, UseProxyUpdate               bool
}

func validateProfile(p *ProfileSettings) error {
	switch p.Kind {
	case "subscription":
		if p.URL == nil {
			return fmt.Errorf("subscription URL is required")
		}
		u, err := url.Parse(*p.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("subscription URL must use HTTP or HTTPS")
		}
		if p.Name == "" {
			p.Name = subscriptionName(*p.URL)
		}
	case "local_yaml":
		if p.Name == "" || p.URL != nil {
			return fmt.Errorf("local YAML requires a name and has no URL")
		}
	default:
		return fmt.Errorf("unsupported source kind")
	}
	return nil
}

// CreateProfile creates an editable source before its first content import.
func (s *Store) CreateProfile(ctx context.Context, p ProfileSettings) (int64, error) {
	if err := validateProfile(&p); err != nil {
		return 0, err
	}
	var id int64
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := validateRuleSource(ctx, tx, 0, p.RuleSource); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO profiles(kind,name,url,user_agent,auto_update,use_proxy_update,rule_source,primary_group)
            VALUES(?,?,?,?,?,?,?,?) RETURNING id`, p.Kind, p.Name, p.URL, p.UserAgent, p.AutoUpdate, p.UseProxyUpdate, p.RuleSource, p.PrimaryGroup).Scan(&id); err != nil {
			return fmt.Errorf("insert profile: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// UpdateProfile replaces the editable settings while preserving source identity.
func (s *Store) UpdateProfile(ctx context.Context, id int64, p ProfileSettings) error {
	if err := validateProfile(&p); err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if err := validateRuleSource(ctx, tx, id, p.RuleSource); err != nil {
			return err
		}
		var oldRuleSource *string
		if err := tx.QueryRowContext(ctx, `SELECT rule_source FROM profiles WHERE id=? AND kind=?`, id, p.Kind).Scan(&oldRuleSource); err != nil {
			return fmt.Errorf("read editable profile: %w", err)
		}
		if err := changeRow(ctx, tx, `UPDATE profiles SET name=?,url=?,user_agent=?,auto_update=?,
            use_proxy_update=?,rule_source=?,primary_group=? WHERE id=?`, p.Name, p.URL, p.UserAgent, p.AutoUpdate, p.UseProxyUpdate, p.RuleSource, p.PrimaryGroup, id); err != nil {
			return err
		}
		if !sameString(p.RuleSource, oldRuleSource) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM borrow_group_map WHERE profile_id=?`, id); err != nil {
				return fmt.Errorf("reset borrow map: %w", err)
			}
		}
		return nil
	})
}

func sameString(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// Remove JSON references before deleting a node or an entire source. Keep
// other picks in their original order. The filter is always a fixed SQL column.
func removeNodeReferences(ctx context.Context, tx *sql.Tx, column string, id int64) error {
	removed := `WITH removed AS (SELECT id FROM nodes WHERE ` + column + `=?) `
	for _, table := range []string{"selections", "group_additions"} {
		if _, err := tx.ExecContext(ctx, removed+`DELETE FROM `+table+`
    WHERE CASE WHEN json_valid(member) THEN json_extract(member,'$.node') END IN removed`, id); err != nil {
			return fmt.Errorf("delete node references: %w", err)
		}
	}
	_, err := tx.ExecContext(ctx, removed+`UPDATE borrow_group_map SET member_ids_json=(
     SELECT json_group_array(j.value) FROM json_each(member_ids_json) j WHERE j.value NOT IN removed)
   WHERE mode='pick' AND json_valid(member_ids_json) AND EXISTS(
     SELECT 1 FROM json_each(member_ids_json) j WHERE j.value IN removed)`, id)
	return err
}

// DeleteProfile removes a source and releases references from other profiles.
func (s *Store) DeleteProfile(ctx context.Context, id int64) error {
	var previous *string
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var kind string
		if err := tx.QueryRowContext(ctx, `SELECT kind,raw_rel_path FROM profiles WHERE id=?`, id).Scan(&kind, &previous); err != nil {
			return err
		}
		if kind == "library" {
			return ErrLibraryProtected
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profiles SET rule_source='template:bypass_cn' WHERE rule_source=?`, fmt.Sprintf("borrow:%d", id)); err != nil {
			return fmt.Errorf("reset deleted lender: %w", err)
		}
		if err := removeNodeReferences(ctx, tx, "owner_profile", id); err != nil {
			return err
		}
		return changeRow(ctx, tx, `DELETE FROM profiles WHERE id=? AND kind IN ('subscription','local_yaml')`, id)
	})
	if err == nil {
		s.discardRaw(ctx, id, previous)
	}
	return err
}

// SetNodePatch replaces the stored merge patch. A nil patch clears it.
func (s *Store) SetNodePatch(ctx context.Context, id int64, patch Config) error {
	value, err := optionalConfig(patch)
	if err != nil {
		return fmt.Errorf("encode node patch: %w", err)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		return changeRow(ctx, tx, `UPDATE nodes SET user_patch=? WHERE id=?`, value, id)
	})
}

// SetNodeEngine updates the stored manual or automatic engine choice.
func (s *Store) SetNodeEngine(ctx context.Context, id int64, engine string) error {
	switch engine {
	case "auto", "auto:xray", "mihomo", "xray":
	default:
		return fmt.Errorf("unknown engine choice")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		return changeRow(ctx, tx, `UPDATE nodes SET engine=? WHERE id=?`, engine, id)
	})
}

// SetNodeRemark sets a display name or clears it to the upstream name.
func (s *Store) SetNodeRemark(ctx context.Context, id int64, remark *string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		return changeRow(ctx, tx, `UPDATE nodes SET remark=? WHERE id=?`, remark, id)
	})
}

// SetSelection stores either a fixed or a remembered temporary choice.
func (s *Store) SetSelection(ctx context.Context, profileID int64, group string, selection Selection) error {
	encoded, err := json.Marshal(selection.Member)
	if err != nil {
		return fmt.Errorf("encode selection: %w", err)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if selection.Member.Node != nil {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)`, *selection.Member.Node).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("selection node: %w", sql.ErrNoRows)
			}
		}
		return changeRow(ctx, tx, `INSERT INTO selections(profile_id,group_name,member,fixed)
            SELECT id,?,?,? FROM profiles WHERE id=?
            ON CONFLICT(profile_id,group_name) DO UPDATE SET member=excluded.member,fixed=excluded.fixed`, group, string(encoded), selection.Fixed, profileID)
	})
}

// DeleteSelection clears an existing choice.
func (s *Store) DeleteSelection(ctx context.Context, profileID int64, group string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM selections WHERE profile_id=? AND group_name=?`, profileID, group)
		return err
	})
}

// OverrideSettings holds an enabled or disabled global/profile override.
type OverrideSettings struct {
	Override
	ProfileID   *int64
	Enabled     bool
	KeepContent bool
}

// SaveOverride creates an override when ID is zero, or replaces an existing one.
func (s *Store) SaveOverride(ctx context.Context, o OverrideSettings) (int64, error) {
	switch o.Kind {
	case "visual", "yaml_merge", "script":
	default:
		return 0, fmt.Errorf("unknown override kind")
	}
	scope := "global"
	if o.ProfileID != nil {
		scope = "profile"
	}
	id := o.ID
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if o.ProfileID != nil {
			var profileID int64
			if err := tx.QueryRowContext(ctx, `SELECT id FROM profiles WHERE id=?`, *o.ProfileID).Scan(&profileID); err != nil {
				return fmt.Errorf("read override profile: %w", err)
			}
		}
		if id != 0 && o.KeepContent {
			return changeRow(ctx, tx, `UPDATE overrides SET name=?,scope=?,profile_id=?,kind=?,enabled=?,priority=? WHERE id=?`,
				o.Name, scope, o.ProfileID, o.Kind, o.Enabled, o.Priority, id)
		}
		fields := []any{o.Name, scope, o.ProfileID, o.Kind, o.Content, o.Enabled, o.Priority}
		if id != 0 {
			return changeRow(ctx, tx, `UPDATE overrides SET name=?,scope=?,profile_id=?,kind=?,content=?,enabled=?,priority=? WHERE id=?`, append(fields, id)...)
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO overrides(name,scope,profile_id,kind,content,enabled,priority)
            VALUES(?,?,?,?,?,?,?) RETURNING id`, fields...).Scan(&id); err != nil {
			return fmt.Errorf("insert override: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// DeleteOverride removes the stored override.
func (s *Store) DeleteOverride(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error { return changeRow(ctx, tx, `DELETE FROM overrides WHERE id=?`, id) })
}

// SetBorrowEntry sets or resets an entry in an existing borrower's map.
func (s *Store) SetBorrowEntry(ctx context.Context, profileID, lenderID int64, group string, e BorrowEntry) error {
	var encoded *string
	switch e.Mode {
	case "as_is", "all_nodes", "follow_main":
	case "pick":
		if len(e.NodeIDs) == 0 {
			return fmt.Errorf("borrow pick requires at least one node")
		}
		data, err := json.Marshal(e.NodeIDs)
		if err != nil {
			return err
		}
		val := string(data)
		encoded = &val
	default:
		return fmt.Errorf("unknown borrow mode")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		p, err := loadProfile(ctx, tx, profileID, false)
		if err != nil {
			return fmt.Errorf("read borrower: %w", err)
		}
		if p.RuleSource == nil || !strings.HasPrefix(*p.RuleSource, "borrow:") {
			return fmt.Errorf("%w: profile has no lender", ErrInvalidEdit)
		}
		current, err := borrowID((*p.RuleSource)[7:])
		if err != nil || current != lenderID {
			return fmt.Errorf("%w: borrow lender changed", ErrInvalidEdit)
		}
		if _, err := loadProfile(ctx, tx, lenderID, true); err != nil {
			return fmt.Errorf("read lender: %w", err)
		}
		if e.Mode == "pick" {
			for _, id := range e.NodeIDs {
				var exists bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)`, id).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return fmt.Errorf("borrow pick node: %w", sql.ErrNoRows)
				}
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO borrow_group_map(profile_id,source_profile_id,group_name,mode,member_ids_json,user_set)
            VALUES(?,?,?,?,?,?) ON CONFLICT(profile_id,group_name) DO UPDATE SET
            source_profile_id=excluded.source_profile_id,mode=excluded.mode,member_ids_json=excluded.member_ids_json,user_set=excluded.user_set`,
			profileID, lenderID, group, e.Mode, encoded, e.UserSet)
		if err != nil {
			return fmt.Errorf("save borrow entry: %w", err)
		}
		return nil
	})
}

// DeleteBorrowEntry clears the stored entry so the compiler can infer its mode.
func (s *Store) DeleteBorrowEntry(ctx context.Context, profileID int64, group string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM borrow_group_map WHERE profile_id=? AND group_name=?`, profileID, group)
		return err
	})
}

func changeRow(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("change catalog row: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func optionalConfig(cfg Config) (*string, error) {
	if cfg == nil {
		return nil, nil
	}
	encoded, err := CanonicalJSON(cfg)
	if err != nil {
		return nil, err
	}
	return &encoded, nil
}

func validateRuleSource(ctx context.Context, tx *sql.Tx, profileID int64, raw *string) error {
	if raw == nil || !strings.HasPrefix(*raw, "borrow:") {
		return nil
	}
	lender, err := borrowID((*raw)[7:])
	if err != nil || lender <= 0 || lender == profileID || *raw != fmt.Sprintf("borrow:%d", lender) {
		return fmt.Errorf("invalid borrow lender ID")
	}
	if _, err := loadProfile(ctx, tx, lender, true); err != nil {
		return fmt.Errorf("read borrow lender: %w", err)
	}
	return nil
}
