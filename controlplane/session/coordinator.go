package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	Idle       = "Idle"
	Active     = "Active"
	Recovering = "Recovering"
	Degraded   = "Degraded"
	Accepted   = "Accepted"
	Succeeded  = "Succeeded"
	Failed     = "Failed"

	historyLimit = 128
	eventLimit   = 64
	// commandLimit covers the 180s provider budget and 60s to check, replay
	// and take over.
	commandLimit = 240 * time.Second

	durable  = "durable"
	volatile = "volatile"
	unknown  = "unknown"
)

type operation struct {
	request     Request
	generation  Counter
	before      *Deployment
	ctx         context.Context
	stopCtx     context.Context
	endDeadline context.CancelFunc
	cancel      context.CancelFunc
	done        chan struct{}
}

// Coordinator serializes durable decisions while a single worker owns the
// engine. The gate orders disk commits, and mu protects only published memory.
type Coordinator struct {
	storage           Storage
	driver            EngineAdapter
	capture           CaptureAdapter
	privileged        PrivilegedAdapter
	epoch             func(context.Context) (int64, error)
	planner           Planner
	privilegedPlanner PrivilegedPlanner
	persister         SelectionPersister
	instance          string

	gate              chan struct{}
	running, stopNext *operation
	reconcileWanted   bool
	reconciling       chan struct{}
	draining          bool
	closing           chan struct{}
	closeErr          error

	mu           sync.RWMutex
	state        State
	seq          Counter
	events       []Event
	journalFault *Fault
	onDeploy     func(context.Context, int64)
}

// SetOnDeploy registers an optional hook called when a start or switch
// deployment is confirmed active. Call before serving.
func (c *Coordinator) SetOnDeploy(fn func(context.Context, int64)) {
	c.mu.Lock()
	c.onDeploy = fn
	c.mu.Unlock()
}

func (c *Coordinator) notifyDeploy(ctx context.Context, profileID int64) {
	c.mu.RLock()
	fn := c.onDeploy
	c.mu.RUnlock()
	if fn != nil && profileID > 0 {
		fn(ctx, profileID)
	}
}

// Open loads a journal and reconciles interrupted operations before admitting
// new requests. A restart never creates a deployment from old catalog data,
// but it settles the confirmed selections the last instance could not save.
//
// captureAdapter and privilegedAdapter (such as Windows mimox-svc) are
// optional. A nil privilegedAdapter keeps all privileged fields omitted from
// snapshots and capabilities; otherwise plan is required.
func Open(ctx context.Context, storage Storage, driver EngineAdapter, epoch func(context.Context) (int64, error), planner Planner, persister SelectionPersister, captureAdapter CaptureAdapter, privilegedAdapter PrivilegedAdapter, plan PrivilegedPlanner) (*Coordinator, error) {
	if storage == nil || driver == nil || epoch == nil || planner == nil || persister == nil || privilegedAdapter != nil && plan == nil {
		return nil, errors.New("session dependencies are required")
	}
	state, err := storage.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load session journal: %w", err)
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	c := &Coordinator{storage: storage, driver: driver, capture: captureAdapter, privileged: privilegedAdapter, privilegedPlanner: plan, epoch: epoch, planner: planner, persister: persister, instance: hex.EncodeToString(id[:]), gate: make(chan struct{}, 1)}
	resanitize(&state)
	// A first start has no journal: nothing runs yet.
	if state.Resources.Core.Observed == "" {
		state.Resources.Core = coreOff()
	}
	if state.Status == "" {
		state.Status = Idle
	}
	state.Capabilities = c.capabilities(ctx)
	// Release privileged capture and system proxy before the engine they point at.
	priv, privErr := c.releasePrivileged(ctx)
	state.Resources.Privileged = priv
	privReleased := c.privilegedSettled(priv, privErr, nil, nil)
	proxy, proxyErr := c.releaseCapture(ctx)
	state.Resources.Capture = proxy
	proxyReleased := proxyErr == nil && resourceReleased(proxy)
	suspects := startupSuspects(state)
	if len(suspects) > 0 || state.Status != Idle || state.Resources.Core.Observed != ResourceOff || !proxyReleased || !privReleased {
		core, engineErr := c.releaseEngine(ctx, suspects, "startup")
		state.Resources.Core = core
		state.Status, state.Fault, state.Active, state.Cleanup, state.PrivilegedIntent = Idle, nil, nil, nil, nil
		if engineErr != nil {
			state.Cleanup = suspects
		}
		if engineErr != nil || !proxyReleased || !privReleased {
			var privFail error
			if !privReleased {
				privFail = errors.New(privilegedFailure(priv, privErr, "startup").Message)
			}
			var proxyFail error
			if !proxyReleased {
				proxyFail = proxyFailure(proxy, proxyErr)
			}
			state.Status, state.Fault = Degraded, makeFault("StartupCleanupFailed", "startup", errors.Join(engineErr, proxyFail, privFail))
		}
		for i := range state.Records {
			r := &state.Records[i]
			if r.Receipt.Status == Accepted {
				r.Receipt.Status, r.Receipt.Active, r.Receipt.Durability = Failed, nil, unknown
				r.Receipt.Failure = makeFault("Interrupted", "startup", errors.New("operation did not finish in the previous instance"))
				r.Receipt.RecoveryFailure = state.Fault
			}
		}
	}
	// Settle every pending choice the catalog can take now; the rest wait
	// for the next start of their profile or the next restart.
	for _, key := range slices.Sorted(maps.Keys(state.PendingSelectionSync)) {
		if _, err := c.settleEntry(ctx, state.PendingSelectionSync[key]); err == nil {
			delete(state.PendingSelectionSync, key)
		}
	}
	if err := storage.Save(ctx, state); err != nil {
		return nil, fmt.Errorf("persist reconciled session: %w", err)
	}
	c.state = state
	return c, nil
}

func startupSuspects(s State) []Deployment {
	known := map[string]bool{}
	out := []Deployment{}
	add := func(d *Deployment) {
		if d != nil && !known[d.ID] {
			known[d.ID] = true
			out = append(out, *d)
		}
	}
	add(s.Active)
	for i := range s.Cleanup {
		add(&s.Cleanup[i])
	}
	for _, r := range s.Records {
		if r.Receipt.Status == Accepted {
			add(r.Before)
			add(r.Desired)
		}
	}
	return out
}

func (c *Coordinator) enter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *Coordinator) leave() { <-c.gate }

func (c *Coordinator) readState() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.state
	s.Cleanup = slices.Clone(s.Cleanup)
	s.Records = slices.Clone(s.Records)
	s.Capabilities = cloneCapabilities(s.Capabilities)
	s.Resources = cloneResources(s.Resources)
	s.PrivilegedIntent = clonePrivilegedIntent(s.PrivilegedIntent)
	s.PendingSelectionSync = maps.Clone(s.PendingSelectionSync)
	if s.Reconnect != nil {
		intent := *s.Reconnect
		s.Reconnect = &intent
	}
	return s
}

// ReconnectIntent returns the session to start again after a restart, if
// the user left one running.
func (c *Coordinator) ReconnectIntent() *ReconnectIntent {
	return c.readState().Reconnect
}

func (c *Coordinator) snapshotLocked(epoch Counter) Snapshot {
	s := Snapshot{InstanceID: c.instance, EventSeq: c.seq, Generation: c.state.Generation, CatalogEpoch: epoch, Status: c.state.Status, Active: view(c.state.Active), Fault: cloneFault(c.state.Fault), Capabilities: cloneCapabilities(c.state.Capabilities), Resources: cloneResources(c.state.Resources),
		BlockedPrograms: blockedPrograms(c.state.PrivilegedIntent, c.state.Active)}
	if c.journalFault != nil {
		s.Status, s.Fault = Degraded, cloneFault(c.journalFault)
	}
	for _, r := range slices.Backward(c.state.Records) {
		if r.Receipt.Status == Accepted {
			s.Operation = cloneReceipt(&r.Receipt)
			break
		}
	}
	return s
}

func (c *Coordinator) publish(state State, epoch Counter, r *Receipt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = state
	c.journalFault = nil
	if c.seq < math.MaxInt64 {
		c.seq++
	}
	event := Event{Snapshot: c.snapshotLocked(epoch), Receipt: cloneReceipt(r)}
	c.events = append(c.events, event)
	if len(c.events) > eventLimit {
		c.events = slices.Clone(c.events[len(c.events)-eventLimit:])
	}
}

func (c *Coordinator) save(ctx context.Context, s State) error {
	if err := c.storage.Save(ctx, s); err != nil {
		return fmt.Errorf("commit session journal: %w", err)
	}
	return nil
}

// Inspect returns the latest verified deployment and event cursor.
func (c *Coordinator) Inspect(ctx context.Context) (Snapshot, error) {
	epoch, err := c.epoch(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	c.recheck(ctx, Counter(epoch))
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snapshotLocked(Counter(epoch)), nil
}

// Reconcile observes the engine and capture outside of a client command and
// commits any drift immediately (such as an Android VPN revocation). If a
// command is currently executing, a follow-up reconcile runs when it finishes.
func (c *Coordinator) Reconcile(ctx context.Context) error {
	epoch, err := c.epoch(ctx)
	if err != nil {
		return err
	}
	if err := c.enter(ctx); err != nil {
		return err
	}
	busy := c.running != nil || c.draining
	if c.running != nil && !c.draining {
		c.reconcileWanted = true
	}
	c.leave()
	if busy {
		return nil
	}
	c.recheck(ctx, Counter(epoch))
	return nil
}

// observeStage marks what only a read outside a command found: the next good
// read clears it.
const observeStage = "inspect"

func (c *Coordinator) recheck(ctx context.Context, epoch Counter) {
	// Start the observation under the same gate ordering, but leave before I/O.
	if err := c.enter(ctx); err != nil {
		return
	}
	initial := c.readState()
	idle := c.running == nil && !c.draining
	c.leave()
	if !idle {
		return
	}

	var (
		obs       Observation
		engineErr error
		coreLost  bool
	)
	effectiveDep := copyDeployment(initial.Active)
	if initial.Active != nil {
		obs, engineErr = c.driver.Observe(ctx)
		if engineErr != nil || !obs.Running || obs.DeploymentID != initial.Active.ID {
			coreLost = true
			if engineErr == nil && !obs.Running {
				effectiveDep = nil
			}
		}
	}

	requested := initial.Resources.Capture.Requested
	var (
		fact       ResourceFact
		captureErr error
	)
	if c.capture != nil {
		fact, captureErr = c.capture.Observe(ctx, effectiveDep, requested)
		if captureErr != nil && fact.Reason == nil {
			fact.Reason = &ResourceReason{Code: "ObserveFailed", Stage: "observe", Message: "system proxy state could not be verified"}
			fact.Observed, fact.Owner = ResourceUnknown, OwnerUnknown
		}
		fact.Requested = requested
	}

	var (
		privFact *ResourceFact
		privErr  error
		privCaps *PrivilegedCapabilities
	)
	if c.privileged != nil {
		p := c.privileged.Capabilities(ctx)
		privCaps = &p
		observed, err := c.privileged.Observe(ctx, effectiveDep, initial.PrivilegedIntent)
		privErr = err
		if privErr != nil && observed.Reason == nil {
			observed.Reason = &ResourceReason{Code: "ObserveFailed", Stage: privilegedStage, Message: "privileged capture state could not be verified"}
			observed.Observed, observed.Owner = ResourceUnknown, OwnerUnknown
		}
		observed.Requested = privilegedWanted(initial.PrivilegedIntent)
		privFact = &observed
	}

	if err := c.enter(ctx); err != nil {
		return
	}
	defer c.leave()
	current := c.readState()
	if c.running != nil || c.draining || current.Generation != initial.Generation ||
		(current.Active == nil) != (initial.Active == nil) ||
		(current.Active != nil && current.Active.ID != initial.Active.ID) ||
		current.Resources.Capture.Requested != requested ||
		!reflect.DeepEqual(current.PrivilegedIntent, initial.PrivilegedIntent) {
		return
	}

	next := current
	settled := !coreLost
	// found marks a fault of this read. One that replaces the fault of a
	// command, or of a core that ended, keeps its stage: no read clears it.
	found := func(fault *Fault) *Fault {
		fault.Stage = observeStage
		if next.Fault != nil {
			fault.Stage = next.Fault.Stage
		}
		return fault
	}
	if reason := current.Resources.Core.Reason; next.Active != nil && !coreLost && reason != nil && reason.Stage == observeStage {
		next.Resources.Core = coreOn()
	}
	if coreLost && next.Active != nil {
		next.Status = Degraded
		fault := makeFault("ObservationFailed", "engine", errors.Join(engineErr, errors.New("active deployment no longer observable")))
		if engineErr != nil || obs.Running {
			next.Fault = found(fault)
			next.Resources.Core = coreUnknown(observeStage, errors.Join(engineErr, errors.New("active deployment is not confirmed")))
		} else {
			next.Active, next.Fault = nil, fault
			next.Resources.Core = coreOff()
		}
	}
	if c.capture != nil {
		next.Capabilities.CaptureSupported = c.capture.Capabilities().CaptureSupported
		next.Resources.Capture = fact
		unsupported := fact.Reason != nil && fact.Reason.Code == "Unsupported"
		bad := !c.proxySettled(fact, captureErr, requested, next.Active) || fact.Reason != nil && !unsupported
		settled = settled && !bad
		if bad && next.Status != Recovering {
			next.Status = Degraded
			if next.Fault == nil || fact.Reason != nil || captureErr != nil {
				next.Fault = found(captureFailure(fact, captureErr, observeStage))
			}
		}
	}
	if c.privileged != nil {
		next.Capabilities.Privileged = privCaps
		next.Resources.Privileged = privFact
		informational := privFact.Reason != nil && privilegedInformationalReason(privFact.Reason.Code)
		bad := !c.privilegedSettled(privFact, privErr, current.PrivilegedIntent, next.Active) ||
			(privFact.Reason != nil && !informational)
		settled = settled && !bad
		if bad && next.Status != Recovering {
			next.Status = Degraded
			if next.Fault == nil || privFact.Reason != nil || privErr != nil {
				next.Fault = found(privilegedFailure(privFact, privErr, observeStage))
			}
		}
	}
	if settled && next.Status == Degraded && next.Fault != nil && next.Fault.Stage == observeStage {
		next.Status, next.Fault = Active, nil
		if next.Active == nil {
			next.Status = Idle
		}
	}
	if reflect.DeepEqual(current.Resources, next.Resources) && current.Status == next.Status &&
		reflect.DeepEqual(current.Fault, next.Fault) && reflect.DeepEqual(current.Capabilities, next.Capabilities) &&
		(current.Active == nil) == (next.Active == nil) {
		return
	}
	if err := c.save(ctx, next); err != nil {
		c.setJournalFault(err)
		return
	}
	c.publish(next, epoch, nil)
}

// Submit durably admits a command, then schedules its engine work. Replays
// are matched before generation admission and never call the planner or engine.
func (c *Coordinator) Submit(ctx context.Context, r Request) (Receipt, error) {
	if err := validateRequest(r); err != nil {
		return Receipt{}, err
	}
	digest, err := requestDigest(r)
	if err != nil {
		return Receipt{}, err
	}
	if err := c.enter(ctx); err != nil {
		return Receipt{}, err
	}
	defer c.leave()
	epoch, err := c.epoch(ctx)
	if err != nil {
		return Receipt{}, err
	}
	if Counter(epoch) != r.CatalogEpoch {
		return Receipt{}, reject("StaleEpoch", "catalog epoch changed")
	}
	s := c.readState()
	if index := recordIndex(s, r.ClientID, r.RequestID, r.CatalogEpoch); index >= 0 {
		found := s.Records[index]
		if found.Digest != digest {
			return Receipt{}, reject("IdConflict", "request ID was already used with different content")
		}
		return *cloneReceipt(&found.Receipt), nil
	}
	if c.draining {
		return Receipt{}, reject("Draining", "daemon is shutting down")
	}
	if r.Command != "stop" && r.Command != "repairSystemProxy" {
		c.mu.RLock()
		journalFailed := c.journalFault != nil
		c.mu.RUnlock()
		engineUnconfirmed := s.Active == nil && (s.Resources.Core.Observed != ResourceOff || s.Resources.Core.Owner != OwnerNone)
		if journalFailed || len(s.Cleanup) > 0 || engineUnconfirmed {
			return Receipt{}, reject("CleanupRequired", "stop and verify the previous owned resources before starting another operation")
		}
	}
	if r.ExpectedGeneration != s.Generation {
		return Receipt{}, reject("StaleGeneration", "session generation changed")
	}
	if c.running != nil && (r.Command != "stop" || c.stopNext != nil || c.running.request.Command == "stop") {
		return Receipt{}, reject("Busy", "a session command is executing")
	}
	if (r.Command == "switch" || r.Command == "select" || r.Command == "unpin" || r.Command == "reconcile_providers" || r.Command == "setSystemProxy") && s.Active == nil {
		return Receipt{}, reject("InvalidState", "no verified deployment")
	}
	if r.Command == "setSystemProxy" && !*r.Payload.Capture && c.captureCoupled() {
		return Receipt{}, reject("UnsupportedOperation", "this capture cannot be turned off apart from the engine; stop the session instead")
	}
	if r.Command == "set_privileged" && s.Active == nil && r.Payload.Privileged.Mode != PrivilegedOff {
		return Receipt{}, reject("InvalidState", "no verified deployment")
	}
	if r.Command == "start" && s.Active != nil {
		return Receipt{}, reject("InvalidState", "a deployment is already active")
	}
	if s.Generation == math.MaxInt64 {
		return Receipt{}, reject("GenerationExhausted", "session generation limit reached")
	}
	s.Generation++
	s.Status, s.Fault = Recovering, nil
	receipt := Receipt{ClientID: r.ClientID, RequestID: r.RequestID, Command: r.Command, Status: Accepted,
		Generation: s.Generation, CatalogEpoch: r.CatalogEpoch, Active: view(s.Active), Capabilities: s.Capabilities, Resources: cloneResources(s.Resources)}
	s.Records = append(s.Records, Record{Digest: digest, Receipt: receipt, Before: copyDeployment(s.Active)})
	s.Records = trimRecords(s.Records)
	if err := c.save(ctx, s); err != nil {
		return Receipt{}, err
	}
	c.publish(s, r.CatalogEpoch, &receipt)
	stopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	runCtx, endDeadline := context.WithTimeout(stopCtx, commandLimit)
	op := &operation{request: r, generation: s.Generation, before: copyDeployment(s.Active), ctx: runCtx, stopCtx: stopCtx, endDeadline: endDeadline, cancel: cancel, done: make(chan struct{})}
	if c.running == nil {
		c.running = op
		go c.run(op)
	} else {
		c.stopNext = op
		c.running.cancel()
	}
	return *cloneReceipt(&receipt), nil
}

// LastDeploymentFailure survives a clean rollback and daemon restart. The
// message may be sensitive and must never be copied into a diagnostic report.
func (c *Coordinator) LastDeploymentFailure() *Fault {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for i := len(c.state.Records) - 1; i >= 0; i-- {
		r := c.state.Records[i].Receipt
		if (r.Command == "start" || r.Command == "switch") && r.Failure != nil {
			return cloneFault(r.Failure)
		}
	}
	return nil
}

func trimRecords(records []Record) []Record {
	for len(records) > historyLimit {
		i := slices.IndexFunc(records, func(r Record) bool { return r.Receipt.Status != Accepted })
		if i < 0 {
			break
		}
		records = slices.Delete(records, i, i+1)
	}
	return records
}

// Result returns one durable receipt in its catalog epoch.
func (c *Coordinator) Result(ctx context.Context, clientID, requestID string, epoch Counter) (Receipt, error) {
	actual, err := c.epoch(ctx)
	if err != nil {
		return Receipt{}, err
	}
	if Counter(actual) != epoch {
		return Receipt{}, reject("StaleEpoch", "catalog epoch changed")
	}
	s := c.readState()
	i := recordIndex(s, clientID, requestID, epoch)
	if i < 0 {
		return Receipt{}, reject("NotFound", "receipt is not retained")
	}
	return *cloneReceipt(&s.Records[i].Receipt), nil
}

func recordIndex(s State, client, request string, epoch Counter) int {
	return slices.IndexFunc(s.Records, func(r Record) bool {
		x := r.Receipt
		return x.ClientID == client && x.RequestID == request && x.CatalogEpoch == epoch
	})
}

// Watch returns retained events immediately after the requested cursor.
func (c *Coordinator) Watch(ctx context.Context, after Cursor) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if after.InstanceID != c.instance || after.EventSeq < 0 || after.EventSeq > c.seq ||
		(len(c.events) > 0 && after.EventSeq < c.events[0].EventSeq-1) {
		return nil, reject("SnapshotRequired", "watch cursor is outside the retained event window")
	}
	out := []Event{}
	for _, e := range c.events {
		if e.EventSeq > after.EventSeq {
			out = append(out, cloneEvent(e))
		}
	}
	return out, nil
}

func (c *Coordinator) setJournalFault(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.journalFault = makeFault("JournalFailed", "persist", err)
}

func validateRequest(r Request) error {
	if strings.TrimSpace(r.ClientID) == "" || strings.TrimSpace(r.RequestID) == "" || len(r.ClientID) > 128 || len(r.RequestID) > 128 ||
		r.CatalogEpoch < 0 || r.ExpectedGeneration < 0 {
		return reject("InvalidRequest", "invalid command envelope")
	}
	p := r.Payload
	if p.Path && r.Command != "select" {
		return reject("InvalidRequest", "only select walks a path")
	}
	switch r.Command {
	case "start", "switch":
		if p.ProfileID <= 0 || p.Group != "" || p.Member != "" || p.Action != "" {
			return reject("InvalidRequest", "this command requires a profile ID")
		}
		if err := validatePrivilegedChoice(p.Privileged); err != nil {
			return err
		}
	case "select":
		if p.ProfileID != 0 || p.Capture != nil || p.Privileged != nil || p.Action != "" || strings.TrimSpace(p.Group) == "" || strings.TrimSpace(p.Member) == "" || len(p.Group) > 1024 || len(p.Member) > 1024 {
			return reject("InvalidRequest", "select requires a group and member")
		}
	case "unpin":
		if p.ProfileID != 0 || p.Capture != nil || p.Privileged != nil || p.Action != "" || p.Member != "" || strings.TrimSpace(p.Group) == "" || len(p.Group) > 1024 {
			return reject("InvalidRequest", "unpin requires only a group")
		}
	case "setSystemProxy":
		if p.ProfileID != 0 || p.Group != "" || p.Member != "" || p.Capture == nil || p.Privileged != nil || p.Action != "" {
			return reject("InvalidRequest", "setSystemProxy requires a systemProxy boolean")
		}
	case "set_privileged":
		if p.ProfileID != 0 || p.Group != "" || p.Member != "" || p.Capture != nil || p.Action != "" || p.Privileged == nil {
			return reject("InvalidRequest", "set_privileged requires a privileged payload")
		}
		if err := validatePrivilegedChoice(p.Privileged); err != nil {
			return err
		}
	case "repairSystemProxy":
		if p.ProfileID != 0 || p.Group != "" || p.Member != "" || p.Capture != nil || p.Privileged != nil || (p.Action != "restoreOriginal" && p.Action != "keepCurrent") {
			return reject("InvalidRequest", "repairSystemProxy requires restoreOriginal or keepCurrent")
		}
	case "stop", "reconcile_providers":
		if p != (Payload{}) {
			return reject("InvalidRequest", r.Command+" has no payload")
		}
	default:
		return reject("InvalidRequest", "unknown session command")
	}
	return nil
}

func requestDigest(r Request) (string, error) {
	b, err := json.Marshal(struct {
		Command            string
		Payload            Payload
		ExpectedGeneration Counter
	}{r.Command, r.Payload, r.ExpectedGeneration})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(b)
	return hex.EncodeToString(digest[:]), nil
}

func reject(code, text string) *ProtocolError { return &ProtocolError{Code: code, Message: text} }
func makeFault(code, stage string, err error) *Fault {
	if err == nil {
		return nil
	}
	// Every fault reaches receipts, the journal and the API: whatever
	// wrapped the error, no credential it echoes goes further.
	return &Fault{Code: code, Stage: stage, Message: Clip(SanitizeEngineMessage(err.Error()), 2048), Reason: ReasonOf(err)}
}

func view(d *Deployment) *DeploymentView {
	if d == nil {
		return nil
	}
	members := make(map[string]string, len(d.Selections))
	for group, intent := range d.Selections {
		members[group] = intent.Member
	}
	return &DeploymentView{ID: d.ID, PlanID: d.PlanID, ProfileID: Counter(d.ProfileID), AutoGroup: d.AutoGroup, HonorsBinding: d.HonorsBinding, MixedPort: d.MixedPort, LANAddress: d.LANAddress, XrayActive: d.XrayPath != "",
		Selections: members, SelectionWarnings: append(cloneWarnings(d.CompileWarnings), cloneWarnings(d.SelectionWarnings)...)}
}

func copyDeployment(d *Deployment) *Deployment {
	if d == nil {
		return nil
	}
	copy := *d
	copy.Selections = maps.Clone(d.Selections)
	copy.SelectionWarnings = cloneWarnings(d.SelectionWarnings)
	copy.CompileWarnings = cloneWarnings(d.CompileWarnings)
	copy.Bindings = maps.Clone(d.Bindings)
	copy.GroupOrder = slices.Clone(d.GroupOrder)
	copy.GroupPorts = maps.Clone(d.GroupPorts)
	copy.Identity = DeploymentIdentity{NodeIDByName: maps.Clone(d.Identity.NodeIDByName), Providers: maps.Clone(d.Identity.Providers)}
	if d.Identity.GroupProviders != nil {
		copy.Identity.GroupProviders = make(map[string][]string, len(d.Identity.GroupProviders))
		for group, names := range d.Identity.GroupProviders {
			copy.Identity.GroupProviders[group] = slices.Clone(names)
		}
	}
	return &copy
}

func cloneWarnings(in []SelectionWarning) []SelectionWarning {
	out := slices.Clone(in)
	for i := range out {
		out[i].PendingProviders = slices.Clone(out[i].PendingProviders)
	}
	return out
}

func cloneFault(f *Fault) *Fault {
	if f == nil {
		return nil
	}
	copy := *f
	return &copy
}

func cloneView(d *DeploymentView) *DeploymentView {
	if d == nil {
		return nil
	}
	copy := *d
	copy.Selections = maps.Clone(d.Selections)
	copy.SelectionWarnings = cloneWarnings(d.SelectionWarnings)
	return &copy
}

func cloneReceipt(r *Receipt) *Receipt {
	if r == nil {
		return nil
	}
	copy := *r
	copy.Active = cloneView(r.Active)
	copy.Capabilities = cloneCapabilities(r.Capabilities)
	copy.Resources = cloneResources(r.Resources)
	copy.Failure = cloneFault(r.Failure)
	copy.RecoveryFailure = cloneFault(r.RecoveryFailure)
	return &copy
}

func cloneEvent(e Event) Event {
	e.Active = cloneView(e.Active)
	e.Capabilities = cloneCapabilities(e.Capabilities)
	e.Resources = cloneResources(e.Resources)
	e.Fault = cloneFault(e.Fault)
	e.Operation = cloneReceipt(e.Operation)
	e.Receipt = cloneReceipt(e.Receipt)
	return e
}
