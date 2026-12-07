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
	// Preflight and the durable desired receipt both precede replacement.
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
	return outcome{status: Active, deployment: actual}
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
	result := outcome{status: Idle, failure: makeFault("DeployFailed", stage, err)}
	if c.stopWaiting() {
		result.status = Recovering
		return result
	}
	ctx, cancel := context.WithTimeout(op.stopCtx, settleTimeout)
	defer cancel()
	if op.before != nil && !changed {
		if actual, e := c.confirm(ctx, op.before); e == nil {
			result.status, result.deployment = Active, actual
			return result
		}
	}
	if err := c.driver.Stop(ctx); err != nil {
		result.status, result.recovery = Degraded, makeFault("CleanupFailed", "cleanup", err)
		return result
	}
	if op.before == nil {
		return result
	}
	if c.stopWaiting() {
		result.status = Recovering
		return result
	}
	if err := c.driver.Activate(ctx, *op.before); err != nil {
		cleanup := c.driver.Stop(ctx)
		result.status, result.recovery = Degraded, makeFault("RecoveryFailed", "restore", errors.Join(err, cleanup))
		return result
	}
	actual, err := c.confirm(ctx, op.before)
	if err != nil {
		cleanup := c.driver.Stop(ctx)
		result.status, result.recovery = Degraded, makeFault("RecoveryFailed", "restore", errors.Join(err, cleanup))
		return result
	}
	result.status, result.deployment = Active, actual
	return result
}

func (c *Coordinator) selectProxy(op *operation) outcome {
	req := op.request
	group, member := req.Payload.Group, req.Payload.Member
	err := c.driver.Select(op.ctx, group, member)
	if err == nil {
		desired := copyDeployment(op.before)
		if desired.Selections == nil {
			desired.Selections = map[string]string{}
		}
		desired.Selections[group] = member
		if selected, confirmErr := c.confirm(op.ctx, desired); confirmErr == nil {
			return outcome{status: Active, deployment: selected}
		} else {
			err = confirmErr
		}
	}
	result := outcome{status: Degraded, failure: makeFault("SelectionFailed", "select", err)}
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
		result.status = Active
	} else if observeErr != nil {
		result.recovery = makeFault("ObservationFailed", "select", observeErr)
	}
	return result
}

func (c *Coordinator) stop(ctx context.Context, before *Deployment) outcome {
	var recordedErr error
	if suspects := c.readState().Cleanup; len(suspects) > 0 {
		if cleaner, ok := c.driver.(StartupCleaner); ok {
			recordedErr = cleaner.CleanupStartup(ctx, suspects)
		} else {
			recordedErr = errors.New("adapter cannot prove release of previous deployment")
		}
	}
	stopErr := errors.Join(recordedErr, c.driver.Stop(ctx))
	obs, err := c.driver.Observe(ctx)
	if obs.Running {
		err = errors.Join(err, errors.New("owned processes remain active"))
	}
	if stopErr == nil && err == nil {
		return outcome{status: Idle}
	}
	result := outcome{status: Degraded, failure: makeFault("StopFailed", "stop", errors.Join(stopErr, err))}
	if before != nil && obs.Running && obs.DeploymentID == before.ID {
		result.deployment = copyDeployment(before)
		result.deployment.Selections = maps.Clone(obs.Selections)
	}
	return result
}

func (c *Coordinator) finish(op *operation, res outcome) {
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	// No worker can execute the next engine operation until this commit
	// attempts to settle the current receipt.
	_ = c.enter(context.Background())
	defer c.leave()
	s := c.readState()
	r := op.request
	i := recordIndex(s, r.ClientID, r.RequestID, r.CatalogEpoch)
	if i >= 0 {
		receipt := &s.Records[i].Receipt
		receipt.Status = Succeeded
		if res.failure != nil {
			receipt.Status = Failed
		}
		receipt.Failure, receipt.RecoveryFailure, receipt.Active = res.failure, res.recovery, view(res.deployment)
		s.Active, s.Status, s.Fault = res.deployment, res.status, res.recovery
		if r.Command == "stop" && res.status == Idle {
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

// Shutdown stops admitting new commands, cancels ongoing work, then releases
// the owned processes and persists the final state. It is safe to retry waits.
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
	if result.status == Idle {
		s.Cleanup = nil
	}
	for i := range s.Records {
		r := &s.Records[i].Receipt
		if r.Status == Accepted {
			r.Status, r.Failure, r.Active = Failed, makeFault("Interrupted", "shutdown", errors.New("operation interrupted by shutdown")), view(s.Active)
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
