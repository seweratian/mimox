package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrLibraryProtected refuses to delete the node library.
var ErrLibraryProtected = errors.New("the node library cannot be deleted")

// EnsureLibrary returns the node library, creating it on first use. The
// library owns the user's own nodes and runs its picks; there is one per
// catalog. Its default rules are the bypass-mainland template, as in 1.0.x.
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

// ImportOwnNodes stores nodes as the user's own nodes (自建节点), owned by
// the library. A node identical to an own node already there is not
// duplicated; its ID is returned instead. With pick, the nodes also join
// the library's members; without it they only run on their own. It returns
// the library and the nodes' IDs in input order.
func (s *Store) ImportOwnNodes(ctx context.Context, nodes []SubscriptionNode, pick bool) (int64, []int64, error) {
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
				id, err = insertOwnNode(ctx, tx, lib, n, engine)
			} else if err == nil && n.needsReview {
				err = flagUnrunnable(ctx, tx, id)
			}
			if err != nil {
				return fmt.Errorf("store own node: %w", err)
			}
			if pick {
				if err := addPick(ctx, tx, id); err != nil {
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

func insertOwnNode(ctx context.Context, tx *sql.Tx, lib int64, n preparedNode, engine string) (int64, error) {
	k := n.identity
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO nodes(owner_profile,source,type,upstream_name,upstream_id,fp_full,fp_core,
        mihomo_spec,xray_outbound,source_raw,caps,engine,needs_review,sort_order)
        SELECT ?,'user',?,?,?,?,?,?,?,?,?,?,?,COALESCE(MAX(sort_order)+1,0) FROM nodes WHERE owner_profile=? RETURNING id`,
		lib, k.Type, k.Name, k.UpstreamID, k.Fingerprint.Full, k.Fingerprint.Core, n.spec, n.xray, n.raw, n.caps, engine, n.needsReview, lib).Scan(&id)
	return id, err
}

// AddOwnNode stores one node the user filled in as an own node of the
// library, with the given engine choice. Unlike an import it is always a
// new node. With pick it also joins the library's members.
func (s *Store) AddOwnNode(ctx context.Context, node SubscriptionNode, engine string, pick bool) (int64, int64, error) {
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
		if id, err = insertOwnNode(ctx, tx, lib, prepared[0], engine); err != nil {
			return fmt.Errorf("store own node: %w", err)
		}
		if pick {
			return addPick(ctx, tx, id)
		}
		return nil
	})
	return lib, id, err
}

// ErrNotOwnNode refuses to delete a node the user did not make.
var ErrNotOwnNode = errors.New("only own nodes can be deleted")

// DeleteOwnNode deletes an own node and, in the same transaction, every
// reference to it: solo-node choices, library picks, selections, group
// additions and borrow-pick members.
func (s *Store) DeleteOwnNode(ctx context.Context, id int64) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		var source string
		if err := tx.QueryRowContext(ctx, `SELECT source FROM nodes WHERE id=?`, id).Scan(&source); err != nil {
			return err
		}
		if source != "user" {
			return ErrNotOwnNode
		}
		if _, err := tx.ExecContext(ctx, `UPDATE profiles SET solo_node=NULL WHERE solo_node=?`, id); err != nil {
			return fmt.Errorf("clear solo node: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM library_picks WHERE node_id=?`, id); err != nil {
			return fmt.Errorf("delete library pick: %w", err)
		}
		for _, table := range []string{"selections", "group_additions"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+`
                WHERE CASE WHEN json_valid(member) THEN json_extract(member,'$.node') END = ?`, id); err != nil {
				return fmt.Errorf("delete node references: %w", err)
			}
		}
		// Borrow picks keep the rest of their members, in order.
		if _, err := tx.ExecContext(ctx, `UPDATE borrow_group_map SET member_ids_json=(
                SELECT json_group_array(j.value) FROM json_each(member_ids_json) j WHERE j.value IS NOT ?)
            WHERE json_valid(member_ids_json) AND EXISTS(
                SELECT 1 FROM json_each(member_ids_json) j WHERE j.type='integer' AND j.value=?)`, id, id); err != nil {
			return fmt.Errorf("delete borrow references: %w", err)
		}
		return changeRow(ctx, tx, `DELETE FROM nodes WHERE id=?`, id)
	})
}
