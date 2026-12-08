package session

import (
	"context"
	"errors"
	"fmt"
	"reflect"
)

func captureActive(f ResourceFact, deployment *Deployment) bool {
	if deployment == nil || f.Observed != ResourceOn || f.Owner != OwnerMimoX || f.Reason != nil {
		return false
	}
	return f.Target == fmt.Sprintf("127.0.0.1:%d", deployment.MixedPort)
}

func captureFailure(f ResourceFact, err error, stage string) *Fault {
	if err != nil {
		return makeFault("SystemProxyFailed", stage, err)
	}
	if f.Reason != nil {
		return &Fault{Code: f.Reason.Code, Stage: f.Reason.Stage, Message: f.Reason.Message}
	}
	return makeFault("SystemProxyUnconfirmed", stage, errors.New("system proxy ownership or target could not be confirmed"))
}

func (c *Coordinator) recheckCapture(ctx context.Context, epoch Counter) {
	if c.capture == nil {
		return
	}
	if err := c.enter(ctx); err != nil {
		return
	}
	initial := c.readState()
	deployment := copyDeployment(initial.Active)
	requested := initial.Resources.SystemProxy.Requested
	c.leave()

	fact, observeErr := c.capture.Observe(ctx, deployment, requested)
	if observeErr != nil && fact.Reason == nil {
		fact.Reason = &ResourceReason{Code: "ObserveFailed", Stage: "observe", Message: "system proxy state could not be verified"}
		fact.Observed, fact.Owner = ResourceUnknown, OwnerUnknown
	}
	fact.Requested = requested

	if err := c.enter(ctx); err != nil {
		return
	}
	defer c.leave()
	current := c.readState()
	if current.Generation != initial.Generation || current.Active == nil && deployment != nil ||
		current.Active != nil && (deployment == nil || current.Active.ID != deployment.ID) ||
		current.Resources.SystemProxy.Requested != requested || c.running != nil || c.draining {
		return
	}
	next := current
	next.Capabilities = c.capture.Capabilities()
	next.Resources.SystemProxy = fact
	bad := false
	switch {
	case requested && deployment != nil:
		bad = !captureActive(fact, deployment)
	case !requested:
		bad = fact.Owner == OwnerMimoX || fact.Owner == OwnerMixed || fact.Owner == OwnerUnknown
	case deployment == nil:
		bad = fact.Owner == OwnerMimoX || fact.Owner == OwnerMixed || fact.Owner == OwnerUnknown
	}
	if bad && next.Status != Recovering {
		next.Status = Degraded
		next.Fault = captureFailure(fact, observeErr, "observe")
	}
	if reflect.DeepEqual(current.Resources, next.Resources) && current.Status == next.Status &&
		reflect.DeepEqual(current.Fault, next.Fault) && current.Capabilities == next.Capabilities {
		return
	}
	if err := c.save(ctx, next); err != nil {
		c.setJournalFault(err)
		return
	}
	c.publish(next, epoch, nil)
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
		Reason: &ResourceReason{Code: "EngineUnconfirmed", Stage: stage, Message: err.Error()}}
}

func systemProxyRequested(payload Payload, before *Deployment, current Resources) bool {
	if payload.SystemProxy != nil {
		return *payload.SystemProxy
	}
	return before != nil && current.SystemProxy.Requested
}
