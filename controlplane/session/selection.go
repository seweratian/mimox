package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/seweratian/mimox/controlplane/selectpath"
)

// providerTimeout bounds the provider read a runtime selection makes to
// tell which provider a chosen proxy came from.
const providerTimeout = 2 * time.Second

// observedIntents is what a running engine replays for each group: a
// Selector's current member and a URLTest or Fallback pin. A member the
// engine shows keeps the runtime identity of the first of chosen that chose
// that same member, so a later replay still checks its provider; the engine
// alone decides the member and Fixed.
func observedIntents(obs Observation, chosen ...map[string]SelectionIntent) map[string]SelectionIntent {
	out := map[string]SelectionIntent{}
	for name, g := range obs.Groups {
		var shown SelectionIntent
		switch {
		case g.Type == "Selector" && g.Now != "":
			shown = SelectionIntent{Member: g.Now}
		case (g.Type == "URLTest" || g.Type == "Fallback") && g.Fixed != "":
			shown = SelectionIntent{Member: g.Fixed, Fixed: true}
		default:
			continue
		}
		for _, m := range chosen {
			if want, ok := m[name]; ok && want.Member == shown.Member {
				shown.Runtime, shown.Provider = want.Runtime, want.Provider
				break
			}
		}
		out[name] = shown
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

// persistFailure names a failed catalog write: only one the catalog did not
// refuse for good is worth keeping for a retry.
func persistFailure(err error) (code string, retry bool) {
	switch {
	case errors.Is(err, ErrEpochMismatch):
		return "StaleEpoch", false
	case errors.Is(err, ErrSelectionRejected):
		return "SelectionNotSaved", false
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

// selectionSteps validates a select or unpin against what the engine runs
// and returns the groups to set, innermost first. A path select walks the
// Selector, URLTest and Fallback groups from the named group down to the
// member; any other command names one group.
func selectionSteps(obs Observation, req Request) ([]selectpath.Step, string, error) {
	group, member := req.Payload.Group, req.Payload.Member
	unpin := req.Command == "unpin"
	g, ok := obs.Groups[group]
	switch {
	case !ok:
		return nil, "GroupMissing", fmt.Errorf("group %q is not running", group)
	case unpin && g.Type != "URLTest" && g.Type != "Fallback",
		!unpin && g.Type != "Selector" && g.Type != "URLTest" && g.Type != "Fallback":
		return nil, "UnsupportedGroupAction", fmt.Errorf("a %s group cannot be changed by %s", g.Type, req.Command)
	case unpin:
		return []selectpath.Step{{Group: group, Member: ""}}, "", nil
	case !req.Payload.Path:
		if !slices.Contains(g.All, member) {
			return nil, "MemberMissing", fmt.Errorf("group %q has no member %q", group, member)
		}
		return []selectpath.Step{{Group: group, Member: member}}, "", nil
	}
	members := map[string][]string{}
	for name, og := range obs.Groups {
		if og.Type == "Selector" || og.Type == "URLTest" || og.Type == "Fallback" {
			members[name] = og.All
		}
	}
	steps, found := selectpath.Shortest(members, group, member)
	if !found {
		return nil, "NotReachable", fmt.Errorf("%q cannot be reached from group %q", member, group)
	}
	return steps, "", nil
}

// runtimeSelection sets or unpins groups on the running engine, one group
// at a time: it settles the group's pending choice, changes the group,
// confirms what the engine shows and saves the choice before it moves to
// the next group. A group that cannot be settled or switched stops it
// there; the groups it already changed stay changed and are reported, since
// the engine runs them. A failed save is reported but does not stop it.
func (c *Coordinator) runtimeSelection(op *operation) outcome {
	req := op.request
	unpin := req.Command == "unpin"
	live := c.liveOutcome(op.ctx)
	var changed []string
	var pending []PendingSelectionEntry
	carry := func(res outcome) outcome {
		res.changed, res.pendingPut = changed, pending
		return res
	}

	obs, err := c.driver.Observe(op.ctx)
	if err == nil && (!obs.Running || obs.DeploymentID != op.before.ID) {
		err = errors.New("required deployment is not observable")
	}
	if err != nil {
		return c.settleSelection(op, live, nil, makeFault("SelectionFailed", req.Command, err))
	}
	current := copyDeployment(op.before)
	steps, code, err := selectionSteps(obs, req)
	if err != nil {
		res := live(current)
		res.failure = makeFault(code, req.Command, err)
		return res
	}
	var persistFault *Fault
	for _, step := range steps {
		g := obs.Groups[step.Group]
		intent := SelectionIntent{Member: step.Member, Fixed: g.Type != "Selector"}
		if unpin {
			intent = SelectionIntent{}
		}
		// A group with a pending choice is set and saved even when the engine
		// already shows this one, so the pending choice cannot outlive it.
		_, pendingChoice := c.readState().PendingSelectionSync[pendingKey(current.ProfileID, step.Group)]
		if req.Payload.Path && !pendingChoice && confirmed(g, intent) {
			continue // already set, as the 1.0.15 globe left it
		}
		warning, code, err := c.settleGroup(op.ctx, current.ProfileID, step.Group, req.CatalogEpoch)
		if err != nil {
			res := live(current)
			res.failure = makeFault(code, req.Command, err)
			return carry(res)
		}
		var sources []string
		var member json.RawMessage
		if unpin {
			err = c.driver.Unpin(op.ctx, step.Group)
		} else {
			sources = c.providerSources(op.ctx, *current, step)
			// The choice keeps the identity it is saved with, so a replay
			// from the journal checks a runtime proxy's provider as a
			// replay from the catalog does.
			if member, intent.Runtime, err = c.persister.Member(*current, step.Group, step.Member, sources); err != nil {
				res := live(current)
				res.failure = makeFault("SelectionNotSaved", req.Command, err)
				return carry(res)
			}
			if intent.Runtime && len(sources) == 1 {
				intent.Provider = sources[0]
			}
			err = c.driver.Select(op.ctx, step.Group, step.Member)
		}
		desired := copyDeployment(current)
		desired.Selections[step.Group] = intent
		desired.SelectionWarnings = withoutGroup(desired.SelectionWarnings, step.Group)
		desired.CompileWarnings = withoutGroup(desired.CompileWarnings, step.Group)
		if warning != nil {
			desired.SelectionWarnings = append(desired.SelectionWarnings, *warning)
		}
		if len(sources) > 1 {
			// Saved without a provider; the next deployment reports it stale.
			desired.SelectionWarnings = append(desired.SelectionWarnings, intent.Warning(step.Group, "AmbiguousRuntimeMember", "ambiguous"))
		}
		// A Fallback select may time out after the engine applied it: what the
		// engine shows decides, and the request error only explains a mismatch.
		selected, confirmErr := c.confirmChanged(op.ctx, desired, []string{step.Group})
		if confirmErr != nil {
			return carry(c.settleSelection(op, live, desired, makeFault("SelectionFailed", req.Command, errors.Join(err, confirmErr))))
		}
		current = selected
		changed = append(changed, step.Group)
		if entry, fault := c.persistStep(op.ctx, current, step.Group, intent, member, req.CatalogEpoch, unpin); entry != nil || fault != nil {
			if entry != nil {
				pending = append(pending, *entry)
			}
			if persistFault == nil {
				persistFault = fault
			}
		}
	}
	res := live(current)
	res.failure = persistFault
	return carry(res)
}

// persistStep saves one confirmed group change. A write the catalog may
// still take later is returned as a pending entry; one it refused for good
// is only reported.
func (c *Coordinator) persistStep(ctx context.Context, dep *Deployment, group string, intent SelectionIntent, member json.RawMessage, epoch Counter, unpin bool) (*PendingSelectionEntry, *Fault) {
	err := c.persister.Write(ctx, dep.ProfileID, group, epoch, member, intent.Fixed)
	if err == nil {
		return nil, nil
	}
	code, retry := persistFailure(err)
	if !retry {
		return nil, makeFault(code, "persist", err)
	}
	return &PendingSelectionEntry{ProfileID: dep.ProfileID, Group: group, CatalogEpoch: epoch, MemberJSON: member,
		Intent: intent, Delete: unpin, UpdatedAtUnixMs: time.Now().UnixMilli()}, makeFault(code, "persist", err)
}

// providerSources lists the proxy providers of the step's group that hold
// its member, for a member that is neither a node nor a group of dep. It
// decides only once every provider of the group has delivered its members,
// as Replay does: a provider still empty, or a read that fails, leaves the
// source unknown, never unique. Empty always means not loaded: mihomo
// refuses a provider that yields no proxy (adapter/provider/provider.go,
// "file doesn't have any proxy"), as TestPhase3TrimStockEngineEmptyProvider
// shows.
func (c *Coordinator) providerSources(ctx context.Context, dep Deployment, step selectpath.Step) []string {
	providers := dep.Identity.GroupProviders[step.Group]
	if len(providers) == 0 || dep.Identity.NodeIDByName[step.Member] > 0 || slices.Contains(dep.GroupOrder, step.Member) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	loaded, err := c.driver.ProviderMembers(ctx)
	if err != nil {
		return nil
	}
	var sources []string
	for _, provider := range providers {
		if len(loaded[provider]) == 0 {
			return nil
		}
		if slices.Contains(loaded[provider], step.Member) {
			sources = append(sources, provider)
		}
	}
	return sources
}

// settleGroup clears group's pending choice in profileID before a new write
// to the group. The entry is written to the catalog, or dropped when the
// catalog refuses it for good, and only then removed from the journal, so
// a crash at any point keeps the latest confirmed choice. A catalog that
// cannot take it now, or a journal that cannot be saved, refuses the new
// write with both left as they are.
func (c *Coordinator) settleGroup(ctx context.Context, profileID int64, group string, epoch Counter) (*SelectionWarning, string, error) {
	key := pendingKey(profileID, group)
	entry, ok := c.readState().PendingSelectionSync[key]
	if !ok {
		return nil, "", nil
	}
	warning, err := c.settleEntry(ctx, entry)
	if err != nil {
		return nil, "PendingSelectionUnresolved", err
	}
	if err := c.enter(ctx); err != nil {
		return nil, "JournalFailed", err
	}
	defer c.leave()
	if err := c.dropPending(ctx, []string{key}, epoch); err != nil {
		return nil, "JournalFailed", err
	}
	return warning, "", nil
}

// settleEntry writes a pending choice to the catalog. A choice the catalog
// refuses for good, or an entry with no member to store (one an older
// draft journal left), is settled by dropping it, with a warning and a log
// line, since a caller settling at open or before a deployment has no one
// to show the warning to.
func (c *Coordinator) settleEntry(ctx context.Context, e PendingSelectionEntry) (*SelectionWarning, error) {
	discard := func(why string) *SelectionWarning {
		log.Printf("session: dropped the pending choice %q of group %q in profile %d: %s", e.Intent.Member, e.Group, e.ProfileID, why)
		w := e.Intent.Warning(e.Group, "PendingSelectionDiscarded", "selection_rejected")
		return &w
	}
	if !e.Delete && len(e.MemberJSON) == 0 {
		return discard("no member to save"), nil
	}
	member := e.MemberJSON
	if e.Delete {
		member = nil
	}
	err := c.persister.Write(ctx, e.ProfileID, e.Group, e.CatalogEpoch, member, e.Intent.Fixed)
	if err == nil {
		return nil, nil
	}
	if _, retry := persistFailure(err); retry {
		return nil, err
	}
	return discard(err.Error()), nil
}

// settleProfile settles the pending choices of profileID, or of every
// profile for 0, and removes those it settled from the journal. It returns
// the entries the catalog could not take yet; they stay pending.
func (c *Coordinator) settleProfile(ctx context.Context, profileID int64, epoch Counter) ([]PendingSelectionEntry, error) {
	pending := c.readState().PendingSelectionSync
	var settled []string
	var kept []PendingSelectionEntry
	for _, key := range slices.Sorted(maps.Keys(pending)) {
		e := pending[key]
		if profileID != 0 && e.ProfileID != profileID {
			continue
		}
		if _, err := c.settleEntry(ctx, e); err != nil {
			kept = append(kept, e)
			continue
		}
		settled = append(settled, key)
	}
	if len(settled) == 0 {
		return kept, nil
	}
	if err := c.enter(ctx); err != nil {
		return kept, err
	}
	defer c.leave()
	return kept, c.dropPending(ctx, settled, epoch)
}

// dropPending removes settled keys from the journal and publishes it. The
// caller holds the gate. A journal that cannot be saved changes nothing.
func (c *Coordinator) dropPending(ctx context.Context, keys []string, epoch Counter) error {
	s := c.readState()
	for _, key := range keys {
		delete(s.PendingSelectionSync, key)
	}
	if err := c.save(ctx, s); err != nil {
		return err
	}
	c.publish(s, epoch, nil)
	return nil
}

// WritePreference stores a choice for a profile that is not running, or
// deletes it when member is nil. The running profile, and the target of a
// start or switch in progress, change only through a session select. A
// pending choice of the group is settled first; if that fails, nothing is
// written. The caller holds the API gate.
func (c *Coordinator) WritePreference(ctx context.Context, profileID int64, group string, member json.RawMessage, fixed bool) error {
	epoch, err := c.epoch(ctx)
	if err != nil {
		return err
	}
	if err := c.enter(ctx); err != nil {
		return err
	}
	defer c.leave()
	s := c.readState()
	targets := func(op *operation) bool {
		return op != nil && (op.request.Command == "start" || op.request.Command == "switch") && int64(op.request.Payload.ProfileID) == profileID
	}
	if s.Active != nil && s.Active.ProfileID == profileID || targets(c.running) || targets(c.stopNext) {
		return reject("UseSessionSelect", "this profile is running: change its groups with a session select")
	}
	key := pendingKey(profileID, group)
	if e, ok := s.PendingSelectionSync[key]; ok {
		if _, err := c.settleEntry(ctx, e); err != nil {
			return reject("PendingSelectionUnresolved", "an earlier choice for this group could not be saved yet: "+err.Error())
		}
		if err := c.dropPending(ctx, []string{key}, Counter(epoch)); err != nil {
			return reject("JournalFailed", err.Error())
		}
	}
	err = c.persister.Write(ctx, profileID, group, Counter(epoch), member, fixed)
	if _, retry := persistFailure(err); err != nil && retry {
		return reject("CatalogWriteFailed", err.Error())
	}
	return err
}

// settleSelection reports a failed selection or reconcile with what the
// engine actually runs, never with the choice that was asked for. tried,
// when not nil, is what the operation was applying: a member the engine
// shows from it keeps the identity it was chosen with.
func (c *Coordinator) settleSelection(op *operation, live func(*Deployment) outcome, tried *Deployment, failure *Fault) outcome {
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
		var attempted map[string]SelectionIntent
		if tried != nil {
			attempted = tried.Selections
		}
		deployment.Selections = observedIntents(actual, attempted, op.before.Selections)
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
	// A replay that failed still reports the choices it applied before that.
	desired := copyDeployment(op.before)
	maps.Copy(desired.Selections, replayed.AppliedSelections)
	if err == nil {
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
	return c.settleSelection(op, live, desired, makeFault("ProviderReconcileFailed", op.request.Command, err))
}
