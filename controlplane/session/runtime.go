package session

import "errors"

// ErrDeploymentChanged indicates a runtime query crossed a deployment change.
var ErrDeploymentChanged = errors.New("the live deployment changed")

// ErrProxyNotFound indicates that the named proxy is absent from this deployment.
var ErrProxyNotFound = errors.New("proxy is not present in the live deployment")

// ProxyGroup is the live selection and member list returned by an engine.
type ProxyGroup struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Current string   `json:"current"`
	Options []string `json:"options"`
	Fixed   string   `json:"fixed,omitempty"`
}

// ActiveDeployment returns the last confirmed active view without disk or
// adapter I/O. It is safe to sample inside a catalog transaction.
func (c *Coordinator) ActiveDeployment() *DeploymentView {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.state.Active == nil || c.journalFault != nil || c.state.Status != Active && !(c.state.Status == Degraded && c.state.Resources.Core.Observed == ResourceOn) {
		return nil
	}
	return view(c.state.Active)
}

// HasActiveDeployment reports whether a runtime query still belongs to the
// generation that admitted it, even if a failed switch restored the same ID.
func (c *Coordinator) HasActiveDeployment(id string, generation Counter) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return (c.state.Status == Active || c.state.Status == Degraded && c.state.Resources.Core.Observed == ResourceOn) && c.journalFault == nil && c.state.Generation == generation &&
		c.state.Active != nil && c.state.Active.ID == id
}
