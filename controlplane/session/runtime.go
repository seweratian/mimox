package session

import (
	"errors"
	"slices"
	"strings"
)

// ErrDeploymentChanged indicates a runtime query crossed a deployment change.
var ErrDeploymentChanged = errors.New("the live deployment changed")

// ErrProxyNotFound indicates that the named proxy is absent from this deployment.
var ErrProxyNotFound = errors.New("proxy is not present in the live deployment")

// ErrConnectionNotFound indicates that the connection ID is no longer active.
var ErrConnectionNotFound = errors.New("connection is not present in the live deployment")

// ProxyGroup is the live selection and member list returned by an engine.
type ProxyGroup struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Current string   `json:"current"`
	Options []string `json:"options"`
	Fixed   string   `json:"fixed,omitempty"`
}

// OrderProxyGroups orders live proxy groups by the deployment's declared YAML
// GroupOrder first, followed by any extra runtime-only groups (such as
// Mihomo's synthetic GLOBAL) in deterministic alphabetical order.
func OrderProxyGroups(groups []ProxyGroup, order []string) []ProxyGroup {
	if len(groups) <= 1 {
		return groups
	}
	rank := make(map[string]int, len(order))
	for i, name := range order {
		if _, exists := rank[name]; !exists {
			rank[name] = i
		}
	}
	out := slices.Clone(groups)
	slices.SortFunc(out, func(a, b ProxyGroup) int {
		ra, oka := rank[a.Name]
		rb, okb := rank[b.Name]
		switch {
		case oka && okb:
			if ra < rb {
				return -1
			}
			if ra > rb {
				return 1
			}
			return 0
		case oka:
			return -1
		case okb:
			return 1
		default:
			return strings.Compare(a.Name, b.Name)
		}
	})
	return out
}

// ConnectionInfo describes one active proxied connection reported by an engine.
type ConnectionInfo struct {
	ID              string   `json:"id"`
	Network         string   `json:"network"`
	Type            string   `json:"type"`
	Host            string   `json:"host"`
	DestinationIP   string   `json:"destinationIP"`
	DestinationPort string   `json:"destinationPort"`
	SourceIP        string   `json:"sourceIP"`
	SourcePort      string   `json:"sourcePort"`
	ProcessPath     string   `json:"processPath"`
	Chains          []string `json:"chains"`
	Rule            string   `json:"rule"`
	RulePayload     string   `json:"rulePayload"`
	Upload          Counter  `json:"upload"`
	Download        Counter  `json:"download"`
	Start           string   `json:"start"`
}

// ConnectionsSnapshot is a point-in-time list of active connections and byte totals.
type ConnectionsSnapshot struct {
	DeploymentID  string           `json:"deploymentId"`
	UploadTotal   Counter          `json:"uploadTotal"`
	DownloadTotal Counter          `json:"downloadTotal"`
	Connections   []ConnectionInfo `json:"connections"`
}

// TrafficSnapshot is a single throughput sample in bytes per second.
type TrafficSnapshot struct {
	DeploymentID string  `json:"deploymentId"`
	Up           Counter `json:"up"`
	Down         Counter `json:"down"`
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

// ClearSelection drops a group's expected selection from the active deployment
// after an in-place unpin so subsequent confirmation checks do not treat the
// restored automatic selection as drift.
func (c *Coordinator) ClearSelection(id, group string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Active != nil && c.state.Active.ID == id && c.state.Active.Selections != nil {
		delete(c.state.Active.Selections, group)
	}
}
