package catalog

import (
	"context"
	"database/sql"
	"fmt"
)

// Profiles returns source identifiers and display metadata in catalog order.
func (s *Store) Profiles(ctx context.Context) ([]Profile, error) {
	profiles := []Profile{}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,kind,name FROM profiles ORDER BY sort_order,id")
		if err != nil {
			return fmt.Errorf("list catalog profiles: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var p Profile
			if err := rows.Scan(&p.ID, &p.Kind, &p.Name); err != nil {
				return fmt.Errorf("scan catalog profile: %w", err)
			}
			profiles = append(profiles, p)
		}
		return rows.Err()
	})
	return profiles, err
}
