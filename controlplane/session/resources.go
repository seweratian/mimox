package session

import "context"

const (
	ResourceOff         = "off"
	ResourceStarting    = "starting"
	ResourceOn          = "on"
	ResourceStopping    = "stopping"
	ResourceUnavailable = "unavailable"
	ResourceUnknown     = "unknown"

	OwnerNone     = "none"
	OwnerMimoX    = "mimox"
	OwnerExternal = "external"
	OwnerMixed    = "mixed"
	OwnerUnknown  = "unknown"
)

type ResourceReason struct {
	Code    string   `json:"code"`
	Stage   string   `json:"stage"`
	Message string   `json:"message"`
	Fields  []string `json:"fields,omitempty"`
}

type ResourceFact struct {
	Requested bool            `json:"requested"`
	Observed  string          `json:"observed"`
	Owner     string          `json:"owner"`
	Target    string          `json:"target,omitempty"`
	Reason    *ResourceReason `json:"reason,omitempty"`
}

type Resources struct {
	Core        ResourceFact `json:"core"`
	SystemProxy ResourceFact `json:"systemProxy"`
}

type Capabilities struct {
	SystemProxySupported bool `json:"systemProxySupported"`
}

type CaptureAdapter interface {
	Capabilities() Capabilities
	Observe(context.Context, *Deployment, bool) (ResourceFact, error)
	Apply(context.Context, Deployment) (ResourceFact, error)
	Release(context.Context) (ResourceFact, error)
	Repair(context.Context, string) (ResourceFact, error)
}

func unavailableFact(requested bool) ResourceFact {
	return ResourceFact{Requested: requested, Observed: ResourceUnavailable, Owner: OwnerNone,
		Reason: &ResourceReason{Code: "Unsupported", Stage: "systemProxy", Message: "system proxy capture is unavailable on this platform"}}
}

func resourceReleased(f ResourceFact) bool {
	return f.Owner == OwnerNone || f.Owner == OwnerExternal ||
		f.Observed == ResourceUnavailable && f.Owner == OwnerNone
}

func cloneResourceFact(f ResourceFact) ResourceFact {
	if f.Reason != nil {
		reason := *f.Reason
		reason.Fields = append([]string(nil), f.Reason.Fields...)
		f.Reason = &reason
	}
	return f
}

func cloneResources(r Resources) Resources {
	return Resources{Core: cloneResourceFact(r.Core), SystemProxy: cloneResourceFact(r.SystemProxy)}
}
