package api

import (
	"context"
	"net"
	"strconv"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// Refresh is the one refresh path used by the API and automatic scheduler.
// An explicit through-proxy preference fails closed if that deployment is
// unavailable. The callbacks sampled under SQLite locks only read memory.
func (s *Server) Refresh(ctx context.Context, id int64, scheduled *catalog.ScheduledRefresh) (catalog.RefreshReport, error) {
	// Commits take the same gate as restores and migrations, so a refresh
	// cannot land between a pre-restore backup and the restore itself; the
	// download runs outside it.
	options := catalog.RefreshOptions{Validate: compiler.ValidateSource, RequireProxy: true, Scheduled: scheduled,
		BeforeCommit: func(ctx context.Context) (func(), error) {
			if s.beforeRefreshCommit != nil {
				s.beforeRefreshCommit()
			}
			if err := s.acquire(ctx); err != nil {
				return nil, err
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
			if active := s.coordinator.ActiveDeployment(); active != nil && int64(active.ProfileID) == id {
				return active.ID
			}
			return ""
		}
	}
	return s.store.RefreshSubscription(ctx, id, nil, options)
}
