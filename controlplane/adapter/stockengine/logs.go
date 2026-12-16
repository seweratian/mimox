package stockengine

import (
	"context"
	"github.com/seweratian/mimox/controlplane/adapter/shared"

	"github.com/seweratian/mimox/controlplane/session"
)

func (a *Adapter) StreamLogs(ctx context.Context, id string, emit func(string, string)) error {
	r, err := a.runtimeRun(id)
	if err != nil {
		return err
	}
	err = shared.TCPController(r.deploy).StreamLogs(ctx, emit)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}
