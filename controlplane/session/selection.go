package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

// observedIntents is what a running engine replays for each group: a
// Selector's current member and a URLTest or Fallback pin.
func observedIntents(obs Observation) map[string]SelectionIntent {
	out := map[string]SelectionIntent{}
	for name, g := range obs.Groups {
		switch {
		case g.Type == "Selector" && g.Now != "":
			out[name] = SelectionIntent{Member: g.Now}
		case (g.Type == "URLTest" || g.Type == "Fallback") && g.Fixed != "":
			out[name] = SelectionIntent{Member: g.Fixed, Fixed: true}
		}
	}
	return out
}

// confirmed reports whether g shows intent. A Selector ignores Fixed; a
// URLTest or Fallback must hold exactly the pin, or none when not fixed; a
// pin the engine still names after its provider dropped the member fails.
func confirmed(g ObservedGroup, intent SelectionIntent) bool {
	member := g.Fixed
	switch {
	case g.Type == "Selector":
		member = g.Now
	case g.Type != "URLTest" && g.Type != "Fallback":
		return false
	case !intent.Fixed:
		return g.Fixed == ""
	}
	return member == intent.Member && slices.Contains(g.All, intent.Member)
}

// drift names why g no longer shows intent.
func drift(g ObservedGroup, intent SelectionIntent) string {
	switch {
	case g.Type == "":
		return "group_missing"
	case !slices.Contains(g.All, intent.Member):
		return "member_missing"
	case intent.Fixed && g.Fixed == "":
		return "fixed_unhealthy"
	}
	return "runtime_changed"
}

func pendingKey(profileID int64, group string) string {
	return strconv.FormatInt(profileID, 10) + ":" + group
}

func withoutGroup(warnings []SelectionWarning, group string) []SelectionWarning {
	return slices.DeleteFunc(cloneWarnings(warnings), func(w SelectionWarning) bool { return w.Group == group })
}

// persistFailure names a failed catalog write. A conflict or a refusal
// means another write won or never can: only other errors are retried.
func persistFailure(err error) (code string, retry bool) {
	switch {
	case errors.Is(err, ErrSelectionSuperseded):
		return "SelectionSuperseded", false
	case errors.Is(err, ErrEpochMismatch):
		return "StaleEpoch", false
	case errors.Is(err, ErrCatalogRevisionMismatch):
		return "CatalogRevisionMismatch", false
	case errors.Is(err, ErrSelectionRejected):
		return "SelectionRejected", false
	}
	return "CatalogPersistFailed", true
}

// liveOutcome keeps a deployment that a selection or provider command did
// not take down, with any outstanding capture fault of the session.
func (c *Coordinator) liveOutcome(ctx context.Context) func(*Deployment) outcome {
	current := c.readState()
	resources, prevPriv, caps := current.Resources, current.PrivilegedIntent, c.capabilities(ctx)
	return func(deployment *Deployment) outcome {
		res := outcome{status: Active, deployment: deployment, resources: resources, capabilities: caps, privilegedIntent: prevPriv}
		proxy := resources.SystemProxy
		if !c.proxySettled(proxy, nil, proxy.Requested, deployment) {
			res.status, res.recovery = Degraded, captureFailure(proxy, nil, "systemProxy")
		} else if !c.privilegedSettled(resources.Privileged, nil, prevPriv, deployment) {
			res.status, res.recovery = Degraded, privilegedFailure(resources.Privileged, nil, privilegedStage)
		}
		return res
	}
}

// runtimeSelection selects or unpins one group. It reads the catalog
// snapshot before the engine is touched, confirms what the engine shows,
// and only then saves the choice under the snapshot's compare-and-swap.
func (c *Coordinator) runtimeSelection(op *operation) outcome {
	req := op.request
	group, member, unpin := req.Payload.Group, req.Payload.Member, req.Command == "unpin"
	live := c.liveOutcome(op.ctx)
	refuse := func(code string, err error) outcome {
		res := live(copyDeployment(op.before))
		res.failure = makeFault(code, req.Command, err)
		return res
	}

	obs, err := c.driver.Observe(op.ctx)
	if err == nil && (!obs.Running || obs.DeploymentID != op.before.ID) {
		err = errors.New("required deployment is not observable")
	}
	if err != nil {
		return c.settleSelection(op, live, makeFault("SelectionFailed", req.Command, err))
	}
	g, ok := obs.Groups[group]
	switch {
	case !ok:
		return refuse("GroupMissing", fmt.Errorf("group %q is not running", group))
	case unpin && g.Type != "URLTest" && g.Type != "Fallback",
		!unpin && g.Type != "Selector" && g.Type != "URLTest" && g.Type != "Fallback":
		return refuse("UnsupportedGroupAction", fmt.Errorf("a %s group cannot be changed by %s", g.Type, req.Command))
	case !unpin && !slices.Contains(g.All, member):
		return refuse("MemberMissing", fmt.Errorf("group %q has no member %q", group, member))
	}
	var snap SelectionSnapshot
	if unpin {
		snap, err = c.persister.PrepareUnpin(op.ctx, *op.before, group)
	} else {
		snap, err = c.persister.PrepareSelect(op.ctx, *op.before, group, member)
	}
	if err != nil {
		code, _ := persistFailure(err)
		return refuse(code, err)
	}

	intent := SelectionIntent{Member: member, Fixed: g.Type != "Selector"}
	if unpin {
		intent, err = SelectionIntent{}, c.driver.Unpin(op.ctx, group)
	} else {
		err = c.driver.Select(op.ctx, group, member)
	}
	// An active deployment always holds the confirmed, non-nil selections.
	desired := copyDeployment(op.before)
	desired.Selections[group] = intent
	desired.SelectionWarnings = withoutGroup(desired.SelectionWarnings, group)
	desired.CompileWarnings = withoutGroup(desired.CompileWarnings, group)
	// A Fallback select may time out after the engine applied it: what the
	// engine shows decides, and the request error only explains a mismatch.
	selected, confirmErr := c.confirmChanged(op.ctx, desired, []string{group})
	if confirmErr != nil {
		return c.settleSelection(op, live, makeFault("SelectionFailed", req.Command, errors.Join(err, confirmErr)))
	}

	res := live(selected)
	if unpin {
		_, err = c.persister.DeleteSelection(op.ctx, *selected, group, snap)
	} else {
		_, err = c.persister.PersistSelection(op.ctx, *selected, group, snap, intent)
	}
	key := pendingKey(selected.ProfileID, group)
	if err == nil {
		res.pendingDrop = []string{key}
		return res
	}
	code, retry := persistFailure(err)
	res.failure = makeFault(code, "persist", err)
	if retry {
		res.pendingPut = &PendingSelectionEntry{ProfileID: selected.ProfileID, Group: group, DeploymentID: selected.ID, Generation: op.generation,
			CatalogEpoch: snap.CatalogEpoch, CatalogRevision: snap.CatalogRevision, BaseSelectionVersion: snap.BaseSelectionVersion,
			MemberJSON: snap.MemberJSON, Intent: intent, Delete: unpin, UpdatedAtUnixMs: time.Now().UnixMilli()}
	}
	return res
}

// settleSelection reports a failed selection or reconcile with what the
// engine actually runs, never with the choice that was asked for.
func (c *Coordinator) settleSelection(op *operation, live func(*Deployment) outcome, failure *Fault) outcome {
	if c.stopWaiting() {
		res := live(nil)
		res.status, res.recovery, res.failure = Recovering, nil, failure
		return res
	}
	ctx, cancel := context.WithTimeout(op.stopCtx, settleTimeout)
	defer cancel()
	actual, err := c.driver.Observe(ctx)
	if err == nil && actual.Running && actual.DeploymentID == op.before.ID {
		deployment := copyDeployment(op.before)
		deployment.Selections = observedIntents(actual)
		res := live(deployment)
		res.failure = failure
		return res
	}
	res := live(nil)
	res.status, res.recovery, res.failure = Degraded, nil, failure
	if err != nil {
		res.recovery = makeFault("ObservationFailed", op.request.Command, err)
	}
	return res
}

// reconcileProviders lets the adapter update the providers MimoX may
// update and replay the choices that waited for them.
func (c *Coordinator) reconcileProviders(op *operation) outcome {
	live := c.liveOutcome(op.ctx)
	replayed, err := c.driver.ReconcileProviders(op.ctx, *op.before)
	if err == nil {
		desired := copyDeployment(op.before)
		maps.Copy(desired.Selections, replayed.AppliedSelections)
		desired.SelectionWarnings = replayed.Warnings
		var actual *Deployment
		changed := make([]string, 0, len(replayed.AppliedSelections))
		for group := range replayed.AppliedSelections {
			changed = append(changed, group)
		}
		if actual, err = c.confirmChanged(op.ctx, desired, changed); err == nil {
			return live(actual)
		}
	}
	return c.settleSelection(op, live, makeFault("ProviderReconcileFailed", op.request.Command, err))
}

// syncPending settles every pending selection it can, in any profile.
func (c *Coordinator) syncPending(op *operation) outcome {
	res := outcome{status: Idle, resources: c.readState().Resources, capabilities: c.capabilities(op.ctx)}
	if op.before != nil {
		res = c.liveOutcome(op.ctx)(copyDeployment(op.before))
	}
	res.pendingDrop = c.settlePending(op.ctx, c.readState().PendingSelectionSync, 0)
	return res
}

// settlePending applies the pending selections of profile, or of every
// profile for 0, and returns the keys that settled. A failed write or an
// order that cannot be decided stays pending.
func (c *Coordinator) settlePending(ctx context.Context, pending map[string]PendingSelectionEntry, profile int64) []string {
	var settled []string
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		entry := pending[key]
		if profile != 0 && entry.ProfileID != profile {
			continue
		}
		if status, err := c.persister.ApplyPending(ctx, entry); err == nil && status != PendingUnresolved {
			settled = append(settled, key)
		}
	}
	return settled
}

// syncProfilePending settles profile's pending selections before it is
// compiled, and commits their removal like the desired deployment.
func (c *Coordinator) syncProfilePending(op *operation, profile int64) error {
	settled := c.settlePending(op.ctx, c.readState().PendingSelectionSync, profile)
	if len(settled) == 0 {
		return nil
	}
	if err := c.enter(op.ctx); err != nil {
		return err
	}
	defer c.leave()
	s := c.readState()
	for _, key := range settled {
		delete(s.PendingSelectionSync, key)
	}
	if err := c.save(op.ctx, s); err != nil {
		return err
	}
	c.mu.Lock()
	c.state = s
	c.mu.Unlock()
	return nil
}
