package session

import (
	"context"
	"errors"
	"fmt"
)

// CaptureTargeter is implemented by a capture adapter whose active target is
// not the deployment's loopback mixed port, such as a router gateway.
type CaptureTargeter interface {
	CaptureTarget(Deployment) string
}

// captureActive reports whether MimoX owns the capture and aims it at deployment.
func (c *Coordinator) captureActive(f ResourceFact, deployment *Deployment) bool {
	if deployment == nil || f.Observed != ResourceOn || f.Owner != OwnerMimoX || f.Reason != nil {
		return false
	}
	if targeter, ok := c.capture.(CaptureTargeter); ok {
		return f.Target == targeter.CaptureTarget(*deployment)
	}
	return f.Target == fmt.Sprintf("127.0.0.1:%d", deployment.MixedPort)
}

// proxySettled reports whether the system proxy matches what was requested:
// owned and aimed at the deployment, or no longer owned by MimoX.
func (c *Coordinator) proxySettled(f ResourceFact, err error, requested bool, deployment *Deployment) bool {
	if err != nil {
		return false
	}
	if requested {
		return c.captureActive(f, deployment)
	}
	return resourceReleased(f)
}

// proxyFailure explains why the system proxy did not settle.
func proxyFailure(f ResourceFact, err error) error {
	if err != nil {
		return err
	}
	if f.Reason != nil {
		return errors.New(f.Reason.Message)
	}
	return errors.New("system proxy ownership or target could not be confirmed")
}

func captureFailure(f ResourceFact, err error, stage string) *Fault {
	if err == nil && f.Reason != nil {
		return &Fault{Code: f.Reason.Code, Stage: f.Reason.Stage, Message: f.Reason.Message}
	}
	code := "SystemProxyFailed"
	if err == nil {
		code = "SystemProxyUnconfirmed"
	}
	return makeFault(code, stage, proxyFailure(f, err))
}

// releaseEngine stops the owned engine and proves it is gone. Recorded
// deployments whose release was never proven need an adapter that can
// identify them; nothing else is signalled.
func (c *Coordinator) releaseEngine(ctx context.Context, recorded []Deployment, stage string) (ResourceFact, error) {
	var err error
	if len(recorded) > 0 {
		if cleaner, ok := c.driver.(StartupCleaner); ok {
			err = cleaner.CleanupStartup(ctx, recorded)
		} else {
			err = errors.New("adapter cannot prove release of previous deployment")
		}
	}
	err = errors.Join(err, c.driver.Stop(ctx))
	obs, observeErr := c.driver.Observe(ctx)
	if obs.Running {
		observeErr = errors.Join(observeErr, errors.New("owned processes remain active"))
	}
	if err = errors.Join(err, observeErr); err != nil {
		return coreUnknown(stage, err), err
	}
	return coreOff(), nil
}

func (c *Coordinator) applySystemProxy(ctx context.Context, deployment *Deployment) (ResourceFact, error) {
	if c.capture == nil {
		return unavailableFact(true), errors.New("system proxy capture is unsupported")
	}
	if deployment == nil {
		return unavailableFact(true), errors.New("no active deployment to capture")
	}
	fact, err := c.capture.Apply(ctx, *deployment)
	fact.Requested = true
	if err != nil && fact.Reason == nil {
		fact.Reason = &ResourceReason{Code: "ApplyFailed", Stage: "apply", Message: "system proxy takeover did not complete"}
	}
	return fact, err
}

func (c *Coordinator) releaseSystemProxy(ctx context.Context) (ResourceFact, error) {
	if c.capture == nil {
		return unavailableFact(false), nil
	}
	fact, err := c.capture.Release(ctx)
	fact.Requested = false
	if err != nil && fact.Reason == nil {
		fact.Reason = &ResourceReason{Code: "ReleaseFailed", Stage: "release", Message: "system proxy release did not complete"}
	}
	return fact, err
}

func (c *Coordinator) reconcileSystemProxy(ctx context.Context, deployment *Deployment, requested bool) (ResourceFact, error) {
	if requested {
		return c.applySystemProxy(ctx, deployment)
	}
	return c.releaseSystemProxy(ctx)
}

func coreOn() ResourceFact {
	return ResourceFact{Requested: true, Observed: ResourceOn, Owner: OwnerMimoX}
}

func coreOff() ResourceFact {
	return ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
}

func coreUnknown(stage string, err error) ResourceFact {
	return ResourceFact{Requested: true, Observed: ResourceUnknown, Owner: OwnerUnknown,
		Reason: &ResourceReason{Code: "EngineUnconfirmed", Stage: stage, Message: Clip(SanitizeEngineMessage(err.Error()), 2048)}}
}

func systemProxyRequested(payload Payload, before *Deployment, current Resources) bool {
	if payload.SystemProxy != nil {
		return *payload.SystemProxy
	}
	return before != nil && current.SystemProxy.Requested
}

// CoupledCaptureAdapter is implemented by a capture that cannot outlive the
// engine, such as the Android VPN: releasing it stops the whole host stack,
// so it can never be turned off on its own.
type CoupledCaptureAdapter interface {
	CaptureCoupledWithEngine() bool
}

func (c *Coordinator) captureCoupled() bool {
	coupled, ok := c.capture.(CoupledCaptureAdapter)
	return ok && coupled.CaptureCoupledWithEngine()
}

// CaptureCoupled reports whether the platform capture shares one lifecycle with
// the engine (such as the Android VpnService) and cannot be toggled separately.
func (c *Coordinator) CaptureCoupled() bool {
	return c.captureCoupled()
}

// settleWithoutDeployment applies the Idle invariant: with no deployment a
// session is Idle only when MimoX provably holds nothing: the core is off,
// and the system proxy and privileged capture are released (off,
// unavailable, or someone else's). Anything still owned or unknown keeps it
// Degraded with a fault naming that resource.
func settleWithoutDeployment(res *outcome, stage string) {
	if res.deployment != nil || res.status != Idle {
		return
	}
	var held *Fault
	switch r := res.resources; {
	case r.Core.Observed != ResourceOff || r.Core.Owner != OwnerNone:
		held = &Fault{Code: "EngineUnconfirmed", Stage: stage, Message: "the engine is not proven stopped; stop the session to release it"}
		if r.Core.Reason != nil {
			held.Message = r.Core.Reason.Message
		}
	case !resourceReleased(r.SystemProxy) || r.SystemProxy.Observed == ResourceUnknown:
		held = captureFailure(r.SystemProxy, nil, stage)
	case r.Privileged != nil && (!resourceReleased(*r.Privileged) || r.Privileged.Observed == ResourceUnknown):
		held = privilegedFailure(r.Privileged, nil, stage)
	default:
		return
	}
	res.status = Degraded
	if res.failure == nil {
		res.failure = held
	} else if res.recovery == nil {
		res.recovery = held
	}
}
