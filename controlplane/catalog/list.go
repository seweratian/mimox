package catalog

import (
	"context"
	"database/sql"
	"fmt"
)

// ProfileSummary is a listed source with what its card shows: the node
// count (the library's members, for the library), the provider's usage,
// expiry and website, the last refresh and the single node the library runs.
type ProfileSummary struct {
	Profile
	NodeCount                                       int64
	InfoUpload, InfoDownload, InfoTotal, InfoExpire *int64
	WebPage                                         *string
	LastUpdatedAt                                   *int64
	LastError                                       string
}

// Profiles returns source identifiers and display metadata in catalog order.
func (s *Store) Profiles(ctx context.Context) ([]ProfileSummary, error) {
	profiles := []ProfileSummary{}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT p.id,p.kind,p.name,p.primary_group,p.solo_node,
            CASE WHEN p.kind='library' THEN (SELECT COUNT(*) FROM library_picks)
                 ELSE (SELECT COUNT(*) FROM nodes n WHERE n.owner_profile=p.id) END,
            p.info_upload,p.info_download,p.info_total,p.info_expire,p.web_page_url,p.last_updated_at,p.last_error
            FROM profiles p ORDER BY p.sort_order,p.id`)
		if err != nil {
			return fmt.Errorf("list catalog profiles: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var p ProfileSummary
			var message sql.NullString
			if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &p.PrimaryGroup, &p.SoloNode, &p.NodeCount, &p.InfoUpload, &p.InfoDownload,
				&p.InfoTotal, &p.InfoExpire, &p.WebPage, &p.LastUpdatedAt, &message); err != nil {
				return fmt.Errorf("scan catalog profile: %w", err)
			}
			p.LastError = refreshErrorCode(message.String)
			profiles = append(profiles, p)
		}
		return rows.Err()
	})
	return profiles, err
}
