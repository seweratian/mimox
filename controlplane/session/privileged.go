package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

const privilegedStage = "privileged"

func validatePrivilegedChoice(p *PrivilegedChoice) error {
	if p == nil {
		return nil
	}
	switch p.Mode {
	case PrivilegedOff, PrivilegedTun, PrivilegedTunOnly, PrivilegedProxify:
		return nil
	default:
		return reject("InvalidRequest", fmt.Sprintf("unsupported privileged mode %q", p.Mode))
	}
}

func privilegedWanted(p *PrivilegedIntent) bool {
	return p != nil && p.Mode != "" && p.Mode != PrivilegedOff
}

// planDeployPrivileged is the capture a deployment gets: the mode asked for,
// or else the one running, with the settings and rules as they are now.
func (c *Coordinator) planDeployPrivileged(op *operation) (*PrivilegedIntent, error) {
	if choice := op.request.Payload.Privileged; choice != nil {
		return c.planPrivileged(op.ctx, choice.Mode)
	}
	if running := c.readState().PrivilegedIntent; op.before != nil && privilegedWanted(running) {
		return c.planPrivileged(op.ctx, running.Mode)
	}
	return nil, nil
}

// planPrivileged returns nil for no capture.
func (c *Coordinator) planPrivileged(ctx context.Context, mode string) (*PrivilegedIntent, error) {
	if mode == PrivilegedOff {
		return nil, nil
	}
	if c.privileged == nil {
		return &PrivilegedIntent{Mode: mode}, nil // applying it reports Unsupported
	}
	intent, err := c.privilegedPlanner(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &intent, nil
}

// forcedGroups lists those of groups that intent forces programs through.
func forcedGroups(intent *PrivilegedIntent, profileID int64, groups []string) []string {
	if intent == nil {
		return nil
	}
	var out []string
	for _, r := range intent.Rules {
		if r.Action == "group" && r.ProfileID == profileID && slices.Contains(groups, r.Group) && !slices.Contains(out, r.Group) {
			out = append(out, r.Group)
		}
	}
	return out
}

// GroupPort is the listener for the policy group of r, or 0 when d has none:
// another profile runs, or the group is gone. The programs of r then have no
// way out; they are never sent another way.
func (d *Deployment) GroupPort(r PrivilegedRule) int {
	if r.ProfileID != d.ProfileID {
		return 0
	}
	return d.GroupPorts[r.Group]
}

func blockedPrograms(intent *PrivilegedIntent, d *Deployment) []string {
	if intent == nil || d == nil {
		return nil
	}
	var out []string
	for _, r := range intent.Rules {
		if r.Action == "group" && d.GroupPort(r) == 0 {
			out = append(out, r.Pattern)
		}
	}
	return out
}

func privilegedActive(f ResourceFact, intent *PrivilegedIntent, deployment *Deployment) bool {
	if deployment == nil || !privilegedWanted(intent) || f.Observed != ResourceOn || f.Owner != OwnerMimoX || f.Reason != nil {
		return false
	}
	return f.Target == intent.Mode+":"+deployment.ID
}

func (c *Coordinator) privilegedSettled(f *ResourceFact, err error, intent *PrivilegedIntent, deployment *Deployment) bool {
	if c.privileged == nil {
		return !privilegedWanted(intent)
	}
	if err != nil || f == nil {
		return false
	}
	if privilegedWanted(intent) {
		return privilegedActive(*f, intent, deployment)
	}
	return resourceReleased(*f)
}

func privilegedInformationalReason(code string) bool {
	switch code {
	case "ServiceNotInstalled", "AccessDenied", "ProtocolMismatch", "ServiceOutdated", "DriverUnavailable", "Unsupported", "ServiceUnavailable":
		return true
	default:
		return false
	}
}

func privilegedFailure(f *ResourceFact, err error, stage string) *Fault {
	if f != nil && f.Reason != nil && f.Reason.Code != "" {
		return &Fault{Code: f.Reason.Code, Stage: f.Reason.Stage, Message: f.Reason.Message}
	}
	if err != nil {
		return makeFault("PrivilegedCaptureFailed", stage, err)
	}
	return makeFault("PrivilegedCaptureUnconfirmed", stage, errors.New("privileged capture ownership or target could not be confirmed"))
}

func (c *Coordinator) capabilities(ctx context.Context) Capabilities {
	caps := Capabilities{}
	if c.capture != nil {
		caps = c.capture.Capabilities()
	}
	if c.privileged != nil {
		p := c.privileged.Capabilities(ctx)
		caps.Privileged = &p
	}
	return caps
}

func (c *Coordinator) applyPrivileged(ctx context.Context, deployment *Deployment, intent PrivilegedIntent) (*ResourceFact, error) {
	if c.privileged == nil {
		fact := ResourceFact{
			Requested: true,
			Observed:  ResourceUnavailable,
			Owner:     OwnerNone,
			Reason:    &ResourceReason{Code: "Unsupported", Stage: privilegedStage, Message: "privileged capture is unsupported on this platform"},
		}
		return &fact, errors.New("privileged capture is unsupported")
	}
	if deployment == nil {
		fact := ResourceFact{
			Requested: true,
			Observed:  ResourceUnavailable,
			Owner:     OwnerNone,
			Reason:    &ResourceReason{Code: "NoDeployment", Stage: privilegedStage, Message: "no active deployment for privileged capture"},
		}
		return &fact, errors.New("no active deployment for privileged capture")
	}
	fact, err := c.privileged.Apply(ctx, *deployment, intent)
	fact.Requested = privilegedWanted(&intent)
	if err != nil && fact.Reason == nil {
		fact.Reason = &ResourceReason{Code: "ApplyFailed", Stage: privilegedStage, Message: err.Error()}
	}
	return &fact, err
}

func (c *Coordinator) releasePrivileged(ctx context.Context) (*ResourceFact, error) {
	if c.privileged == nil {
		return nil, nil
	}
	fact, err := c.privileged.Release(ctx)
	fact.Requested = false
	if err != nil && fact.Reason == nil {
		fact.Reason = &ResourceReason{Code: "ReleaseFailed", Stage: privilegedStage, Message: err.Error()}
	}
	return &fact, err
}

func (c *Coordinator) reconcilePrivileged(ctx context.Context, deployment *Deployment, intent *PrivilegedIntent) (*ResourceFact, error) {
	if privilegedWanted(intent) {
		return c.applyPrivileged(ctx, deployment, *intent)
	}
	return c.releasePrivileged(ctx)
}

func (c *Coordinator) setPrivileged(op *operation) outcome {
	current := c.readState()
	caps := c.capabilities(op.ctx)
	if current.Active == nil {
		res := outcome{status: Idle, resources: current.Resources, capabilities: caps}
		privFact, privErr := c.releasePrivileged(op.ctx)
		res.resources.Privileged = privFact
		if !c.privilegedSettled(privFact, privErr, nil, nil) {
			res.status = Degraded
			res.failure = privilegedFailure(privFact, privErr, "set_privileged")
		}
		return res
	}
	deployment := copyDeployment(current.Active)
	actual, err := c.confirm(op.ctx, deployment)
	if err != nil {
		return outcome{
			status:           Degraded,
			deployment:       deployment,
			failure:          makeFault("EngineUnconfirmed", privilegedStage, err),
			resources:        current.Resources,
			capabilities:     caps,
			privilegedIntent: current.PrivilegedIntent,
		}
	}
	intent, err := c.planPrivileged(op.ctx, op.request.Payload.Privileged.Mode)
	if err != nil {
		res := outcome{
			status:           Active,
			deployment:       actual,
			failure:          makeFault("PrivilegedPlanFailed", privilegedStage, err),
			resources:        current.Resources,
			capabilities:     caps,
			privilegedIntent: current.PrivilegedIntent,
		}
		if !c.proxySettled(res.resources.Capture, nil, res.resources.Capture.Requested, actual) ||
			!c.privilegedSettled(res.resources.Privileged, nil, current.PrivilegedIntent, actual) {
			res.status = Degraded
		}
		return res
	}
	for _, group := range forcedGroups(intent, actual.ProfileID, actual.GroupOrder) {
		if actual.GroupPorts[group] == 0 {
			// The engine opens its listeners only when it starts.
			op.request.Payload.ProfileID = Counter(actual.ProfileID)
			return c.deploy(op)
		}
	}
	privFact, privErr := c.reconcilePrivileged(op.ctx, actual, intent)
	res := outcome{
		status:           Active,
		deployment:       actual,
		resources:        current.Resources,
		capabilities:     c.capabilities(op.ctx),
		privilegedIntent: intent,
	}
	res.resources.Core = coreOn()
	res.resources.Privileged = privFact
	if !c.privilegedSettled(privFact, privErr, intent, actual) {
		res.failure = privilegedFailure(privFact, privErr, "set_privileged")
		if privilegedWanted(intent) && privFact != nil && resourceReleased(*privFact) {
			// The requested privileged mode never started (e.g. mimox-svc is
			// missing or NDIS driver is unavailable). Keep the command failure
			// visible in the receipt without poisoning future deploys with a
			// sticky unacquired intent.
			res.privilegedIntent = nil
			fact := *privFact
			fact.Requested = false
			res.resources.Privileged = &fact
			proxy := res.resources.Capture
			if !c.proxySettled(proxy, nil, proxy.Requested, actual) {
				res.status = Degraded
				res.recovery = captureFailure(proxy, nil, "systemProxy")
			}
		} else {
			res.status = Degraded
		}
	} else {
		proxy := res.resources.Capture
		if !c.proxySettled(proxy, nil, proxy.Requested, actual) {
			res.status = Degraded
			res.recovery = captureFailure(proxy, nil, "systemProxy")
		}
	}
	return res
}
