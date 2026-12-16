package stockengine

import (
	"github.com/seweratian/mimox/controlplane/adapter/shared"
)

// EnableGateway makes every later deployment open the gateway inbound. Call
// it once, before the coordinator uses the adapter.
func (a *Adapter) EnableGateway(g shared.Gateway) error {
	if err := g.Validate(); err != nil {
		return err
	}
	a.gateway = &g
	return nil
}
