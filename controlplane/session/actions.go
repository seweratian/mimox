package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/seweratian/mimox/controlplane/selectpath"
)

const settleTimeout = 20 * time.Second

type outcome struct {
	status            string
	deployment        *Deployment
	failure, recovery *Fault
	resources         Resources
	capabilities      Capabilities
	privilegedIntent  *PrivilegedIntent
	// pendingPut keeps the confirmed choices the catalog could not save yet,
	// and changed lists the groups a select changed.
	pendingPut []PendingSelectionEntry
	changed    []string
}

func (c *Coordinator) run(op *operation) {
	defer op.cancel()
	defer op.endDeadline()
	var result outcome
	switch op.request.Command {
	case "start", "switch":
		result = c.deploy(op)
	case "select", "unpin":
		result = c.runtimeSelection(op)
	case "reconcile_providers":
		result = c.reconcileProviders(op)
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

// PreferExit points the plan at an explicitly picked library node. From the
// primary group it takes the shortest path down to the node through the
// Selector, URLTest and Fallback groups, as the globe does, and pins the
// URLTest and Fallback groups on it. Without a primary group it uses the
// one Selector that holds the node directly, and never guesses between
// several.
func (plan *Candidate) PreferExit() {
	root, leaf := plan.PrimaryGroup, plan.PreferredNode
	if leaf == "" {
		return
	}
	steps, code, reason := plan.preferredSteps(root, leaf)
	if code != "" {
		plan.Warnings = append(plan.Warnings, SelectionWarning{Group: root, Member: leaf, Code: code, Reason: reason})
		return
	}
	if plan.Selections == nil {
		plan.Selections = map[string]SelectionIntent{}
	}
	for _, step := range steps {
		_, auto := plan.AutoOptions[step.Group]
		plan.Selections[step.Group] = SelectionIntent{Member: step.Member, Fixed: auto}
	}
}

func (plan *Candidate) preferredSteps(root, leaf string) ([]selectpath.Step, string, string) {
	if root != "" {
		groups := maps.Clone(plan.AutoOptions)
		if groups == nil {
			groups = map[string][]string{}
		}
		maps.Copy(groups, plan.SelectorOptions)
		if steps, found := selectpath.Shortest(groups, root, leaf); found {
			return steps, "", ""
		}
		return nil, "PreferredNodeUnapplied", "not_reachable"
	}
	var holders []selectpath.Step
	for _, group := range slices.Sorted(maps.Keys(plan.SelectorOptions)) {
		if slices.Contains(plan.SelectorOptions[group], leaf) {
			holders = append(holders, selectpath.Step{Group: group, Member: leaf})
		}
	}
	switch len(holders) {
	case 0:
		return nil, "PreferredNodeUnapplied", "primary_unbound"
	case 1:
		return holders, "", ""
	}
	return nil, "PreferredNodeAmbiguous", "ambiguous"
}

func (c *Coordinator) deploy(op *operation) outcome {
	req := op.request
	// Settle the target profile's pending choices so this compile has them;
	// those the catalog cannot take yet still win over what it holds.
	unsynced, err := c.settleProfile(op.ctx, int64(req.Payload.ProfileID), req.CatalogEpoch)
	if err != nil {
		return c.recover(op, "persist", err, false)
	}
	candidate, err := c.planner(op.ctx, int64(req.Payload.ProfileID))
	if err != nil {
		return c.recover(op, "compile", err, false)
	}
	overlayPending(&candidate, unsynced)
	epoch, err := c.epoch(op.ctx)
	if err != nil {
		return c.recover(op, "catalog", err, false)
	}
	if Counter(epoch) != req.CatalogEpoch {
		return c.recover(op, "catalog", reject("StaleEpoch", "catalog epoch changed during plan preparation"), false)
	}
	sameProfile := op.before != nil && op.before.ProfileID == int64(req.Payload.ProfileID)
	if candidate.PreferredNode != "" &&
		((sameProfile && op.before.PreferredNode != candidate.PreferredNode) ||
			candidate.Selections[candidate.PrimaryGroup].Member == "") {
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
	dep.Selections = maps.Clone(candidate.Selections)
	dep.GroupOrder = slices.Clone(candidate.GroupOrder)
	dep.CompileWarnings = cloneWarnings(candidate.Warnings)
	dep.Identity = candidate.Identity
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
	activated, err := c.driver.Activate(op.ctx, dep)
	if err != nil {
		return c.recover(op, "activate", err, true)
	}
	dep.Selections, dep.SelectionWarnings = activated.AppliedSelections, activated.Warnings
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

// overlayPending lets confirmed choices the catalog could not save yet
// replace what it holds for their groups, with a warning that they are
// still unsaved.
func overlayPending(plan *Candidate, unsynced []PendingSelectionEntry) {
	for _, e := range unsynced {
		if plan.Selections == nil {
			plan.Selections = map[string]SelectionIntent{}
		}
		if e.Delete {
			delete(plan.Selections, e.Group)
		} else {
			plan.Selections[e.Group] = e.Intent
		}
		plan.Warnings = append(withoutGroup(plan.Warnings, e.Group), SelectionWarning{Group: e.Group, Member: e.Intent.Member,
			Fixed: e.Intent.Fixed, Code: "PendingSelectionUnsynced", Reason: "catalog_unavailable"})
	}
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

// confirm proves dep is the running deployment and shows each of its
// selections, then records what the engine actually replays.
// confirm returns dep with the selections its engine runs, once the engine
// shows every one of them, as a start or a rollback requires.
func (c *Coordinator) confirm(ctx context.Context, dep *Deployment) (*Deployment, error) {
	return c.confirmChanged(ctx, dep, nil)
}

// confirmChanged is confirm for a command on running groups: only the
// groups in changed must show dep's choice. Any other group that no longer
// does, as when the engine drops an unhealthy Fallback pin by itself,
// keeps running as it is with a warning. A nil changed confirms all.
func (c *Coordinator) confirmChanged(ctx context.Context, dep *Deployment, changed []string) (*Deployment, error) {
	observation, err := c.driver.Observe(ctx)
	if err != nil {
		return nil, err
	}
	if !observation.Running || observation.DeploymentID != dep.ID {
		return nil, errors.New("required deployment is not observable")
	}
	actual := copyDeployment(dep)
	for _, group := range slices.Sorted(maps.Keys(dep.Selections)) {
		intent, g := dep.Selections[group], observation.Groups[group]
		if confirmed(g, intent) {
			continue
		}
		if changed == nil || slices.Contains(changed, group) {
			return nil, fmt.Errorf("selection for group %q was not confirmed", group)
		}
		actual.SelectionWarnings = append(withoutGroup(actual.SelectionWarnings, group),
			SelectionWarning{Group: group, Member: intent.Member, Fixed: intent.Fixed, Code: "SelectionStale", Reason: drift(g, intent)})
	}
	actual.Selections = observedIntents(observation)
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
	replayed, activateErr := c.driver.Activate(ctx, *op.before)
	if activateErr != nil {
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
	restored := copyDeployment(op.before)
	// Its stale choices were never replayed, so their warnings still hold.
	kept := slices.DeleteFunc(restored.SelectionWarnings, func(w SelectionWarning) bool {
		_, replayedGroup := op.before.Selections[w.Group]
		return replayedGroup
	})
	restored.Selections, restored.SelectionWarnings = replayed.AppliedSelections, append(kept, replayed.Warnings...)
	actual, confirmErr := c.confirm(ctx, restored)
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
			res.deployment.Selections = observedIntents(obs)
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
		receipt.Changed = slices.Clone(res.changed)
		s.Active, s.Status, s.Fault = res.deployment, res.status, res.recovery
		for _, e := range res.pendingPut {
			if s.PendingSelectionSync == nil {
				s.PendingSelectionSync = map[string]PendingSelectionEntry{}
			}
			s.PendingSelectionSync[pendingKey(e.ProfileID, e.Group)] = e
		}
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
		receipt.Durability = durable
		if err := c.save(ctx, s); err != nil {
			// Publish the outcome from memory, never as durable and never
			// left Accepted, and hold the journal fault until a save succeeds.
			fault := makeFault("JournalFailed", "persist", err)
			receipt.Status, receipt.Durability, receipt.Failure = Failed, volatile, fault
			s.Status, s.Fault = Degraded, fault
			c.publish(s, r.CatalogEpoch, receipt)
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
			r.Durability = durable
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
