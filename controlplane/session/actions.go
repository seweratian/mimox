package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"
)

const settleTimeout = 20 * time.Second

type outcome struct {
	status            string
	deployment        *Deployment
	failure, recovery *Fault
	resources         Resources
	capabilities      Capabilities
}

func (c *Coordinator) run(op *operation) {
	defer op.cancel()
	defer op.endDeadline()
	var result outcome
	switch op.request.Command {
	case "start", "switch":
		result = c.deploy(op)
	case "select":
		result = c.selectProxy(op)
	case "setSystemProxy":
		result = c.setSystemProxy(op)
	case "repairSystemProxy":
		result = c.repairSystemProxy(op)
	case "stop":
		result = c.stop(op.ctx, op.before)
	}
	c.finish(op, result)
}

func (c *Coordinator) deploy(op *operation) outcome {
	req := op.request
	candidate, err := c.planner(op.ctx, int64(req.Payload.ProfileID))
	if err != nil {
		return c.recover(op, "compile", err, false)
	}
	epoch, err := c.epoch(op.ctx)
	if err != nil {
		return c.recover(op, "catalog", err, false)
	}
	if Counter(epoch) != req.CatalogEpoch {
		return c.recover(op, "catalog", reject("StaleEpoch", "catalog epoch changed during plan preparation"), false)
	}
	dep, err := c.driver.Prepare(op.ctx, candidate)
	if err != nil {
		return c.recover(op, "preflight", err, false)
	}
	if dep.ID == "" || dep.PlanID != candidate.PlanID {
		return c.recover(op, "preflight", errors.New("adapter returned an invalid deployment receipt"), false)
	}
	dep.ProfileID = int64(req.Payload.ProfileID)
	if err := c.recordDesired(op, dep); err != nil {
		return c.recover(op, "persist", err, false)
	}
	if err := op.ctx.Err(); err != nil {
		return c.recover(op, "prepare", err, false)
	}
	if err := c.driver.Stop(op.ctx); err != nil {
		return c.recover(op, "replace", err, true)
	}
	if err := op.ctx.Err(); err != nil {
		return c.recover(op, "replace", err, true)
	}
	if err := c.driver.Activate(op.ctx, dep); err != nil {
		return c.recover(op, "activate", err, true)
	}
	actual, err := c.confirm(op.ctx, &dep)
	if err != nil {
		return c.recover(op, "probe", err, true)
	}
	if err := op.ctx.Err(); err != nil {
		return c.recover(op, "probe", err, true)
	}

	current := c.readState()
	requested := systemProxyRequested(req.Payload, op.before, current.Resources)
	fact, captureErr := c.reconcileSystemProxy(op.ctx, actual, requested)
	res := outcome{status: Active, deployment: actual, resources: current.Resources, capabilities: c.capabilities()}
	res.resources.Core = coreOn()
	res.resources.SystemProxy = fact
	if captureErr != nil || requested && !captureActive(fact, actual) || !requested && !resourceReleased(fact) {
		res.status = Degraded
		res.failure = captureFailure(fact, captureErr, "apply")
	}
	return res
}

func (c *Coordinator) capabilities() Capabilities {
	if c.capture == nil {
		return Capabilities{}
	}
	return c.capture.Capabilities()
}

func (c *Coordinator) recordDesired(op *operation, d Deployment) error {
	if err := c.enter(op.ctx); err != nil {
		return err
	}
	defer c.leave()
	s := c.readState()
	req := op.request
	i := recordIndex(s, req.ClientID, req.RequestID, req.CatalogEpoch)
	if i < 0 {
		return errors.New("accepted receipt missing")
	}
	s.Records[i].Desired = copyDeployment(&d)
	if err := c.save(op.ctx, s); err != nil {
		return err
	}
	c.mu.Lock()
	c.state = s
	c.mu.Unlock()
	return nil
}

func (c *Coordinator) confirm(ctx context.Context, dep *Deployment) (*Deployment, error) {
	observation, err := c.driver.Observe(ctx)
	if err != nil {
		return nil, err
	}
	if !observation.Running || observation.DeploymentID != dep.ID {
		return nil, errors.New("required deployment is not observable")
	}
	for group, member := range dep.Selections {
		if observation.Selections[group] != member {
			return nil, fmt.Errorf("selection for group %q was not confirmed", group)
		}
	}
	actual := copyDeployment(dep)
	actual.Selections = maps.Clone(observation.Selections)
	return actual, nil
}

func (c *Coordinator) stopWaiting() bool {
	_ = c.enter(context.Background())
	defer c.leave()
	return c.draining || c.stopNext != nil
}

func (c *Coordinator) recover(op *operation, stage string, err error, changed bool) outcome {
	current := c.readState()
	requested := current.Resources.SystemProxy.Requested
	result := outcome{status: Idle, failure: makeFault("DeployFailed", stage, err),
		resources: current.Resources, capabilities: c.capabilities()}
	if c.stopWaiting() {
		result.status = Recovering
		return result
	}
	ctx, cancel := context.WithTimeout(op.stopCtx, settleTimeout)
	defer cancel()
	if op.before != nil && !changed {
		if actual, confirmErr := c.confirm(ctx, op.before); confirmErr == nil {
			result.deployment = actual
			fact, captureErr := c.reconcileSystemProxy(ctx, actual, requested)
			result.resources.Core = coreOn()
			result.resources.SystemProxy = fact
			if captureErr != nil || requested && !captureActive(fact, actual) || !requested && !resourceReleased(fact) {
				result.status = Degraded
				result.recovery = captureFailure(fact, captureErr, "rollback")
			} else {
				result.status = Active
			}
			return result
		}
	}
	if stopErr := c.driver.Stop(ctx); stopErr != nil {
		result.status = Degraded
		result.recovery = makeFault("CleanupFailed", "cleanup", stopErr)
		result.resources.Core = coreUnknown("cleanup", stopErr)
		return result
	}
	if op.before == nil {
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.resources.Core = coreOff()
		result.resources.SystemProxy = fact
		if captureErr != nil || !resourceReleased(fact) {
			result.status = Degraded
			result.recovery = captureFailure(fact, captureErr, "rollback-release")
		}
		return result
	}
	if c.stopWaiting() {
		result.status = Recovering
		result.resources.Core = coreOff()
		return result
	}
	if activateErr := c.driver.Activate(ctx, *op.before); activateErr != nil {
		cleanup := c.driver.Stop(ctx)
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.status = Degraded
		result.recovery = makeFault("RecoveryFailed", "restore", errors.Join(activateErr, cleanup, captureErr))
		result.resources.Core = coreUnknown("restore", errors.Join(activateErr, cleanup))
		result.resources.SystemProxy = fact
		return result
	}
	actual, confirmErr := c.confirm(ctx, op.before)
	if confirmErr != nil {
		cleanup := c.driver.Stop(ctx)
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.status = Degraded
		result.recovery = makeFault("RecoveryFailed", "restore", errors.Join(confirmErr, cleanup, captureErr))
		result.resources.Core = coreUnknown("restore", errors.Join(confirmErr, cleanup))
		result.resources.SystemProxy = fact
		return result
	}
	fact, captureErr := c.reconcileSystemProxy(ctx, actual, requested)
	result.deployment = actual
	result.resources.Core = coreOn()
	result.resources.SystemProxy = fact
	if captureErr != nil || requested && !captureActive(fact, actual) || !requested && !resourceReleased(fact) {
		result.status = Degraded
		result.recovery = captureFailure(fact, captureErr, "rollback")
	} else {
		result.status = Active
	}
	return result
}

func (c *Coordinator) selectProxy(op *operation) outcome {
	req := op.request
	group, member := req.Payload.Group, req.Payload.Member
	current := c.readState()
	result := outcome{status: current.Status, resources: current.Resources, capabilities: c.capabilities()}
	if err := c.driver.Select(op.ctx, group, member); err == nil {
		desired := copyDeployment(op.before)
		if desired.Selections == nil {
			desired.Selections = map[string]string{}
		}
		desired.Selections[group] = member
		if selected, confirmErr := c.confirm(op.ctx, desired); confirmErr == nil {
			result.deployment = selected
			if result.status == "" {
				result.status = Active
			}
			return result
		} else {
			err = confirmErr
		}
	} else {
		result.failure = makeFault("SelectionFailed", "select", err)
	}
	if result.failure == nil {
		result.failure = makeFault("SelectionFailed", "select", errors.New("selection could not be confirmed"))
	}
	result.status = Degraded
	if c.stopWaiting() {
		result.status = Recovering
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	actual, observeErr := c.driver.Observe(ctx)
	if observeErr == nil && actual.Running && actual.DeploymentID == op.before.ID {
		result.deployment = copyDeployment(op.before)
		result.deployment.Selections = maps.Clone(actual.Selections)
		if current.Status == Active {
			result.status = Active
		}
	} else if observeErr != nil {
		result.recovery = makeFault("ObservationFailed", "select", observeErr)
	}
	return result
}

func (c *Coordinator) setSystemProxy(op *operation) outcome {
	current := c.readState()
	deployment := copyDeployment(current.Active)
	actual, err := c.confirm(op.ctx, deployment)
	if err != nil {
		return outcome{status: Degraded, deployment: deployment, failure: makeFault("EngineUnconfirmed", "systemProxy", err),
			resources: current.Resources, capabilities: c.capabilities()}
	}
	requested := *op.request.Payload.SystemProxy
	fact, captureErr := c.reconcileSystemProxy(op.ctx, actual, requested)
	res := outcome{status: Active, deployment: actual, resources: current.Resources, capabilities: c.capabilities()}
	res.resources.Core = coreOn()
	res.resources.SystemProxy = fact
	if captureErr != nil || requested && !captureActive(fact, actual) || !requested && !resourceReleased(fact) {
		res.status = Degraded
		res.failure = captureFailure(fact, captureErr, "setSystemProxy")
	}
	return res
}

func (c *Coordinator) repairSystemProxy(op *operation) outcome {
	current := c.readState()
	var actual *Deployment
	core := coreOff()
	var engineErr error
	if current.Active != nil {
		confirmed, err := c.confirm(op.ctx, current.Active)
		if err != nil {
			return outcome{status: Degraded, deployment: copyDeployment(current.Active), failure: makeFault("EngineUnconfirmed", "repairSystemProxy", err),
				resources: current.Resources, capabilities: c.capabilities()}
		}
		actual, core = confirmed, coreOn()
	} else {
		if len(current.Cleanup) != 0 {
			cleaner, ok := c.driver.(StartupCleaner)
			if !ok {
				engineErr = errors.New("adapter cannot prove release of previous deployment")
			} else {
				engineErr = cleaner.CleanupStartup(op.ctx, current.Cleanup)
			}
		}
		engineErr = errors.Join(engineErr, c.driver.Stop(op.ctx))
		observation, observeErr := c.driver.Observe(op.ctx)
		if observation.Running {
			observeErr = errors.Join(observeErr, errors.New("owned processes remain active"))
		}
		engineErr = errors.Join(engineErr, observeErr)
		if engineErr != nil {
			core = coreUnknown("repairSystemProxy", engineErr)
		}
	}
	if c.capture == nil {
		res := outcome{status: Degraded, deployment: actual,
			failure:   makeFault("SystemProxyUnsupported", "repairSystemProxy", errors.New("system proxy capture is unsupported")),
			resources: current.Resources, capabilities: c.capabilities()}
		res.resources.Core = core
		res.resources.SystemProxy = unavailableFact(false)
		if engineErr != nil {
			res.recovery = makeFault("EngineCleanupFailed", "repairSystemProxy", engineErr)
		}
		return res
	}
	fact, repairErr := c.capture.Repair(op.ctx, op.request.Payload.Action)
	fact.Requested = false
	res := outcome{status: Active, deployment: actual, resources: current.Resources, capabilities: c.capabilities()}
	res.resources.Core = core
	res.resources.SystemProxy = fact
	if repairErr != nil || !resourceReleased(fact) {
		res.status = Degraded
		res.failure = captureFailure(fact, repairErr, "repairSystemProxy")
	}
	if engineErr != nil {
		res.status = Degraded
		if res.failure == nil {
			res.failure = makeFault("EngineCleanupFailed", "repairSystemProxy", engineErr)
		} else {
			res.recovery = makeFault("EngineCleanupFailed", "repairSystemProxy", engineErr)
		}
	}
	if actual == nil && engineErr == nil && res.status == Active {
		res.status = Idle
	}
	return res
}

func (c *Coordinator) stop(ctx context.Context, before *Deployment) outcome {
	res := outcome{status: Idle, resources: c.readState().Resources, capabilities: c.capabilities()}
	fact, captureErr := c.releaseSystemProxy(ctx)
	res.resources.SystemProxy = fact
	var recordedErr error
	if suspects := c.readState().Cleanup; len(suspects) > 0 {
		if cleaner, ok := c.driver.(StartupCleaner); ok {
			recordedErr = cleaner.CleanupStartup(ctx, suspects)
		} else {
			recordedErr = errors.New("adapter cannot prove release of previous deployment")
		}
	}
	stopErr := errors.Join(recordedErr, c.driver.Stop(ctx))
	obs, observeErr := c.driver.Observe(ctx)
	if obs.Running {
		observeErr = errors.Join(observeErr, errors.New("owned processes remain active"))
	}
	if stopErr == nil && observeErr == nil {
		res.resources.Core = coreOff()
	} else {
		res.resources.Core = coreUnknown("stop", errors.Join(stopErr, observeErr))
	}
	if stopErr == nil && observeErr == nil && captureErr == nil && resourceReleased(fact) {
		return res
	}
	resultErr := errors.Join(captureErr, stopErr, observeErr)
	res.status = Degraded
	res.failure = makeFault("StopFailed", "stop", resultErr)
	if captureErr != nil || !resourceReleased(fact) {
		res.recovery = captureFailure(fact, captureErr, "stop-release")
	}
	if before != nil && obs.Running && obs.DeploymentID == before.ID {
		res.deployment = copyDeployment(before)
		res.deployment.Selections = maps.Clone(obs.Selections)
	}
	return res
}

func (c *Coordinator) finish(op *operation, res outcome) {
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	_ = c.enter(context.Background())
	defer c.leave()
	s := c.readState()
	r := op.request
	i := recordIndex(s, r.ClientID, r.RequestID, r.CatalogEpoch)
	if res.resources.Core.Observed == "" {
		res.resources = s.Resources
	}
	if res.capabilities == (Capabilities{}) {
		res.capabilities = c.capabilities()
	}
	if i >= 0 {
		receipt := &s.Records[i].Receipt
		receipt.Status = Succeeded
		if res.failure != nil {
			receipt.Status = Failed
		}
		receipt.Failure, receipt.RecoveryFailure, receipt.Active = res.failure, res.recovery, view(res.deployment)
		receipt.Capabilities, receipt.Resources = res.capabilities, cloneResources(res.resources)
		s.Active, s.Status, s.Fault = res.deployment, res.status, res.recovery
		s.Capabilities, s.Resources = res.capabilities, cloneResources(res.resources)
		if (r.Command == "stop" || r.Command == "repairSystemProxy") &&
			res.resources.Core.Observed == ResourceOff && res.resources.Core.Owner == OwnerNone {
			s.Cleanup = nil
		}
		if s.Fault == nil && res.status == Degraded {
			s.Fault = res.failure
		}
		if c.stopNext != nil {
			s.Status = Recovering
		}
		if err := c.save(ctx, s); err != nil {
			c.setJournalFault(err)
		} else {
			c.publish(s, r.CatalogEpoch, receipt)
		}
	}
	c.running, c.stopNext = c.stopNext, nil
	close(op.done)
	if c.running != nil {
		go c.run(c.running)
	}
}

func (c *Coordinator) Shutdown(ctx context.Context) error {
	if err := c.enter(ctx); err != nil {
		return err
	}
	if c.closing == nil {
		c.draining = true
		c.closing = make(chan struct{})
		if c.running != nil && c.running.request.Command != "stop" {
			c.running.cancel()
		}
		go c.drain()
	}
	done := c.closing
	c.leave()
	select {
	case <-done:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Coordinator) drain() {
	defer close(c.closing)
	for {
		_ = c.enter(context.Background())
		op := c.running
		c.leave()
		if op == nil {
			break
		}
		<-op.done
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	s := c.readState()
	result := c.stop(ctx, s.Active)
	s.Status, s.Active, s.Fault = result.status, result.deployment, result.failure
	s.Capabilities, s.Resources = result.capabilities, cloneResources(result.resources)
	if result.resources.Core.Observed == ResourceOff {
		s.Cleanup = nil
	}
	for i := range s.Records {
		r := &s.Records[i].Receipt
		if r.Status == Accepted {
			r.Status, r.Failure, r.Active = Failed, makeFault("Interrupted", "shutdown", errors.New("operation interrupted by shutdown")), view(s.Active)
			r.Capabilities, r.Resources = s.Capabilities, cloneResources(s.Resources)
		}
	}
	if result.failure != nil {
		c.closeErr = errors.New(result.failure.Message)
	}
	epoch, err := c.epoch(ctx)
	saved := c.save(ctx, s)
	c.closeErr = errors.Join(c.closeErr, err, saved)
	if saved == nil {
		c.publish(s, Counter(epoch), nil)
	} else {
		c.setJournalFault(saved)
	}
}
