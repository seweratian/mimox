package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

const settleTimeout = 20 * time.Second

type outcome struct {
	status            string
	deployment        *Deployment
	failure, recovery *Fault
	resources         Resources
	capabilities      Capabilities
	privilegedIntent  *PrivilegedIntent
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
	case "set_privileged":
		result = c.setPrivileged(op)
	case "repairSystemProxy":
		result = c.repairSystemProxy(op)
	case "stop":
		result = c.stop(op.ctx, op.before)
	}
	c.finish(op, result)
}

func (plan *Candidate) preserveSelections(previous map[string]string) {
	if len(previous) == 0 || len(plan.SelectorOptions) == 0 {
		return
	}
	choices := make(map[string]string, len(previous))
	maps.Copy(choices, plan.Selections)
	for name, member := range previous {
		if _, explicit := choices[name]; !explicit && slices.Contains(plan.SelectorOptions[name], member) {
			choices[name] = member
		}
	}
	plan.Selections = choices
}

func isBuiltinTarget(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	default:
		return false
	}
}

// PreferExit follows only manual selectors. Keep unrelated policy groups intact.
func (plan *Candidate) PreferExit() {
	root, leaf := plan.GlobalTarget, plan.PreferredNode
	if root == "" {
		return
	}
	if leaf == "" {
		// Some subscriptions list DIRECT first in their master manual selector
		// (e.g. `♻️ 手动切换: [DIRECT, HK1, JP1, ...]`). Avoid silently starting
		// on DIRECT when no explicit user choice exists yet.
		members := plan.SelectorOptions[root]
		if len(members) > 0 && isBuiltinTarget(members[0]) {
			for _, m := range members[1:] {
				if !isBuiltinTarget(m) {
					if plan.Selections == nil {
						plan.Selections = map[string]string{}
					}
					plan.Selections[root] = m
					return
				}
			}
		}
		return
	}
	parents := map[string]string{root: ""}
	queue := []string{root}
	for len(queue) > 0 {
		group := queue[0]
		queue = queue[1:]
		for _, member := range plan.SelectorOptions[group] {
			if member == leaf {
				if plan.Selections == nil {
					plan.Selections = map[string]string{}
				}
				for group != "" {
					plan.Selections[group] = member
					member, group = group, parents[group]
				}
				return
			}
			if _, seen := parents[member]; !seen && len(plan.SelectorOptions[member]) > 0 {
				parents[member] = group
				queue = append(queue, member)
			}
		}
	}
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
	sameProfile := op.before != nil && op.before.ProfileID == int64(req.Payload.ProfileID)
	if sameProfile {
		candidate.preserveSelections(op.before.Selections)
	}
	if (sameProfile && op.before.PreferredNode != candidate.PreferredNode) || candidate.Selections[candidate.GlobalTarget] == "" {
		candidate.PreferExit()
	}
	dep, err := c.driver.Prepare(op.ctx, candidate)
	if err != nil {
		return c.recover(op, "preflight", err, false)
	}
	if dep.ID == "" || dep.PlanID != candidate.PlanID {
		return c.recover(op, "preflight", errors.New("adapter returned an invalid deployment receipt"), false)
	}
	dep.ProfileID = int64(req.Payload.ProfileID)
	dep.PreferredNode = candidate.PreferredNode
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
	desiredPriv := privilegedIntentRequested(req.Payload, op.before, current.PrivilegedIntent)
	fact, captureErr := c.reconcileSystemProxy(op.ctx, actual, requested)
	privFact, privErr := c.reconcilePrivileged(op.ctx, actual, desiredPriv)
	res := outcome{
		status:           Active,
		deployment:       actual,
		resources:        current.Resources,
		capabilities:     c.capabilities(op.ctx),
		privilegedIntent: desiredPriv,
	}
	res.resources.Core = coreOn()
	res.resources.SystemProxy = fact
	res.resources.Privileged = privFact
	if !c.proxySettled(fact, captureErr, requested, actual) {
		res.status = Degraded
		res.failure = captureFailure(fact, captureErr, "apply")
	}
	if !c.privilegedSettled(privFact, privErr, desiredPriv, actual) {
		pf := privilegedFailure(privFact, privErr, "apply")
		if privilegedWanted(desiredPriv) && privFact != nil && resourceReleased(*privFact) {
			res.privilegedIntent = nil
			fact := *privFact
			fact.Requested = false
			res.resources.Privileged = &fact
		} else {
			res.status = Degraded
		}
		if res.failure == nil {
			res.failure = pf
		} else {
			res.recovery = pf
		}
	}
	if res.deployment != nil && (res.status == Active || res.status == Degraded && res.resources.Core.Observed == ResourceOn) {
		c.notifyDeploy(op.ctx, res.deployment.ProfileID)
	}
	return res
}

// Capabilities reports which system and privileged resources this host can capture.
func (c *Coordinator) Capabilities() Capabilities {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.capabilities(ctx)
}

// CapabilitiesWithContext is like Capabilities, honoring ctx cancellation.
func (c *Coordinator) CapabilitiesWithContext(ctx context.Context) Capabilities {
	return c.capabilities(ctx)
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
	prevPriv := current.PrivilegedIntent
	result := outcome{
		status:           Idle,
		failure:          makeFault("DeployFailed", stage, err),
		resources:        current.Resources,
		capabilities:     c.capabilities(op.stopCtx),
		privilegedIntent: prevPriv,
	}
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
			privFact, privErr := c.reconcilePrivileged(ctx, actual, prevPriv)
			result.resources.Core = coreOn()
			result.resources.SystemProxy = fact
			result.resources.Privileged = privFact
			result.capabilities = c.capabilities(ctx)
			if !c.proxySettled(fact, captureErr, requested, actual) {
				result.status = Degraded
				result.recovery = captureFailure(fact, captureErr, "rollback")
			} else if !c.privilegedSettled(privFact, privErr, prevPriv, actual) {
				result.status = Degraded
				result.recovery = privilegedFailure(privFact, privErr, "rollback")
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
		privFact, privErr := c.releasePrivileged(ctx)
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.resources.Core = coreOff()
		result.resources.SystemProxy = fact
		result.resources.Privileged = privFact
		result.privilegedIntent = nil
		result.capabilities = c.capabilities(ctx)
		if !c.proxySettled(fact, captureErr, false, nil) {
			result.status = Degraded
			result.recovery = captureFailure(fact, captureErr, "rollback-release")
		} else if !c.privilegedSettled(privFact, privErr, nil, nil) {
			result.status = Degraded
			result.recovery = privilegedFailure(privFact, privErr, "rollback-release")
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
		privFact, privErr := c.releasePrivileged(ctx)
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.status = Degraded
		result.recovery = makeFault("RecoveryFailed", "restore", errors.Join(activateErr, cleanup, privErr, captureErr))
		result.resources.Core = coreUnknown("restore", errors.Join(activateErr, cleanup))
		result.resources.SystemProxy = fact
		result.resources.Privileged = privFact
		result.privilegedIntent = nil
		result.capabilities = c.capabilities(ctx)
		return result
	}
	actual, confirmErr := c.confirm(ctx, op.before)
	if confirmErr != nil {
		cleanup := c.driver.Stop(ctx)
		privFact, privErr := c.releasePrivileged(ctx)
		fact, captureErr := c.releaseSystemProxy(ctx)
		result.status = Degraded
		result.recovery = makeFault("RecoveryFailed", "restore", errors.Join(confirmErr, cleanup, privErr, captureErr))
		result.resources.Core = coreUnknown("restore", errors.Join(confirmErr, cleanup))
		result.resources.SystemProxy = fact
		result.resources.Privileged = privFact
		result.privilegedIntent = nil
		result.capabilities = c.capabilities(ctx)
		return result
	}
	fact, captureErr := c.reconcileSystemProxy(ctx, actual, requested)
	privFact, privErr := c.reconcilePrivileged(ctx, actual, prevPriv)
	result.deployment = actual
	result.resources.Core = coreOn()
	result.resources.SystemProxy = fact
	result.resources.Privileged = privFact
	result.capabilities = c.capabilities(ctx)
	if !c.proxySettled(fact, captureErr, requested, actual) {
		result.status = Degraded
		result.recovery = captureFailure(fact, captureErr, "rollback")
	} else if !c.privilegedSettled(privFact, privErr, prevPriv, actual) {
		result.status = Degraded
		result.recovery = privilegedFailure(privFact, privErr, "rollback")
	} else {
		result.status = Active
	}
	return result
}

func (c *Coordinator) selectProxy(op *operation) outcome {
	req := op.request
	group, member := req.Payload.Group, req.Payload.Member
	current := c.readState()
	resources := current.Resources
	prevPriv := current.PrivilegedIntent
	caps := c.capabilities(op.ctx)
	// A selection does not touch system proxy or privileged capture; keep any
	// outstanding issue so the session stays Degraded with the same fault.
	live := func(deployment *Deployment) outcome {
		res := outcome{status: Active, deployment: deployment, resources: resources, capabilities: caps, privilegedIntent: prevPriv}
		proxy := resources.SystemProxy
		if !c.proxySettled(proxy, nil, proxy.Requested, deployment) {
			res.status, res.recovery = Degraded, captureFailure(proxy, nil, "systemProxy")
		} else if !c.privilegedSettled(resources.Privileged, nil, prevPriv, deployment) {
			res.status, res.recovery = Degraded, privilegedFailure(resources.Privileged, nil, privilegedStage)
		}
		return res
	}
	err := c.driver.Select(op.ctx, group, member)
	if err == nil {
		desired := copyDeployment(op.before)
		if desired.Selections == nil {
			desired.Selections = map[string]string{}
		}
		desired.Selections[group] = member
		selected, confirmErr := c.confirm(op.ctx, desired)
		if confirmErr == nil {
			c.notifySelect(op.ctx, selected.ProfileID, group, member)
			return live(selected)
		}
		err = confirmErr
	}
	failure := makeFault("SelectionFailed", "select", err)
	if c.stopWaiting() {
		return outcome{status: Recovering, failure: failure, resources: resources, capabilities: caps, privilegedIntent: prevPriv}
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	actual, observeErr := c.driver.Observe(ctx)
	if observeErr == nil && actual.Running && actual.DeploymentID == op.before.ID {
		deployment := copyDeployment(op.before)
		deployment.Selections = maps.Clone(actual.Selections)
		result := live(deployment)
		result.failure = failure
		return result
	}
	result := outcome{status: Degraded, failure: failure, resources: resources, capabilities: caps, privilegedIntent: prevPriv}
	if observeErr != nil {
		result.recovery = makeFault("ObservationFailed", "select", observeErr)
	}
	return result
}

func (c *Coordinator) setSystemProxy(op *operation) outcome {
	current := c.readState()
	deployment := copyDeployment(current.Active)
	caps := c.capabilities(op.ctx)
	actual, err := c.confirm(op.ctx, deployment)
	if err != nil {
		return outcome{status: Degraded, deployment: deployment, failure: makeFault("EngineUnconfirmed", "systemProxy", err),
			resources: current.Resources, capabilities: caps, privilegedIntent: current.PrivilegedIntent}
	}
	requested := *op.request.Payload.SystemProxy
	fact, captureErr := c.reconcileSystemProxy(op.ctx, actual, requested)
	res := outcome{status: Active, deployment: actual, resources: current.Resources, capabilities: caps, privilegedIntent: current.PrivilegedIntent}
	res.resources.Core = coreOn()
	res.resources.SystemProxy = fact
	if !c.proxySettled(fact, captureErr, requested, actual) {
		res.status = Degraded
		res.failure = captureFailure(fact, captureErr, "setSystemProxy")
	} else if !c.privilegedSettled(res.resources.Privileged, nil, current.PrivilegedIntent, actual) {
		res.status = Degraded
		res.recovery = privilegedFailure(res.resources.Privileged, nil, privilegedStage)
	}
	return res
}

// repairSystemProxy settles an unresolved system proxy at the user's explicit
// choice. Without a live deployment it also releases privileged capture and
// proves the engine is released, so a stopped session can leave Degraded.
func (c *Coordinator) repairSystemProxy(op *operation) outcome {
	current := c.readState()
	res := outcome{status: Active, resources: current.Resources, capabilities: c.capabilities(op.ctx), privilegedIntent: current.PrivilegedIntent}
	var engineErr, privErr error
	if current.Active != nil {
		actual, err := c.confirm(op.ctx, current.Active)
		if err != nil {
			res.status, res.deployment = Degraded, copyDeployment(current.Active)
			res.failure = makeFault("EngineUnconfirmed", "repairSystemProxy", err)
			return res
		}
		res.deployment, res.resources.Core = actual, coreOn()
	} else {
		res.status, res.privilegedIntent = Idle, nil
		// Privileged capture points at the engine: release it first.
		res.resources.Privileged, privErr = c.releasePrivileged(op.ctx)
		res.resources.Core, engineErr = c.releaseEngine(op.ctx, current.Cleanup, "repairSystemProxy")
	}
	if c.capture == nil {
		res.resources.SystemProxy = unavailableFact(false)
		res.status = Degraded
		res.failure = makeFault("SystemProxyUnsupported", "repairSystemProxy", errors.New("system proxy capture is unsupported"))
	} else {
		fact, repairErr := c.capture.Repair(op.ctx, op.request.Payload.Action)
		fact.Requested = false
		res.resources.SystemProxy = fact
		if res.deployment != nil && c.captureCoupled() {
			// A coupled capture may have taken the engine down with it.
			c.observeCoupledEngine(op.ctx, &res)
		}
		if !c.proxySettled(fact, repairErr, false, nil) {
			res.status = Degraded
			// Keep an engine fault the coupled observation already found.
			held := captureFailure(fact, repairErr, "repairSystemProxy")
			if res.failure == nil {
				res.failure = held
			} else if res.recovery == nil {
				res.recovery = held
			}
		}
	}
	if current.Active == nil && !c.privilegedSettled(res.resources.Privileged, privErr, nil, nil) {
		res.status = Degraded
		held := privilegedFailure(res.resources.Privileged, privErr, "repairSystemProxy")
		if res.failure == nil {
			res.failure = held
		} else {
			res.recovery = held
		}
	}
	if engineErr != nil {
		res.status = Degraded
		cleanup := makeFault("EngineCleanupFailed", "repairSystemProxy", engineErr)
		if res.failure == nil {
			res.failure = cleanup
		} else {
			res.recovery = cleanup
		}
	}
	return res
}

// observeCoupledEngine re-reads the engine after a coupled capture was
// released or repaired: if the host stack went with it, the deployment is
// over and the session must not report it Active.
func (c *Coordinator) observeCoupledEngine(ctx context.Context, res *outcome) {
	obs, err := c.driver.Observe(ctx)
	switch {
	case err != nil:
		res.resources.Core = coreUnknown("repairSystemProxy", err)
		res.status = Degraded
		res.failure = makeFault("EngineUnconfirmed", "repairSystemProxy", err)
	case !obs.Running:
		res.deployment, res.privilegedIntent = nil, nil
		res.resources.Core, res.status = coreOff(), Idle
	case obs.DeploymentID != res.deployment.ID:
		res.resources.Core = coreUnknown("repairSystemProxy", errors.New("a different engine deployment is running"))
		res.deployment, res.status = nil, Degraded
		res.failure = makeFault("EngineUnconfirmed", "repairSystemProxy", errors.New("a different engine deployment is running"))
	}
}

func (c *Coordinator) stop(ctx context.Context, before *Deployment) outcome {
	current := c.readState()
	res := outcome{status: Idle, resources: current.Resources, capabilities: c.capabilities(ctx)}
	// Release privileged capture and system proxy before the engine they point at.
	privFact, privErr := c.releasePrivileged(ctx)
	res.resources.Privileged = privFact
	fact, captureErr := c.releaseSystemProxy(ctx)
	res.resources.SystemProxy = fact
	core, engineErr := c.releaseEngine(ctx, current.Cleanup, "stop")
	res.resources.Core = core
	res.capabilities = c.capabilities(ctx)
	proxyReleased := c.proxySettled(fact, captureErr, false, nil)
	privReleased := c.privilegedSettled(privFact, privErr, nil, nil)
	if engineErr == nil && proxyReleased && privReleased {
		return res
	}
	res.status = Degraded
	res.failure = makeFault("StopFailed", "stop", errors.Join(engineErr, privErr, captureErr))
	if !privReleased {
		res.recovery = privilegedFailure(privFact, privErr, "stop-release")
		if res.failure == nil {
			res.failure = res.recovery
		}
	}
	if !proxyReleased {
		res.recovery = captureFailure(fact, captureErr, "stop-release")
		if res.failure == nil {
			res.failure = res.recovery
		}
	}
	if engineErr != nil && before != nil {
		if obs, err := c.driver.Observe(ctx); err == nil && obs.Running && obs.DeploymentID == before.ID {
			res.deployment = copyDeployment(before)
			res.deployment.Selections = maps.Clone(obs.Selections)
			res.privilegedIntent = current.PrivilegedIntent
		}
	}
	return res
}

func (c *Coordinator) finish(op *operation, res outcome) {
	settleWithoutDeployment(&res, op.request.Command)
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	_ = c.enter(context.Background())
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
		receipt.Capabilities, receipt.Resources = cloneCapabilities(res.capabilities), cloneResources(res.resources)
		s.Active, s.Status, s.Fault = res.deployment, res.status, res.recovery
		s.Capabilities, s.Resources = cloneCapabilities(res.capabilities), cloneResources(res.resources)
		if res.deployment == nil {
			s.PrivilegedIntent = nil
		} else {
			s.PrivilegedIntent = clonePrivilegedIntent(res.privilegedIntent)
		}
		switch {
		case r.Command == "stop" && res.failure == nil:
			s.Reconnect = nil // the user chose to stop
		case r.Command == "repairSystemProxy" && res.deployment == nil &&
			res.resources.Core.Observed == ResourceOff && res.resources.Core.Owner == OwnerNone:
			// A coupled capture took the engine down with it: nothing the
			// user left running remains to come back to.
			s.Reconnect = nil
		case res.deployment != nil && (res.status == Active ||
			res.status == Degraded && res.resources.Core.Observed == ResourceOn):
			s.Reconnect = &ReconnectIntent{CatalogEpoch: r.CatalogEpoch, ProfileID: res.deployment.ProfileID,
				SystemProxy: res.resources.SystemProxy.Requested}
		}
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
	var recDone chan struct{}
	if c.running == nil && c.reconcileWanted && !c.draining {
		c.reconcileWanted = false
		recDone = make(chan struct{})
		c.reconciling = recDone
	}
	nextOp := c.running
	c.leave()
	if recDone != nil {
		epoch := r.CatalogEpoch
		if cur, err := c.epoch(ctx); err == nil {
			epoch = Counter(cur)
		}
		c.recheck(ctx, epoch)
		_ = c.enter(context.Background())
		if c.reconciling == recDone {
			c.reconciling = nil
		}
		c.leave()
		close(recDone)
	}
	close(op.done)
	if nextOp != nil {
		go c.run(nextOp)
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
		rec := c.reconciling
		c.leave()
		if op != nil {
			<-op.done
			continue
		}
		if rec != nil {
			<-rec
			continue
		}
		break
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	s := c.readState()
	result := c.stop(ctx, s.Active)
	s.Status, s.Active, s.Fault = result.status, result.deployment, result.failure
	s.Capabilities, s.Resources = cloneCapabilities(result.capabilities), cloneResources(result.resources)
	s.PrivilegedIntent = clonePrivilegedIntent(result.privilegedIntent)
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
