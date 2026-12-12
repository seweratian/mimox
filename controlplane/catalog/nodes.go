package catalog

import (
	"context"
	"database/sql"
	"fmt"
)

// NodeRecord is one stored node with its flags, for the node editor. It
// carries the node's secrets: serve it to administrators only.
type NodeRecord struct {
	Node
	Caps                                     int64
	Favorite, Hidden, NeedsReview, InLibrary bool
}

func (n *Node) decodeConfigs(spec, patch, xray *string) error {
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
	return nil
}

func readNodeRecord(ctx context.Context, tx *sql.Tx, id int64) (NodeRecord, error) {
	var n NodeRecord
	var spec, patch, xray *string
	err := tx.QueryRowContext(ctx, `SELECT id,owner_profile,source,type,upstream_name,engine,remark,mihomo_spec,user_patch,
        xray_outbound,stale,sort_order,caps,favorite,hidden,needs_review,
        EXISTS(SELECT 1 FROM library_picks l WHERE l.node_id=nodes.id) FROM nodes WHERE id=?`, id).
		Scan(&n.ID, &n.OwnerProfile, &n.Source, &n.Type, &n.UpstreamName, &n.Engine, &n.Remark, &spec, &patch,
			&xray, &n.Stale, &n.SortOrder, &n.Caps, &n.Favorite, &n.Hidden, &n.NeedsReview, &n.InLibrary)
	if err != nil {
		return n, fmt.Errorf("read node: %w", err)
	}
	return n, n.decodeConfigs(spec, patch, xray)
}

// Node reads one stored node with both backend representations.
func (s *Store) Node(ctx context.Context, id int64) (NodeRecord, error) {
	var n NodeRecord
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = readNodeRecord(ctx, tx, id)
		return err
	})
	return n, err
}
