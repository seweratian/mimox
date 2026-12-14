package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	privilegedStage    = "privileged"
	maxPrivilegedRules = 500
)

var privilegedPatternBad = regexp.MustCompile("[,\"'\\x00-\\x1f\\x7f]")

func validatePrivilegedIntent(p *PrivilegedIntent) error {
	if p == nil {
		return nil
	}
	switch p.Mode {
	case PrivilegedOff, PrivilegedTun, PrivilegedTunOnly, PrivilegedProxify:
	default:
		return reject("InvalidRequest", fmt.Sprintf("unsupported privileged mode %q", p.Mode))
	}
	switch p.Stack {
	case "", "mixed", "gvisor", "system":
	default:
		return reject("InvalidRequest", fmt.Sprintf("unsupported TUN stack %q", p.Stack))
	}
	if p.MTU != 0 && (p.MTU < 1280 || p.MTU > 9000) {
		return reject("InvalidRequest", "privileged MTU must be within 1280..9000")
	}
	if len(p.Rules) > maxPrivilegedRules {
		return reject("InvalidRequest", fmt.Sprintf("too many privileged rules (max %d)", maxPrivilegedRules))
	}
	for i, r := range p.Rules {
		switch r.Kind {
		case "name", "path", "name-wildcard", "path-wildcard":
		default:
			return reject("InvalidRequest", fmt.Sprintf("privileged rule %d has unsupported kind %q", i, r.Kind))
		}
		pat := strings.TrimSpace(r.Pattern)
		if pat == "" || len(pat) > 512 || privilegedPatternBad.MatchString(pat) {
			return reject("InvalidRequest", fmt.Sprintf("privileged rule %d has invalid pattern", i))
		}
		switch r.Action {
		case "core", "direct", "reject":
		default:
			return reject("InvalidRequest", fmt.Sprintf("privileged rule %d has unsupported action %q", i, r.Action))
		}
	}
	return nil
}

func privilegedWanted(p *PrivilegedIntent) bool {
	return p != nil && p.Mode != "" && p.Mode != PrivilegedOff
}

func normalizePrivilegedIntent(p *PrivilegedIntent) *PrivilegedIntent {
	if !privilegedWanted(p) {
		return nil
	}
	return clonePrivilegedIntent(p)
}

func privilegedIntentRequested(payload Payload, before *Deployment, current *PrivilegedIntent) *PrivilegedIntent {
	if payload.Privileged != nil {
		return normalizePrivilegedIntent(payload.Privileged)
	}
	if before != nil {
		return normalizePrivilegedIntent(current)
	}
	return nil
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
	case "ServiceNotInstalled", "AccessDenied", "ProtocolMismatch", "DriverUnavailable", "Unsupported", "ServiceUnavailable":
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
	intent := normalizePrivilegedIntent(op.request.Payload.Privileged)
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
			proxy := res.resources.SystemProxy
			if !c.proxySettled(proxy, nil, proxy.Requested, actual) {
				res.status = Degraded
				res.recovery = captureFailure(proxy, nil, "systemProxy")
			}
		} else {
			res.status = Degraded
		}
	} else {
		proxy := res.resources.SystemProxy
		if !c.proxySettled(proxy, nil, proxy.Requested, actual) {
			res.status = Degraded
			res.recovery = captureFailure(proxy, nil, "systemProxy")
		}
	}
	return res
}
