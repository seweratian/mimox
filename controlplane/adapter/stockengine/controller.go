package stockengine

import (
	"context"
	"fmt"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

func observeMihomo(ctx context.Context, deploy session.Deployment) (map[string]session.ObservedGroup, error) {
	c := shared.TCPController(deploy)
	if _, err := c.Version(ctx); err != nil {
		return nil, fmt.Errorf("probe authenticated mihomo version: %w", err)
	}
	if err := c.VerifyInbounds(ctx, deploy); err != nil {
		return nil, err
	}
	return c.Groups(ctx)
}
