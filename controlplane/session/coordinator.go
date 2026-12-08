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
	commandLimit = 2 * time.Minute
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
	storage  Storage
	driver   EngineAdapter
	capture  CaptureAdapter
	epoch    func(context.Context) (int64, error)
	planner  Planner
	instance string

	gate              chan struct{}
	running, stopNext *operation
	draining          bool
	closing           chan struct{}
	closeErr          error

	mu           sync.RWMutex
	state        State
	seq          Counter
	events       []Event
	journalFault *Fault
}

// Open loads a journal and reconciles interrupted operations before admitting
// new requests. A restart never creates a deployment from old catalog data.
func Open(ctx context.Context, storage Storage, driver EngineAdapter, epoch func(context.Context) (int64, error), planner Planner, captures ...CaptureAdapter) (*Coordinator, error) {
	if storage == nil || driver == nil || epoch == nil || planner == nil {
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
	var captureAdapter CaptureAdapter
	if len(captures) > 0 {
		captureAdapter = captures[0]
	}
	c := &Coordinator{storage: storage, driver: driver, capture: captureAdapter, epoch: epoch, planner: planner, instance: hex.EncodeToString(id[:]), gate: make(chan struct{}, 1)}
	if captureAdapter != nil {
		state.Capabilities = captureAdapter.Capabilities()
	} else {
		state.Capabilities = Capabilities{}
	}
	if state.Resources.Core.Observed == "" {
		state.Resources.Core = ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
	}
	if state.Resources.SystemProxy.Observed == "" || state.Resources.SystemProxy.Observed == ResourceUnknown && state.Resources.SystemProxy.Owner == "" {
		state.Resources.SystemProxy = unavailableFact(false)
	}
	var captureErr error
	if captureAdapter != nil {
		state.Resources.SystemProxy, captureErr = captureAdapter.Release(ctx)
		state.Resources.SystemProxy.Requested = false
	}
	if state.Status == "" {
		state.Status = Idle
	}
	suspects := startupSuspects(state)
	captureReleased := resourceReleased(state.Resources.SystemProxy)
	if len(suspects) > 0 || state.Status != Idle || captureErr != nil ||
		!captureReleased || state.Resources.Core.Observed != ResourceOff {
		var engineErr error
		if len(suspects) > 0 {
			cleaner, ok := driver.(StartupCleaner)
			if !ok {
				engineErr = errors.New("adapter cannot prove release of previous deployment")
			} else {
				engineErr = cleaner.CleanupStartup(ctx, suspects)
			}
		}
		engineErr = errors.Join(engineErr, driver.Stop(ctx))
		obs, observeErr := driver.Observe(ctx)
		engineErr = errors.Join(engineErr, observeErr)
		if obs.Running {
			engineErr = errors.Join(engineErr, errors.New("owned processes still running"))
		}
		state.Resources.Core = ResourceFact{Requested: false, Observed: ResourceOff, Owner: OwnerNone}
		if engineErr != nil || obs.Running || observeErr != nil {
			state.Resources.Core = ResourceFact{Requested: true, Observed: ResourceUnknown, Owner: OwnerUnknown,
				Reason: &ResourceReason{Code: "EngineReleaseUnconfirmed", Stage: "startup", Message: "engine release could not be confirmed"}}
		}
		state.Status, state.Fault, state.Active, state.Cleanup = Idle, nil, nil, nil
		if engineErr != nil {
			state.Cleanup = suspects
		}
		if engineErr != nil || captureErr != nil || !captureReleased {
			captureErr = errors.Join(captureErr, func() error {
				if !captureReleased {
					return errors.New("system proxy ownership remains unresolved")
				}
				return nil
			}())
			state.Status, state.Fault = Degraded, makeFault("StartupCleanupFailed", "startup", errors.Join(engineErr, captureErr))
		}
		for i := range state.Records {
			r := &state.Records[i]
			if r.Receipt.Status == Accepted {
				r.Receipt.Status, r.Receipt.Active = Failed, nil
				r.Receipt.Failure = makeFault("Interrupted", "startup", errors.New("operation did not finish in the previous instance"))
				r.Receipt.RecoveryFailure = state.Fault
			}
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
	return s
}

func (c *Coordinator) snapshotLocked(epoch Counter) Snapshot {
	s := Snapshot{InstanceID: c.instance, EventSeq: c.seq, Generation: c.state.Generation, CatalogEpoch: epoch, Status: c.state.Status, Active: view(c.state.Active), Fault: cloneFault(c.state.Fault), Capabilities: c.state.Capabilities, Resources: cloneResources(c.state.Resources)}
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
	c.recheckIdle(ctx, Counter(epoch))
	c.recheckCapture(ctx, Counter(epoch))
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snapshotLocked(Counter(epoch)), nil
}

func (c *Coordinator) recheckIdle(ctx context.Context, epoch Counter) {
	// Start the observation under the same gate ordering, but leave before I/O.
	if err := c.enter(ctx); err != nil {
		return
	}
	initial := c.readState()
	check := c.running == nil && !c.draining && initial.Active != nil
	c.leave()
	if !check {
		return
	}
	obs, err := c.driver.Observe(ctx)
	if err == nil && obs.Running && obs.DeploymentID == initial.Active.ID {
		return
	}
	if en := c.enter(ctx); en != nil {
		return
	}
	defer c.leave()
	now := c.readState()
	if c.running != nil || c.draining || now.Generation != initial.Generation ||
		now.Active == nil || now.Active.ID != initial.Active.ID || now.Status == Degraded {
		return
	}
	now.Status = Degraded
	now.Fault = makeFault("ObservationFailed", "inspect", errors.Join(err, errors.New("active deployment no longer observable")))
	switch {
	case err != nil || obs.Running:
		now.Resources.Core = coreUnknown("inspect", errors.Join(err, errors.New("active deployment is not confirmed")))
	case !obs.Running:
		now.Active = nil
		now.Resources.Core = coreOff()
	}
	if err := c.save(ctx, now); err != nil {
		c.setJournalFault(err)
		return
	}
	c.publish(now, epoch, nil)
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
	if (r.Command == "switch" || r.Command == "select" || r.Command == "setSystemProxy") && s.Active == nil {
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
	switch r.Command {
	case "start", "switch":
		if p.ProfileID <= 0 || p.Group != "" || p.Member != "" || p.Action != "" {
			return reject("InvalidRequest", "this command requires a profile ID")
		}
	case "select":
		if p.ProfileID != 0 || p.SystemProxy != nil || p.Action != "" || strings.TrimSpace(p.Group) == "" || strings.TrimSpace(p.Member) == "" || len(p.Group) > 1024 || len(p.Member) > 1024 {
			return reject("InvalidRequest", "select requires a group and member")
		}
	case "setSystemProxy":
		if p.ProfileID != 0 || p.Group != "" || p.Member != "" || p.SystemProxy == nil || p.Action != "" {
			return reject("InvalidRequest", "setSystemProxy requires a systemProxy boolean")
		}
	case "repairSystemProxy":
		if p.ProfileID != 0 || p.Group != "" || p.Member != "" || p.SystemProxy != nil || (p.Action != "restoreOriginal" && p.Action != "keepCurrent") {
			return reject("InvalidRequest", "repairSystemProxy requires restoreOriginal or keepCurrent")
		}
	case "stop":
		if p != (Payload{}) {
			return reject("InvalidRequest", "stop has no payload")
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
	text := err.Error()
	if len(text) > 2048 {
		text = text[:2048]
	}
	return &Fault{Code: code, Stage: stage, Message: text}
}

func view(d *Deployment) *DeploymentView {
	if d == nil {
		return nil
	}
	return &DeploymentView{ID: d.ID, PlanID: d.PlanID, ProfileID: Counter(d.ProfileID), MixedPort: d.MixedPort, XrayActive: d.XrayPath != "", Selections: maps.Clone(d.Selections)}
}

func copyDeployment(d *Deployment) *Deployment {
	if d == nil {
		return nil
	}
	copy := *d
	copy.Selections = maps.Clone(d.Selections)
	copy.Bindings = maps.Clone(d.Bindings)
	return &copy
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
	return &copy
}

func cloneReceipt(r *Receipt) *Receipt {
	if r == nil {
		return nil
	}
	copy := *r
	copy.Active = cloneView(r.Active)
	copy.Resources = cloneResources(r.Resources)
	copy.Failure = cloneFault(r.Failure)
	copy.RecoveryFailure = cloneFault(r.RecoveryFailure)
	return &copy
}

func cloneEvent(e Event) Event {
	e.Active = cloneView(e.Active)
	e.Resources = cloneResources(e.Resources)
	e.Fault = cloneFault(e.Fault)
	e.Operation = cloneReceipt(e.Operation)
	e.Receipt = cloneReceipt(e.Receipt)
	return e
}
