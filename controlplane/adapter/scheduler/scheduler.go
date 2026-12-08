// Package scheduler dispatches automatic refreshes through the normal source
// refresh use case. It owns no database transactions during network I/O.
package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
)

const batchLimit = 64

// Scheduler runs one bounded, serial refresh pass per tick. A slow source
// cannot accumulate refresh goroutines or block the session coordinator.
type Scheduler struct {
	store   *catalog.Store
	refresh func(context.Context, int64, *catalog.ScheduledRefresh) (catalog.RefreshReport, error)
	onError func(error)
}

// New connects the shared daemon refresh function. onError is optional and
// receives diagnostics without source content or URLs.
func New(store *catalog.Store, refresh func(context.Context, int64, *catalog.ScheduledRefresh) (catalog.RefreshReport, error), onError func(error)) *Scheduler {
	return &Scheduler{store: store, refresh: refresh, onError: onError}
}

// Run consumes a caller-owned ticker until it closes or ctx is cancelled.
// The currently active refresh uses the same context and is joined by Run.
func (s *Scheduler) Run(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case now, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			s.pass(ctx, now)
		}
	}
}

func (s *Scheduler) pass(ctx context.Context, now time.Time) {
	due, err := s.store.DueSubscriptions(ctx, now, batchLimit)
	if err != nil {
		if ctx.Err() == nil && s.onError != nil {
			s.onError(errors.New("could not list due subscriptions"))
		}
		return
	}
	for _, source := range due {
		if ctx.Err() != nil {
			return
		}
		_, err := s.refresh(ctx, source.ProfileID, &source.Schedule)
		if errors.Is(err, catalog.ErrStaleEpoch) {
			return
		}
		if err == nil || s.onError == nil || expected(err) {
			continue
		}
		s.onError(fmt.Errorf("automatic refresh failed for profile %d", source.ProfileID))
	}
}

func expected(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrNoRows) ||
		errors.Is(err, catalog.ErrRefreshNotDue) || errors.Is(err, catalog.ErrSuperseded) ||
		(errors.Is(err, catalog.ErrSourceChanged) && !errors.Is(err, catalog.ErrRefreshProxyChanged)) ||
		errors.Is(err, catalog.ErrRevisionConflict)
}
