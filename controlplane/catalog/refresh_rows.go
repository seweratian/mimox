package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

type storedCandidate struct {
	StoredIdentity
	remark            *string
	spec, patch, xray *string
	source            string
	owner             int64
}

func readIdentities(ctx context.Context, tx *sql.Tx, profileID int64) ([]StoredIdentity, error) {
	referenced := map[int64]bool{}
	if err := each(ctx, tx, "node references", `
        SELECT json_extract(member,'$.node') FROM selections
            WHERE json_type(CASE WHEN json_valid(member) THEN member END,'$.node')='integer'
        UNION SELECT json_extract(member,'$.node') FROM group_additions
            WHERE json_type(CASE WHEN json_valid(member) THEN member END,'$.node')='integer'
        UNION SELECT node_id FROM library_picks
        UNION SELECT j.value FROM borrow_group_map b, json_each(
            CASE WHEN json_valid(b.member_ids_json) THEN b.member_ids_json END
        ) j WHERE b.mode='pick' AND j.type='integer'`, nil, func(r *sql.Rows) error {
		var id int64
		if err := r.Scan(&id); err != nil {
			return err
		}
		referenced[id] = true
		return nil
	}); err != nil {
		return nil, err
	}
	var nodes []storedCandidate
	targets := map[string]bool{}
	err := each(ctx, tx, "refresh nodes", `SELECT id,owner_profile,source,type,upstream_name,upstream_id,fp_core,fp_full,
        remark,user_patch,mihomo_spec,xray_outbound,favorite FROM nodes ORDER BY id`, nil, func(r *sql.Rows) error {
		var n storedCandidate
		var favorite bool
		if err := r.Scan(&n.ID, &n.owner, &n.source, &n.Type, &n.Name, &n.UpstreamID, &n.Fingerprint.Core, &n.Fingerprint.Full,
			&n.remark, &n.patch, &n.spec, &n.xray, &favorite); err != nil {
			return err
		}
		n.HasUserData = n.remark != nil || n.patch != nil || favorite
		if n.spec != nil {
			spec, err := decodeConfig(*n.spec)
			if err != nil {
				return fmt.Errorf("read node %d native spec: %w", n.ID, err)
			}
			dialer := spec["dialer-proxy"]
			if n.patch != nil {
				patch, err := decodeConfig(*n.patch)
				if err != nil {
					return fmt.Errorf("read node %d user patch: %w", n.ID, err)
				}
				if value, found := patch["dialer-proxy"]; found {
					dialer = value
				}
			}
			if dialer != nil {
				target := strings.TrimSpace(identityText(dialer))
				if target != "" && !BuiltinProxy(target) {
					targets[target] = true
				}
			}
		}
		nodes = append(nodes, n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := []StoredIdentity{}
	for _, node := range nodes {
		if node.owner != profileID || node.source != "subscription" {
			continue
		}
		n := node.StoredIdentity
		n.HasUserData = n.HasUserData || referenced[n.ID] || targets[strings.TrimSpace(n.Name)]
		if node.spec == nil && node.xray != nil {
			xray, err := decodeConfig(*node.xray)
			if err != nil {
				return nil, fmt.Errorf("read Xray spec of node %d: %w", n.ID, err)
			}
			n.Fingerprint.Full, err = XrayHash(xray)
			if err != nil {
				return nil, fmt.Errorf("hash Xray spec of node %d: %w", n.ID, err)
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// BuiltinProxy reports whether name is one of the outbounds mihomo
// v1.19.34 registers before any proxy or group (config.parseProxies).
func BuiltinProxy(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "COMPATIBLE", "PASS", "PASS-RULE":
		return true
	}
	return false
}

type preparedNode struct {
	identity        IncomingIdentity
	spec, xray, raw *string
	// native is spec decoded, for the own-node write paths.
	native      Config
	caps        int64
	needsReview bool
}

func prepareNodes(nodes []SubscriptionNode) ([]preparedNode, error) {
	out := make([]preparedNode, len(nodes))
	for i, n := range nodes {
		fp, err := SubscriptionFingerprint(n)
		if err != nil {
			return nil, fmt.Errorf("fingerprint source node %d: %w", i, err)
		}
		spec, err := optionalConfig(n.Spec)
		if err != nil {
			return nil, fmt.Errorf("encode native source node %d: %w", i, err)
		}
		xray, err := optionalConfig(n.XrayOutbound)
		if err != nil {
			return nil, fmt.Errorf("encode Xray source node %d: %w", i, err)
		}
		out[i] = preparedNode{IncomingIdentity{Type: n.Type, Name: n.Name, UpstreamID: n.UpstreamID, Fingerprint: fp}, spec, xray, n.SourceRaw, n.Spec, n.Caps, n.NeedsReview}
	}
	return out, nil
}

// applyNodes writes the plan. A matched node the user patched keeps its
// patch; when its upstream spec changed beyond a rename it is flagged for
// review until the user confirms it (needsReview=false), and the flagged
// IDs are reported.
func applyNodes(ctx context.Context, tx *sql.Tx, profileID int64, plan IdentityPlan, nodes []preparedNode, report *RefreshReport) (map[string]int64, error) {
	ids := map[string]int64{}
	inserted := report.Inserted
	for _, i := range plan.matchOrder {
		m, n := plan.Matched[i], nodes[i]
		k := n.identity
		review, err := reviewAfterRefresh(ctx, tx, m.ID, n.spec)
		if err != nil {
			return nil, err
		}
		err = changeRow(ctx, tx, `UPDATE nodes SET type=?,upstream_name=?,upstream_id=COALESCE(?,upstream_id),fp_full=?,fp_core=?,
            mihomo_spec=?,xray_outbound=?,caps=?,engine=CASE WHEN ? IS NULL AND engine LIKE 'auto%' THEN 'auto:xray' ELSE engine END,
            stale=0,needs_review=? WHERE id=?`, k.Type, k.Name, k.UpstreamID, k.Fingerprint.Full, k.Fingerprint.Core, n.spec, n.xray, n.caps, n.spec, review, m.ID)
		if err != nil {
			return nil, fmt.Errorf("update matched node %d: %w", m.ID, err)
		}
		if review {
			report.ReviewNodeIDs = append(report.ReviewNodeIDs, m.ID)
		}
		ids[k.Name] = m.ID
	}
	for _, i := range plan.Inserts {
		n := nodes[i]
		k := n.identity
		engine := "auto"
		if n.spec == nil {
			engine = "auto:xray"
		}
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO nodes(owner_profile,source,type,upstream_name,upstream_id,fp_full,fp_core,mihomo_spec,
            xray_outbound,source_raw,caps,engine,sort_order) VALUES(?,'subscription',?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			profileID, k.Type, k.Name, k.UpstreamID, k.Fingerprint.Full, k.Fingerprint.Core, n.spec, n.xray, n.raw, n.caps, engine, i).Scan(&id)
		if err != nil {
			return nil, fmt.Errorf("insert source node: %w", err)
		}
		ids[k.Name], inserted[i] = id, id
	}
	for _, id := range plan.Deletes {
		if err := changeRow(ctx, tx, `DELETE FROM nodes WHERE id=?`, id); err != nil {
			return nil, err
		}
	}
	review := map[int64]bool{}
	for _, id := range plan.NeedsReview {
		review[id] = true
	}
	for _, id := range plan.Stale {
		if err := changeRow(ctx, tx, `UPDATE nodes SET stale=1,needs_review=? WHERE id=?`, review[id], id); err != nil {
			return nil, err
		}
		if review[id] {
			report.ReviewNodeIDs = append(report.ReviewNodeIDs, id)
		}
	}
	return ids, nil
}

func replaceSourceLayers(ctx context.Context, tx *sql.Tx, profileID int64, sub Subscription, ids map[string]int64, report *RefreshReport) error {
	for _, table := range []string{"groups", "rules", "providers"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM "`+table+`" WHERE profile_id=? AND source='subscription'`, profileID); err != nil {
			return fmt.Errorf("replace source %s: %w", table, err)
		}
	}
	names := map[string]bool{}
	for _, g := range sub.Groups {
		names[g.Name] = true
	}
	for i, g := range sub.Groups {
		refs := make([]Member, 0, len(g.Members))
		for _, name := range g.Members {
			if id, ok := ids[name]; ok {
				refs = append(refs, Member{Node: &id})
			} else if BuiltinProxy(name) {
				refs = append(refs, Member{Builtin: &name})
			} else {
				refs = append(refs, Member{Group: &name})
				if !names[name] {
					report.Warnings = append(report.Warnings, fmt.Sprintf("策略组「%s」引用了不存在的「%s」", g.Name, name))
				}
			}
		}
		members, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		spec, err := CanonicalJSON(g.Spec)
		if err != nil {
			return rejected(fmt.Errorf("encode source group: %w", err))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO "groups"(profile_id,source,name,spec_json,members_json,sort_order)
            VALUES(?,'subscription',?,?,?,?)`, profileID, g.Name, spec, string(members), i)
		if err != nil {
			return fmt.Errorf("insert source group: %w", err)
		}
	}
	for i, rule := range sub.Rules {
		if _, err := tx.ExecContext(ctx, `INSERT INTO rules(profile_id,source,position,sort_order,raw)
            VALUES(?,'subscription','base',?,?)`, profileID, i, rule); err != nil {
			return fmt.Errorf("insert source rule: %w", err)
		}
	}
	for _, layer := range []struct {
		kind   string
		order  []string
		values map[string]Config
	}{{"proxy", sub.ProxyProviderOrder, sub.ProxyProviders}, {"rule", sub.RuleProviderOrder, sub.RuleProviders}} {
		for _, name := range layer.order {
			spec, err := CanonicalJSON(layer.values[name])
			if err != nil {
				return rejected(fmt.Errorf("encode source provider: %w", err))
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO providers(profile_id,kind,name,spec_json,source)
                VALUES(?,?,?,?,'subscription')`, profileID, layer.kind, name, spec); err != nil {
				return fmt.Errorf("insert source provider: %w", err)
			}
		}
	}
	return nil
}

// reviewAfterRefresh tells whether a matched node needs the user's review:
// it has a patch and its upstream spec changed beyond a rename, or it was
// flagged before and not confirmed yet. Specs are compared as values, as
// stored rows need not be canonical.
func reviewAfterRefresh(ctx context.Context, tx *sql.Tx, id int64, incoming *string) (bool, error) {
	var patched, flagged bool
	var stored *string
	err := tx.QueryRowContext(ctx, `SELECT user_patch IS NOT NULL,needs_review,mihomo_spec FROM nodes WHERE id=?`, id).Scan(&patched, &flagged, &stored)
	if err != nil || !patched {
		return false, err
	}
	same, err := sameUpstream(stored, incoming)
	return flagged || !same, err
}

func sameUpstream(a, b *string) (bool, error) {
	if a == nil || b == nil {
		return a == b, nil
	}
	var canonical [2]string
	for i, raw := range []string{*a, *b} {
		cfg, err := decodeConfig(raw)
		if err != nil {
			return false, fmt.Errorf("decode upstream spec: %w", err)
		}
		delete(cfg, "name")
		if canonical[i], err = CanonicalJSON(cfg); err != nil {
			return false, err
		}
	}
	return canonical[0] == canonical[1], nil
}
