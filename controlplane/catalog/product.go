package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unicode"
)

// ErrInvalidEdit identifies invalid product-level field changes.
var ErrInvalidEdit = errors.New("invalid catalog edit")

// ProfileMetadata describes the stored profile without loading source contents.
type ProfileMetadata struct {
	ProfileSettings
	ID                                         int64
	SourceFormat                               *string
	UpdateIntervalMin, LastUpdatedAt, SoloNode *int64
}

// ProfilePatch changes only the fields supplied by the caller. The outer
// pointer of a nullable field is non-nil when the column should be changed.
type ProfilePatch struct {
	Name                                     *string
	URL, UserAgent, RuleSource, PrimaryGroup **string
	AutoUpdate, UseProxyUpdate               *bool
	UpdateIntervalMin                        **int64
	// SoloNode runs the library with one own node only; nil inside clears it.
	SoloNode **int64
}

// NodePatch changes user-owned node fields atomically. A nil userPatch or
// remark value clears that column when its outer pointer is present.
type NodePatch struct {
	UserPatch                     *Config
	Engine                        *string
	Remark                        **string
	Favorite, Hidden, NeedsReview *bool
	// Resync, when set, recomputes the node's Xray outbound and engine
	// from its stored state and this edit inside the write transaction.
	// Its error refuses the edit as invalid.
	Resync func(current NodeRecord, edit NodePatch) (xray Config, engine string, err error)
}

// NodeSummary is the stored node identity and editable flags. Backend
// connections and the merge patch are excluded from this projection.
type NodeSummary struct {
	IPFamily                                           string
	ID, OwnerProfile                                   int64
	Name, Type, Source, Engine                         string
	Remark                                             *string
	Favorite, Hidden, Stale, NeedsReview, HasUserPatch bool
	// InLibrary tells whether the node is one of the library's members.
	InLibrary bool
}

// GroupSummary is a stored group with ordered member references.
type GroupSummary struct {
	ID, SourceProfileID int64
	Name, Type, Source  string
	Hidden              bool
	Members             []Member
}

// BorrowMapping is a saved group decision and its source identity.
type BorrowMapping struct {
	Group           string
	SourceProfileID int64
	BorrowEntry
}

// ProfileDetail is a consistent catalog snapshot for profile editing.
// Override summaries contain metadata only.
type ProfileDetail struct {
	Profile ProfileMetadata
	// Nodes are the profile's own nodes; for the library, its members.
	Nodes []NodeSummary
	// OwnNodes are the library's own nodes (自建节点), in or out of it.
	OwnNodes   []NodeSummary
	Additions  []Addition
	Groups     []GroupSummary
	Selections map[string]Selection
	Overrides  []OverrideSummary
	Borrow     []BorrowMapping
	Refresh    RefreshStatus
}

// OverrideSummary identifies an enabled or disabled override without its code.
type OverrideSummary struct {
	ID, Priority        int64
	Name, Scope, Kind   string
	ProfileID           *int64
	Enabled, HasContent bool
}

// PrimaryGroup is the group the user bound to profile id; nil for none.
func (s *Store) PrimaryGroup(ctx context.Context, id int64) (*string, error) {
	var name *string
	err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT primary_group FROM profiles WHERE id=?`, id).Scan(&name)
	})
	return name, err
}

func readProfileMetadata(ctx context.Context, tx *sql.Tx, id int64) (ProfileMetadata, error) {
	var p ProfileMetadata
	e := tx.QueryRowContext(ctx, `SELECT id,kind,name,url,user_agent,rule_source,primary_group,auto_update,use_proxy_update,source_format,
        update_interval_min,last_updated_at,solo_node FROM profiles WHERE id=?`, id).
		Scan(&p.ID, &p.Kind, &p.Name, &p.URL, &p.UserAgent, &p.RuleSource, &p.PrimaryGroup, &p.AutoUpdate, &p.UseProxyUpdate,
			&p.SourceFormat, &p.UpdateIntervalMin, &p.LastUpdatedAt, &p.SoloNode)
	return p, e
}

// Detail reads profile metadata, ordered groups and nodes, and user edits in
// one transaction. Secrets from other profiles and non-editable engine inputs
// are never loaded into this view.
func (s *Store) Detail(ctx context.Context, id int64) (ProfileDetail, error) {
	d := ProfileDetail{Selections: make(map[string]Selection)}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		d.Profile, err = readProfileMetadata(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("read profile metadata: %w", err)
		}
		if d.Profile.Kind == "subscription" {
			d.Refresh, err = readRefreshStatus(ctx, tx, id)
			if err != nil {
				return fmt.Errorf("read profile refresh status: %w", err)
			}
		}
		if err = detailNodes(ctx, tx, &d); err != nil {
			return err
		}
		if d.Additions, err = loadAdditions(ctx, tx, id); err != nil {
			return err
		}
		if err = detailGroups(ctx, tx, &d); err != nil {
			return err
		}
		if err = detailSelections(ctx, tx, &d); err != nil {
			return err
		}
		if err = detailOverrides(ctx, tx, &d); err != nil {
			return err
		}
		return each(ctx, tx, "borrow map", `SELECT group_name,source_profile_id,mode,member_ids_json,user_set
            FROM borrow_group_map WHERE profile_id=? ORDER BY group_name`, []any{id}, func(r *sql.Rows) error {
			var b BorrowMapping
			var raw *string
			if err := r.Scan(&b.Group, &b.SourceProfileID, &b.Mode, &raw, &b.UserSet); err != nil {
				return err
			}
			if raw != nil {
				if err := json.Unmarshal([]byte(*raw), &b.NodeIDs); err != nil {
					return err
				}
			}
			d.Borrow = append(d.Borrow, b)
			return nil
		})
	})
	return d, err
}

func detailNodes(ctx context.Context, tx *sql.Tx, d *ProfileDetail) error {
	const columns = `SELECT n.id,n.owner_profile,n.upstream_name,n.type,n.source,n.engine,n.remark,
         n.favorite,n.hidden,n.stale,n.needs_review,n.user_patch IS NOT NULL,
         EXISTS(SELECT 1 FROM library_picks l WHERE l.node_id=n.id),
 COALESCE(json_extract(json_patch(coalesce(n.mihomo_spec,'{}'),coalesce(n.user_patch,'{}')),'$.server'),
 json_extract(n.xray_outbound,'$.settings.vnext[0].address'),json_extract(n.xray_outbound,'$.settings.servers[0].address'),'') FROM nodes n`
	read := func(what, q string, args []any, into *[]NodeSummary) error {
		return each(ctx, tx, what, q, args, func(r *sql.Rows) error {
			var n NodeSummary
			var host string
			if err := r.Scan(&n.ID, &n.OwnerProfile, &n.Name, &n.Type, &n.Source, &n.Engine, &n.Remark,
				&n.Favorite, &n.Hidden, &n.Stale, &n.NeedsReview, &n.HasUserPatch, &n.InLibrary, &host); err != nil {
				return err
			}
			if addr, err := netip.ParseAddr(host); err == nil {
				n.IPFamily = "v6"
				if addr.Unmap().Is4() {
					n.IPFamily = "v4"
				}
			}
			*into = append(*into, n)
			return nil
		})
	}
	own := columns + ` WHERE n.owner_profile=? ORDER BY n.sort_order,n.id`
	if d.Profile.Kind != "library" {
		return read("profile nodes", own, []any{d.Profile.ID}, &d.Nodes)
	}
	if err := read("library nodes", columns+` JOIN library_picks p ON p.node_id=n.id ORDER BY p.sort_order,n.id`, nil, &d.Nodes); err != nil {
		return err
	}
	return read("own nodes", own, []any{d.Profile.ID}, &d.OwnNodes)
}

func detailGroups(ctx context.Context, tx *sql.Tx, d *ProfileDetail) error {
	q := `SELECT id,profile_id,name,COALESCE(json_extract(spec_json,'$.type'),''),source,hidden,members_json
          FROM "groups" WHERE profile_id=?`
	args := []any{d.Profile.ID}
	if src := d.Profile.RuleSource; src != nil {
		if lender, ok := borrowSource(*src); ok {
			q += ` OR profile_id IN (SELECT id FROM profiles WHERE id=? AND kind IN ('subscription','local_yaml') AND rule_source IS NULL)`
			args = append(args, lender)
		}
	}
	q += ` ORDER BY profile_id<>?,sort_order,id`
	args = append(args, d.Profile.ID)
	return each(ctx, tx, "profile groups", q, args, func(r *sql.Rows) error {
		var g GroupSummary
		var raw string
		if err := r.Scan(&g.ID, &g.SourceProfileID, &g.Name, &g.Type, &g.Source, &g.Hidden, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &g.Members); err != nil {
			return err
		}
		d.Groups = append(d.Groups, g)
		return nil
	})
}

func detailSelections(ctx context.Context, tx *sql.Tx, d *ProfileDetail) error {
	return each(ctx, tx, "profile selections", `SELECT group_name, member,fixed FROM selections WHERE profile_id=?`, []any{d.Profile.ID}, func(r *sql.Rows) error {
		var group, raw string
		var selection Selection
		if err := r.Scan(&group, &raw, &selection.Fixed); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &selection.Member); err != nil {
			return err
		}
		d.Selections[group] = selection
		return nil
	})
}

func detailOverrides(ctx context.Context, tx *sql.Tx, d *ProfileDetail) error {
	return each(ctx, tx, "profile overrides", `SELECT id,profile_id,name,scope,kind,priority,enabled,content<>'' FROM overrides
        WHERE scope='global' OR profile_id=? ORDER BY priority,id`, []any{d.Profile.ID}, func(r *sql.Rows) error {
		var o OverrideSummary
		if err := r.Scan(&o.ID, &o.ProfileID, &o.Name, &o.Scope, &o.Kind, &o.Priority, &o.Enabled, &o.HasContent); err != nil {
			return err
		}
		d.Overrides = append(d.Overrides, o)
		return nil
	})
}

// PatchProfile changes requested metadata against the current profile and
// keeps the source kind and unmentioned preferences.
func (s *Store) PatchProfile(ctx context.Context, id int64, edit ProfilePatch) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		current, err := readProfileMetadata(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("read editable profile: %w", err)
		}
		p := current.ProfileSettings
		if edit.Name != nil {
			p.Name = *edit.Name
		}
		if edit.URL != nil {
			p.URL = *edit.URL
		}
		if edit.UserAgent != nil {
			p.UserAgent = *edit.UserAgent
		}
		if edit.RuleSource != nil {
			p.RuleSource = *edit.RuleSource
		}
		if edit.PrimaryGroup != nil {
			if *edit.PrimaryGroup == nil {
				p.PrimaryGroup = nil
			} else {
				trimmed := strings.TrimSpace(**edit.PrimaryGroup)
				if trimmed == "" || len(trimmed) > 1024 || strings.ContainsFunc(trimmed, unicode.IsControl) {
					return fmt.Errorf("%w: primary group must be a non-empty name without control characters", ErrInvalidEdit)
				}
				p.PrimaryGroup = &trimmed
			}
		}
		if edit.AutoUpdate != nil {
			p.AutoUpdate = *edit.AutoUpdate
		}
		if edit.UseProxyUpdate != nil {
			p.UseProxyUpdate = *edit.UseProxyUpdate
		}
		solo := current.SoloNode
		if edit.SoloNode != nil {
			solo = *edit.SoloNode
			if p.Kind != "library" {
				return fmt.Errorf("%w: only the node library runs a single node", ErrInvalidEdit)
			}
			if solo != nil {
				var owner int64
				var source string
				if err := tx.QueryRowContext(ctx, `SELECT owner_profile,source FROM nodes WHERE id=?`, *solo).Scan(&owner, &source); err != nil {
					return fmt.Errorf("read solo node: %w", err)
				}
				if owner != id || source != "user" {
					return fmt.Errorf("%w: a single node must be an own node of the library", ErrInvalidEdit)
				}
			}
		}
		if p.Kind == "library" {
			if edit.URL != nil || edit.UserAgent != nil || edit.AutoUpdate != nil || edit.UseProxyUpdate != nil || edit.UpdateIntervalMin != nil {
				return fmt.Errorf("%w: library does not have subscription settings", ErrInvalidEdit)
			}
		} else if err := validateProfile(&p); err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidEdit, err)
		}
		if p.Name == "" {
			return fmt.Errorf("%w: profile name is required", ErrInvalidEdit)
		}
		if edit.RuleSource != nil {
			if p.RuleSource != nil && !strings.HasPrefix(*p.RuleSource, "borrow:") {
				switch *p.RuleSource {
				case "template:bypass_cn", "template:fine", "template:global":
				default:
					return fmt.Errorf("%w: unknown rule source", ErrInvalidEdit)
				}
			}
			if err := validateRuleSource(ctx, tx, id, p.RuleSource); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return err
				}
				return fmt.Errorf("%w: %s", ErrInvalidEdit, err)
			}
		}
		interval := current.UpdateIntervalMin
		if edit.UpdateIntervalMin != nil {
			interval = *edit.UpdateIntervalMin
			if p.Kind != "subscription" || interval != nil && (*interval < 1 || *interval > 525600) {
				return fmt.Errorf("%w: update interval must be between 1 and 525600 minutes for subscriptions", ErrInvalidEdit)
			}
		}
		if err := changeRow(ctx, tx, `UPDATE profiles SET name=?,url=?,user_agent=?,auto_update=?,use_proxy_update=?,rule_source=?,primary_group=?,
            update_interval_min=?,solo_node=? WHERE id=?`, p.Name, p.URL, p.UserAgent, p.AutoUpdate, p.UseProxyUpdate, p.RuleSource, p.PrimaryGroup, interval, solo, id); err != nil {
			return err
		}
		if !sameString(p.RuleSource, current.RuleSource) {
			if _, err := tx.ExecContext(ctx, `DELETE FROM borrow_group_map WHERE profile_id=?`, id); err != nil {
				return fmt.Errorf("reset borrow map: %w", err)
			}
		}
		return nil
	})
}

// PatchNode keeps backend identity and changes all supplied user fields in one transaction.
func (s *Store) PatchNode(ctx context.Context, id int64, edit NodePatch) error {
	if edit.Engine != nil {
		switch *edit.Engine {
		case "auto", "auto:xray", "mihomo", "xray":
		default:
			return fmt.Errorf("%w: unknown engine choice", ErrInvalidEdit)
		}
	}
	var remark *string
	if edit.Remark != nil {
		remark = *edit.Remark
	}
	if edit.NeedsReview != nil && *edit.NeedsReview {
		return fmt.Errorf("%w: needsReview can only be cleared", ErrInvalidEdit)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		engine := edit.Engine
		resynced := false
		var xray *string
		if edit.Resync != nil {
			current, err := readNodeRecord(ctx, tx, id)
			if err != nil {
				return err
			}
			out, chosen, err := edit.Resync(current, edit)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrInvalidEdit, err)
			}
			if xray, err = optionalConfig(out); err != nil {
				return fmt.Errorf("encode Xray outbound: %w", err)
			}
			engine, resynced = &chosen, true
		}
		var patch *string
		if edit.UserPatch != nil {
			settled, err := settleChainDNS(ctx, tx, id, *edit.UserPatch)
			if err != nil {
				return err
			}
			if patch, err = optionalConfig(settled); err != nil {
				return fmt.Errorf("%w: %s", ErrInvalidEdit, err)
			}
		}
		return changeRow(ctx, tx, `UPDATE nodes SET
            user_patch=CASE WHEN ? THEN ? ELSE user_patch END, remark=CASE WHEN ? THEN ? ELSE remark END,
            engine=COALESCE(?,engine),favorite=COALESCE(?,favorite),hidden=COALESCE(?,hidden),
            needs_review=COALESCE(?,needs_review),
            xray_outbound=CASE WHEN ? THEN ? ELSE xray_outbound END,
            caps=CASE WHEN NOT ? THEN caps WHEN ? IS NULL THEN caps&~? ELSE caps|? END
            WHERE id=?`, edit.UserPatch != nil, patch, edit.Remark != nil, remark, engine, edit.Favorite, edit.Hidden,
			edit.NeedsReview, resynced, xray, resynced, xray, capabilityXray, capabilityXray, id)
	})
}

func borrowSource(src string) (int64, bool) {
	if len(src) < 7 || src[:7] != "borrow:" {
		return 0, false
	}
	v, err := borrowID(src[7:])
	return v, err == nil && v > 0
}
