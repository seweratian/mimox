//go:build mimox_openwrt

package main

import (
	"context"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/adapter/udphealth"
	"github.com/seweratian/mimox/controlplane/daemon"
	"github.com/seweratian/mimox/controlplane/session"
)

func init() {
	routerTasks = func(home *daemon.Home, opt *stockengine.Options) func(context.Context, *session.Coordinator, *stockengine.Adapter) {
		monitor := new(udphealth.Monitor)
		if opt.Gateway != nil {
			monitor.Publish = opt.Gateway.FlowUpdate
		}
		opt.EnableUDP(monitor.Read, func(ctx context.Context, id int64) (shared.UDPPolicy, error) {
			return udphealth.Policy(ctx, home.Store, id)
		})
		return func(ctx context.Context, c *session.Coordinator, a *stockengine.Adapter) {
			monitor.Run(ctx, c, a.UDPDeployment)
		}
	}
}
