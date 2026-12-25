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

	// Privileged capture modes for Windows mimox-svc.
	PrivilegedOff     = "off"
	PrivilegedTun     = "tun"
	PrivilegedTunOnly = "tun_only"
	PrivilegedProxify = "proxify"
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
	Core ResourceFact `json:"core"`
	// Capture is how traffic reaches the engine: the system proxy, the Android
	// VPN or the router's gateway. Clients and routers know it as systemProxy.
	Capture    ResourceFact  `json:"systemProxy"`
	Privileged *ResourceFact `json:"privileged,omitempty"`
}

// PrivilegedCapabilities reports whether a privileged capture service
// (such as Windows mimox-svc) is installed, compatible and has NDIS available.
type PrivilegedCapabilities struct {
	ServiceAvailable   bool   `json:"serviceAvailable"`
	ServiceVersion     string `json:"serviceVersion,omitempty"`
	TunSupported       bool   `json:"tunSupported"`
	ProxifierSupported bool   `json:"proxifierSupported"`
	NdisAvailable      bool   `json:"ndisAvailable"`
	Reason             string `json:"reason,omitempty"`
}

type Capabilities struct {
	CaptureSupported bool                    `json:"systemProxySupported"`
	Privileged       *PrivilegedCapabilities `json:"privileged,omitempty"`
}

// PrivilegedRule is one structured per-program rule for TUN / process proxy.
type PrivilegedRule struct {
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	// Action is core (the engine's own rules), group, direct or reject.
	Action   string `json:"action"`
	Children bool   `json:"children,omitempty"`
	// ProfileID and Group name the policy group of the action group. A
	// group of the same name in another profile is not the one chosen.
	ProfileID int64  `json:"profileId,omitempty"`
	Group     string `json:"group,omitempty"`
}

// PrivilegedChoice is what a client asks for: the mode, and nothing of how
// it is carried out.
type PrivilegedChoice struct {
	Mode string `json:"mode"`
}

// PrivilegedPlanner turns a capture mode into the full intent, from the
// saved settings and process rules.
type PrivilegedPlanner func(ctx context.Context, mode string) (PrivilegedIntent, error)

// PrivilegedIntent is a privileged capture as it is applied and, on a
// rollback, restored.
type PrivilegedIntent struct {
	Mode  string           `json:"mode"`
	Stack string           `json:"stack,omitempty"`
	MTU   int              `json:"mtu,omitempty"`
	IPv6  bool             `json:"ipv6,omitempty"`
	Rules []PrivilegedRule `json:"rules,omitempty"`
	// SkipLAN leaves the local network out of a process proxy.
	SkipLAN bool `json:"skipLan,omitempty"`
}

type CaptureAdapter interface {
	Capabilities() Capabilities
	Observe(context.Context, *Deployment, bool) (ResourceFact, error)
	Apply(context.Context, Deployment) (ResourceFact, error)
	Release(context.Context) (ResourceFact, error)
	Repair(context.Context, string) (ResourceFact, error)
}

// PrivilegedAdapter drives an optional privileged capture helper (Windows
// mimox-svc) separately from user-scoped system proxy capture.
type PrivilegedAdapter interface {
	Capabilities(context.Context) PrivilegedCapabilities
	Observe(context.Context, *Deployment, *PrivilegedIntent) (ResourceFact, error)
	Apply(context.Context, Deployment, PrivilegedIntent) (ResourceFact, error)
	Release(context.Context) (ResourceFact, error)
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

func cloneResourceFactPtr(f *ResourceFact) *ResourceFact {
	if f == nil {
		return nil
	}
	c := cloneResourceFact(*f)
	return &c
}

func cloneResources(r Resources) Resources {
	return Resources{
		Core:       cloneResourceFact(r.Core),
		Capture:    cloneResourceFact(r.Capture),
		Privileged: cloneResourceFactPtr(r.Privileged),
	}
}

func cloneCapabilities(c Capabilities) Capabilities {
	if c.Privileged != nil {
		p := *c.Privileged
		c.Privileged = &p
	}
	return c
}

func clonePrivilegedIntent(p *PrivilegedIntent) *PrivilegedIntent {
	if p == nil {
		return nil
	}
	copy := *p
	if len(p.Rules) > 0 {
		copy.Rules = append([]PrivilegedRule(nil), p.Rules...)
	}
	return &copy
}
