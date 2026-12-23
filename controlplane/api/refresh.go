package api

import (
	"context"
	"net"
	"strconv"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// Consult the same snapshot as compilation: a library, a borrowed rule
// source and a group addition can all use a different subscription.
func (s *Server) usesSource(ctx context.Context, active *session.DeploymentView, source int64) bool {
	if active == nil {
		return false
	}
	if int64(active.ProfileID) == source {
		return true
	}
	snapshot, err := s.store.Snapshot(ctx, int64(active.ProfileID))
	if err != nil || snapshot.Lender != nil && snapshot.Lender.ID == source {
		return true
	}
	ids := map[int64]bool{}
	for _, n := range snapshot.Nodes {
		if n.OwnerProfile == source {
			ids[n.ID] = true
		}
	}
	for _, id := range snapshot.LibraryPicks {
		if ids[id] {
			return true
		}
	}
	for _, entry := range snapshot.BorrowMap {
		for _, id := range entry.NodeIDs {
			if ids[id] {
				return true
			}
		}
	}
	for _, a := range snapshot.Additions {
		if a.Member.Node != nil && ids[*a.Member.Node] {
			return true
		}
	}
	for _, v := range snapshot.Selections {
		if v.Member.Node != nil && ids[*v.Member.Node] {
			return true
		}
	}
	return false
}

// Refresh is the one refresh path used by the API and automatic scheduler.
// An explicit through-proxy preference fails closed if that deployment is
// unavailable. The callbacks sampled under SQLite locks only read memory.
func (s *Server) Refresh(ctx context.Context, id int64, scheduled *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
	// Admissions and commits take the same gate as restores: a refresh
	// cannot land between a pre-restore backup and the restore itself, and
	// a quarantined process neither records an attempt nor contacts the
	// provider. The download runs outside the gate.
	var affected string
	options := catalog.RefreshOptions{Validate: compiler.ValidateSource, RequireProxy: true, Scheduled: scheduled,
		BeforeAccept: func(ctx context.Context) (func(), error) {
			if err := s.acquire(ctx); err != nil {
				return nil, err
			}
			return s.release, nil
		},
		BeforeCommit: func(ctx context.Context) (func(), error) {
			if err := s.acquire(ctx); err != nil {
				return nil, err
			}
			if s.coordinator != nil {
				if active := s.coordinator.ActiveDeployment(); s.usesSource(ctx, active, id) {
					affected = active.ID
				}
			}
			return s.release, nil
		}}
	if s.coordinator != nil {
		var verified *session.DeploymentView
		var generation session.Counter
		if s.coordinator.ActiveDeployment() != nil {
			snap, err := s.coordinator.Inspect(ctx)
			if ctx.Err() != nil {
				return catalog.RefreshReport{}, ctx.Err()
			}
			if err == nil && snap.Status == session.Active && snap.Operation == nil {
				verified, generation = snap.Active, snap.Generation
			}
		}
		options.CurrentProxy = func() string {
			active := s.coordinator.ActiveDeployment()
			if verified == nil || active == nil || active.ID != verified.ID ||
				!s.coordinator.HasActiveDeployment(verified.ID, generation) || active.MixedPort < 1 || active.MixedPort > 65535 {
				return ""
			}
			return net.JoinHostPort("127.0.0.1", strconv.Itoa(active.MixedPort))
		}
		options.ActiveDeployment = func() string {
			if active := s.coordinator.ActiveDeployment(); active != nil && active.ID == affected {
				return active.ID
			}
			return ""
		}
	}
	return s.store.RefreshSubscription(ctx, id, nil, options)
}
