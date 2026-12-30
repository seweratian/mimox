//go:build mimox_openwrt

package stockengine

import (
	"context"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

func init() {
	extraOwnedPorts = func(d session.Deployment) (ports []int) {
		p := shared.DecodePolicy(d)
		if p.Flow {
			nodes, _ := p.FlowNodes()
			for i := range nodes {
				ports = append(ports, shared.FlowBase+i)
			}
		}
		for _, p := range append([]shared.UDPPolicy{p}, p.Additional...) {
			for _, e := range p.Endpoints {
				ports = append(ports, e.Port)
			}
		}
		return
	}
}

func (o *Options) EnableUDP(status func(string) any, policy func(context.Context, int64) (shared.UDPPolicy, error)) {
	o.probeStatus = status
	o.render = func(ctx context.Context, c session.Candidate, g *shared.Gateway, priv bool) (*shared.Rendered, error) {
		p, err := policy(ctx, c.ProfileID)
		if err != nil {
			return nil, err
		}
		if p.Group == "" {
			return shared.Render(ctx, c, g, priv)
		}
		return shared.RenderProbes(ctx, c, g, priv, p)
	}
}

func (a *Adapter) UDPDeployment() (string, shared.UDPPolicy) {
	r := a.active()
	if r == nil {
		return "", shared.UDPPolicy{}
	}
	return r.deploy.ID, shared.DecodePolicy(r.deploy)
}

func (a *Adapter) UDPHealth() any {
	if a.options.probeStatus == nil {
		return nil
	}
	id, _ := a.UDPDeployment()
	return a.options.probeStatus(id)
}
