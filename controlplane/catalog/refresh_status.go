package catalog

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ScheduledRefresh ties a scheduler scan to one catalog epoch and source
// sequence. A later manual admission invalidates the scan.
type ScheduledRefresh struct {
	Epoch       int64
	DueAt       time.Time
	previousSeq int64
}

// DueSubscription is a source and the snapshot it was found due in.
type DueSubscription struct {
	ProfileID int64
	Schedule  ScheduledRefresh
}

// RefreshStatus exposes bounded admission and success metadata for a source.
type RefreshStatus struct {
	LastAttemptAt     *time.Time
	LastUpdatedAt     *time.Time
	LastError         string
	PendingDeployment string
}

const dueBase = `FROM profiles AS p
	LEFT JOIN mimox_refresh_status AS st ON st.profile_id=p.id
	LEFT JOIN mimox_source_refresh AS seq ON seq.profile_id=p.id`

const dueCondition = `p.kind='subscription' AND p.url IS NOT NULL
	AND p.auto_update=1 AND COALESCE(p.update_interval_min,1440)>0
	AND ( (p.last_updated_at IS NULL AND st.last_attempt_at IS NULL)
		OR COALESCE(p.update_interval_min,1440) <= (? - MAX(COALESCE(p.last_updated_at,0),COALESCE(st.last_attempt_at,0))) / 60000 )`

// DueSubscriptions lists the oldest due automatic sources in one read
// snapshot. Admission rechecks the snapshot and due condition before fetching.
func (s *Store) DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]DueSubscription, error) {
	if limit <= 0 {
		return []DueSubscription{}, nil
	}
	out := make([]DueSubscription, 0, min(limit, 64))
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var epoch int64
		if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&epoch); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.id,COALESCE(seq.refresh_seq,0) `+dueBase+` WHERE `+dueCondition+
			` ORDER BY MAX(COALESCE(p.last_updated_at,0),COALESCE(st.last_attempt_at,0)),p.id LIMIT ?`, now.UnixMilli(), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			due := DueSubscription{Schedule: ScheduledRefresh{Epoch: epoch, DueAt: now}}
			if err := rows.Scan(&due.ProfileID, &due.Schedule.previousSeq); err != nil {
				return err
			}
			out = append(out, due)
		}
		return rows.Err()
	})
	return out, err
}

func checkDue(ctx context.Context, tx *sql.Tx, id int64, epoch int64, schedule ScheduledRefresh) error {
	if schedule.Epoch != epoch {
		return ErrStaleEpoch
	}
	var seq int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(seq.refresh_seq,0) `+dueBase+
		` WHERE p.id=? AND `+dueCondition, id, schedule.DueAt.UnixMilli()).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRefreshNotDue
	}
	if err != nil {
		return err
	}
	if seq != schedule.previousSeq {
		return ErrRefreshNotDue
	}
	return nil
}

// HasPendingRefresh covers all source profiles used by this deployment.
func (s *Store) HasPendingRefresh(ctx context.Context, deployment string) (bool, error) {
	var pending bool
	err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mimox_refresh_status WHERE pending_deployment=?)", deployment).Scan(&pending)
	})
	return pending, err
}

// SubscriptionRefreshStatus reads fields that can be safely projected to
// presentation clients. A pending marker is relevant only while its
// deployment still matches the currently active confirmed deployment.
func (s *Store) SubscriptionRefreshStatus(ctx context.Context, id int64) (RefreshStatus, error) {
	var status RefreshStatus
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		status, err = readRefreshStatus(ctx, tx, id)
		return err
	})
	return status, err
}

func readRefreshStatus(ctx context.Context, tx *sql.Tx, id int64) (RefreshStatus, error) {
	var status RefreshStatus
	var attempt, updated sql.NullInt64
	var message sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT st.last_attempt_at,p.last_updated_at,p.last_error,COALESCE(st.pending_deployment,'')
		FROM profiles AS p LEFT JOIN mimox_refresh_status AS st ON st.profile_id=p.id WHERE p.id=?`, id).
		Scan(&attempt, &updated, &message, &status.PendingDeployment)
	if err != nil {
		return status, err
	}
	if attempt.Valid {
		value := time.UnixMilli(attempt.Int64)
		status.LastAttemptAt = &value
	}
	if updated.Valid {
		value := time.UnixMilli(updated.Int64)
		status.LastUpdatedAt = &value
	}
	status.LastError = refreshErrorCode(message.String)
	return status, nil
}

// refreshErrorCode is the stored refresh error as a public code.
func refreshErrorCode(message string) string {
	switch message {
	case "", "ProxyUnavailable", "ProxyChanged", "FetchFailed", "SourceRejected":
		return message
	default:
		// Old Dart versions stored free-form errors in this column.
		return "RefreshFailed"
	}
}
