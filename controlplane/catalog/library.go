package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrLibraryProtected refuses to delete the node library.
var ErrLibraryProtected = errors.New("the node library cannot be deleted")

// IsRuleTemplate reports whether a rule source names a built-in template,
// which policy.Template expands.
func IsRuleTemplate(source string) bool {
	switch source {
	case "template:bypass_cn", "template:bypass_cn_adblock", "template:gfw", "template:fine", "template:global":
		return true
	}
	return false
}

// EnsureLibrary returns the node library, creating it on first use. The
// library owns the user's own nodes and runs its picks; there is one per
// catalog. Its default rules are the bypass-mainland template.
func (s *Store) EnsureLibrary(ctx context.Context) (int64, error) {
	var id int64
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = ensureLibrary(ctx, tx)
		return err
	})
	return id, err
}

func ensureLibrary(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM profiles WHERE kind='library' ORDER BY id LIMIT 1`).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO profiles(kind,name,rule_source,sort_order)
        VALUES('library','节点库','template:bypass_cn',-1) RETURNING id`).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create node library: %w", err)
	}
	return id, nil
}

// AddLibraryPick appends an existing node to the library, making the
// library on the first pick. A node already there keeps its place.
func (s *Store) AddLibraryPick(ctx context.Context, nodeID int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)`, nodeID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("library pick node: %w", sql.ErrNoRows)
		}
		// The first pick makes the library, as an own-node import does.
		if _, err := ensureLibrary(ctx, tx); err != nil {
			return err
		}
		return addPick(ctx, tx, nodeID)
	})
}

func addPick(ctx context.Context, tx *sql.Tx, nodeID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO library_picks(node_id,sort_order)
        SELECT ?,COALESCE(MAX(sort_order)+1,0) FROM library_picks`, nodeID)
	if err != nil {
		return fmt.Errorf("add library pick: %w", err)
	}
	return nil
}

// RemoveLibraryPick takes a node out of the library. An own node is kept,
// and still runs on its own.
func (s *Store) RemoveLibraryPick(ctx context.Context, nodeID int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		return changeRow(ctx, tx, `DELETE FROM library_picks WHERE node_id=?`, nodeID)
	})
}

// ReorderLibraryPicks sets the library's order. nodeIDs must name every
// current member exactly once, so a reorder never adds or drops one.
func (s *Store) ReorderLibraryPicks(ctx context.Context, nodeIDs []int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		current := map[int64]bool{}
		if err := each(ctx, tx, "library picks", `SELECT node_id FROM library_picks`, nil, func(r *sql.Rows) error {
			var id int64
			if err := r.Scan(&id); err != nil {
				return err
			}
			current[id] = true
			return nil
		}); err != nil {
			return err
		}
		if len(nodeIDs) != len(current) {
			return fmt.Errorf("%w: order must list every library node once", ErrInvalidEdit)
		}
		for i, id := range nodeIDs {
			if !current[id] {
				return fmt.Errorf("%w: order must list every library node once", ErrInvalidEdit)
			}
			delete(current, id)
			if err := changeRow(ctx, tx, `UPDATE library_picks SET sort_order=? WHERE node_id=?`, i, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ImportTarget is where imported nodes go besides the user's own nodes:
// with Pick the library's members, and the end of each of Profile's Groups.
type ImportTarget struct {
	Pick    bool
	Profile int64
	Groups  []string
}

// ImportOwnNodes stores nodes as the user's own nodes (自建节点), owned by
// the library, and puts them where target says, all or nothing. A node
// already there is not duplicated: it takes the settings its identity
// leaves out, such as a new certificate pin, and its ID is returned. It
// returns the library and the nodes' IDs in input order.
func (s *Store) ImportOwnNodes(ctx context.Context, nodes []SubscriptionNode, target ImportTarget) (int64, []int64, error) {
	prepared, err := prepareNodes(nodes)
	if err != nil {
		return 0, nil, err
	}
	var lib int64
	ids := make([]int64, 0, len(prepared))
	err = s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		lib, err = ensureLibrary(ctx, tx)
		if err != nil {
			return err
		}
		for _, n := range prepared {
			k := n.identity
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE owner_profile=? AND fp_full=? ORDER BY id LIMIT 1`,
				lib, k.Fingerprint.Full).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				engine := "auto"
				if n.spec == nil {
					engine = "auto:xray"
				}
				id, err = insertOwnNode(ctx, tx, lib, n, nil, engine)
			} else if err == nil {
				err = renewOwnNode(ctx, tx, id, n)
			}
			if err != nil {
				return fmt.Errorf("store own node: %w", err)
			}
			if target.Pick {
				if err := addPick(ctx, tx, id); err != nil {
					return err
				}
			}
			for _, group := range target.Groups {
				_, err := addGroupAddition(ctx, tx, target.Profile, group, Member{Node: &id}, "tail")
				if err != nil && !errors.Is(err, ErrDuplicateAddition) {
					return err
				}
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return lib, ids, nil
}

// OwnDuplicates reports, for each of nodes in order, the name of the own
// or earlier node that ImportOwnNodes would keep in its place, or nil when
// the node is new.
func (s *Store) OwnDuplicates(ctx context.Context, nodes []SubscriptionNode) ([]*string, error) {
	prepared, err := prepareNodes(nodes)
	if err != nil {
		return nil, err
	}
	out := make([]*string, len(prepared))
	err = s.Read(ctx, func(tx *sql.Tx) error {
		names := map[string]string{}
		for i, n := range prepared {
			full := n.identity.Fingerprint.Full
			name, seen := names[full]
			if !seen {
				err := tx.QueryRowContext(ctx, `SELECT COALESCE(n.remark,n.upstream_name) FROM nodes n
          JOIN profiles p ON p.id=n.owner_profile WHERE p.kind='library' AND n.fp_full=? ORDER BY n.id LIMIT 1`, full).Scan(&name)
				if errors.Is(err, sql.ErrNoRows) {
					names[full] = n.identity.Name
					continue
				}
				if err != nil {
					return fmt.Errorf("find own node: %w", err)
				}
				names[full] = name
			}
			out[i] = &name
		}
		return nil
	})
	return out, err
}

// renewOwnNode gives an own node the settings of the same node imported once
// more, as a subscription's refresh does. Its name and the user's edits stay.
func renewOwnNode(ctx context.Context, tx *sql.Tx, id int64, n preparedNode) error {
	spec := n.spec
	if n.native != nil {
		var name string
		err := tx.QueryRowContext(ctx, `SELECT upstream_name FROM nodes WHERE id=?`, id).Scan(&name)
		if err != nil {
			return err
		}
		if spec, err = optionalConfig(MergePatch(n.native, Config{"name": name})); err != nil {
			return err
		}
	}
	review, err := reviewAfterRefresh(ctx, tx, id, spec)
	if err != nil {
		return err
	}
	if err := changeRow(ctx, tx, `UPDATE nodes SET mihomo_spec=?,xray_outbound=?,needs_review=? WHERE id=?`, spec, n.xray, review, id); err != nil {
		return err
	}
	if n.needsReview {
		return flagUnrunnable(ctx, tx, id)
	}
	return nil
}

// flagUnrunnable flags an own node for review again when it is imported
// once more without credentials and its spec with the user's patch still
// has none: a row stored before the flag existed may lack it. A node the
// user's patch already completed is left as it is.
func flagUnrunnable(ctx context.Context, tx *sql.Tx, id int64) error {
	var spec, patch *string
	if err := tx.QueryRowContext(ctx, `SELECT mihomo_spec,user_patch FROM nodes WHERE id=?`, id).Scan(&spec, &patch); err != nil {
		return err
	}
	effective := Config{}
	for _, raw := range []*string{spec, patch} {
		if raw == nil {
			continue
		}
		cfg, err := decodeConfig(*raw)
		if err != nil {
			return fmt.Errorf("decode node %d: %w", id, err)
		}
		effective = MergePatch(effective, cfg)
	}
	if OpenVPNHasAuth(effective) {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE nodes SET needs_review=1 WHERE id=?`, id)
	return err
}

// insertOwnNode stores n as an own node with the user patch given, which
// gets the default chain DNS setting when n is a chain.
func insertOwnNode(ctx context.Context, tx *sql.Tx, lib int64, n preparedNode, patch Config, engine string) (int64, error) {
	k := n.identity
	if n.native != nil {
		patch = withChainDNSDefault("user", n.native, patch)
	}
	stored, err := optionalConfig(patch)
	if err != nil {
		return 0, fmt.Errorf("encode node patch: %w", err)
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO nodes(owner_profile,source,type,upstream_name,upstream_id,fp_full,fp_core,
        mihomo_spec,xray_outbound,user_patch,engine,needs_review,sort_order)
        SELECT ?,'user',?,?,?,?,?,?,?,?,?,?,COALESCE(MAX(sort_order)+1,0) FROM nodes WHERE owner_profile=? RETURNING id`,
		lib, k.Type, k.Name, k.UpstreamID, k.Fingerprint.Full, k.Fingerprint.Core, n.spec, n.xray, stored, engine, n.needsReview, lib).Scan(&id)
	return id, err
}

// AddOwnNode stores one node the user filled in as an own node of the
// library, with the given user patch and engine choice. Unlike an import
// it is always a new node. With pick it also joins the library's members.
func (s *Store) AddOwnNode(ctx context.Context, node SubscriptionNode, patch Config, engine string, pick bool) (int64, int64, error) {
	prepared, err := prepareNodes([]SubscriptionNode{node})
	if err != nil {
		return 0, 0, err
	}
	var lib, id int64
	err = s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if lib, err = ensureLibrary(ctx, tx); err != nil {
			return err
		}
		if id, err = insertOwnNode(ctx, tx, lib, prepared[0], patch, engine); err != nil {
			return fmt.Errorf("store own node: %w", err)
		}
		if pick {
			return addPick(ctx, tx, id)
		}
		return nil
	})
	return lib, id, err
}

// ArchiveNode keeps the identity and user data of a removed subscription
// node. The stale check and ownership transfer share the refresh transaction lock.
// The node is now the user's, so a chain it carries gets the default chain
// DNS setting, as an own chain would.
func (s *Store) ArchiveNode(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		lib, err := ensureLibrary(ctx, tx)
		if err != nil {
			return err
		}
		if err := changeRow(ctx, tx, `UPDATE nodes SET source='user', owner_profile=?, stale=0, upstream_id=NULL,
      sort_order=(SELECT COALESCE(MAX(sort_order)+1,0) FROM nodes WHERE owner_profile=?)
      WHERE id=? AND source='subscription' AND stale=1`, lib, lib, id); err != nil {
			return err
		}
		if err := storeChainDNSDefault(ctx, tx, id); err != nil {
			return err
		}
		return addPick(ctx, tx, id)
	})
}

var ErrNotOwnNode = errors.New("only own or stale nodes can be deleted")

// DeleteNodes removes own or stale nodes and their references, all or none.
func (s *Store) DeleteNodes(ctx context.Context, ids ...int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := deleteNode(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func deleteNode(ctx context.Context, tx *sql.Tx, id int64) error {
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT source='user' OR (source='subscription' AND stale=1) FROM nodes WHERE id=?`, id).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrNotOwnNode
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profiles SET solo_node=NULL WHERE solo_node=?`, id); err != nil {
		return fmt.Errorf("clear solo node: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_picks WHERE node_id=?`, id); err != nil {
		return fmt.Errorf("delete library pick: %w", err)
	}
	if err := removeNodeReferences(ctx, tx, "id", id); err != nil {
		return err
	}
	return changeRow(ctx, tx, `DELETE FROM nodes WHERE id=?`, id)
}
