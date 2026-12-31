package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

var (
	ErrUnsupported = errors.New("nftables is not available on this system")
	ErrConflict    = errors.New("the MimoX gateway table conflicts with external changes")
	ErrInvalid     = errors.New("invalid gateway receipt")
)

const (
	receiptVersion = 1
	maxReceipt     = 1 << 20
	stagePending   = "pending"
	stageApplied   = "applied"
)

// receipt records what MimoX loaded and what the kernel reported back. It is
// written before the load, so a crash leaves a pending receipt to reconcile.
type receipt struct {
	Version int         `json:"v"`
	Stage   string      `json:"stage"`
	Spec    string      `json:"spec"`
	Ruleset string      `json:"ruleset"`
	Policy  routePolicy `json:"policy,omitempty"`
	// Observed is the digest of the table read back after the load.
	Observed string `json:"observed,omitempty"`
	// Previous is MimoX's table this load replaces. Until the load is
	// confirmed, the kernel may still hold it.
	Previous *ownedTable `json:"previous,omitempty"`
}

// ownedTable identifies a loaded table by its comment and read-back digest.
type ownedTable struct {
	Spec     string `json:"spec"`
	Observed string `json:"observed"`
}

type ownership int

const (
	foreign ownership = iota // no table, or one MimoX did not load
	edited                   // MimoX's table, changed by someone else
	owned
)

// attribute decides whose table the live one is.
func (r *receipt) attribute(state tableState) ownership {
	want := ownedTable{Spec: r.Spec, Observed: r.Observed}
	if r.Previous != nil && state.ours(r.Previous.Spec) {
		want = *r.Previous
	}
	switch {
	case !state.ours(want.Spec):
		return foreign
	case want.Observed != "" && state.digest != want.Observed:
		return edited
	}
	return owned
}

// Adapter implements session.CaptureAdapter for the router gateway. The
// session's "system proxy" resource is the gateway takeover on OpenWrt.
type Adapter struct {
	snapshot    *tableSnapshot
	policyWatch *policyWatch
	spec        GatewaySpec
	ruleset     string
	comment     string
	runner      CommandRunner
	nft         string
	receiptPath string
	mu          sync.Mutex
}

var (
	_ session.CaptureAdapter  = (*Adapter)(nil)
	_ session.CaptureTargeter = (*Adapter)(nil)
)

// New validates spec and binds the adapter to the service's data directory.
// A missing nft binary is not an error: the adapter reports unavailable.
func New(dataDir string, spec GatewaySpec, runner CommandRunner) (*Adapter, error) {
	return prepare(dataDir, spec, runner, true)
}
func prepare(dataDir string, spec GatewaySpec, runner CommandRunner, withRules bool) (*Adapter, error) {
	normal, err := spec.Normalize()
	if err != nil {
		return nil, fmt.Errorf("gateway spec: %w", err)
	}
	a, err := open(dataDir, runner)
	if err != nil {
		return nil, err
	}
	a.spec, a.comment = normal, tableComment(normal)
	if withRules {
		a.ruleset = render(normal)
	}
	return a, nil
}

// open binds the receipt and nft without a spec. Alone it can only release.
func open(dataDir string, runner CommandRunner) (*Adapter, error) {
	if dataDir == "" || runner == nil {
		return nil, errors.New("gateway adapter needs a data directory and a command runner")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "session", "openwrt-gateway-receipt.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	nft, _ := runner.LookPath("nft")
	return &Adapter{runner: runner, nft: nft, receiptPath: path}, nil
}

// ReleaseOwned removes the table the receipt in dataDir proves MimoX loaded,
// whatever spec loaded it; a changed or foreign table is left alone.
func ReleaseOwned(ctx context.Context, dataDir string, runner CommandRunner) (session.ResourceFact, error) {
	a, err := open(dataDir, runner)
	if err != nil {
		return session.ResourceFact{}, err
	}
	return a.Release(ctx)
}

// Spec returns the normalized takeover intent.
func (a *Adapter) Spec() GatewaySpec { return a.spec }

// Ruleset returns the exact nft transaction Apply loads.
func (a *Adapter) Ruleset() string { return a.ruleset }

func (a *Adapter) Capabilities() session.Capabilities {
	return session.Capabilities{CaptureSupported: a.nft != ""}
}

// CaptureTarget is what an applied gateway points at: the engine's fixed
// redirect inbound, the same for every deployment.
func (a *Adapter) CaptureTarget(session.Deployment) string {
	return a.spec.target()
}

// tableState is what nft reports about the MimoX table right now.
type tableState struct {
	present bool
	comment string
	digest  string
}

func (s tableState) ours(comment string) bool { return s.present && s.comment == comment }

func (a *Adapter) Observe(ctx context.Context, deployment *session.Deployment, requested bool) (session.ResourceFact, error) {
	if a.nft == "" {
		return unavailable(requested), nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, err := loadReceipt(a.receiptPath)
	if err != nil {
		return unknown(requested, "InvalidReceipt", "the saved gateway receipt cannot be trusted"), err
	}
	state, err := a.inspect(ctx)
	if err != nil {
		return unknown(requested, "ReadbackFailed", "could not read the nftables ruleset"), err
	}
	if requested && deployment != nil && r != nil && r.Spec == a.comment && r.attribute(state) == owned && r.Stage == stageApplied {
		if err := a.routes(ctx, r.Policy, true, true); err != nil {
			return unknown(true, "PolicyFailed", "could not confirm policy routes"), err
		}
	}
	// Reconcile: a firewall restart or `nft flush ruleset` can drop the
	// table, and a crash can leave a pending load. The intent and the
	// receipt are unchanged, so load the same transaction again.
	if requested && deployment != nil && r != nil && r.Spec == a.comment &&
		(!state.present || r.Stage == stagePending && r.attribute(state) == owned) {
		return a.applyLocked(ctx, r, state)
	}
	return a.fact(requested, r, state), nil
}

func (a *Adapter) Apply(ctx context.Context, deployment session.Deployment) (session.ResourceFact, error) {
	if a.nft == "" {
		return unavailable(true), ErrUnsupported
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, err := loadReceipt(a.receiptPath)
	if err != nil {
		return unknown(true, "InvalidReceipt", "the saved gateway receipt cannot be trusted"), err
	}
	state, err := a.inspect(ctx)
	if err != nil {
		return unknown(true, "ReadbackFailed", "could not read the nftables ruleset"), err
	}
	if state.present {
		switch {
		case r == nil || r.attribute(state) == foreign:
			fact := a.fact(true, r, state)
			return fact, fmt.Errorf("%w: table %s %s is not owned by MimoX", ErrConflict, TableFamily, TableName)
		case r.attribute(state) == edited:
			fact := a.fact(true, r, state)
			return fact, fmt.Errorf("%w: rules were changed outside MimoX", ErrConflict)
		}
	}
	return a.applyLocked(ctx, r, state)
}

// applyLocked checks, records, loads and reads back the ruleset. before is
// the live table, absent or owned according to its receipt previous.
func (a *Adapter) applyLocked(ctx context.Context, previous *receipt, before tableState) (session.ResourceFact, error) {
	// An observation can become a reconciliation after a firewall reload.
	// Its normalized spec is available even when rendering was deferred.
	if a.ruleset == "" {
		a.ruleset = render(a.spec)
	}
	script := []byte(a.ruleset)
	if _, err := a.runner.Run(ctx, a.nft, []string{"-c", "-f", "-"}, script); err != nil {
		fact := a.fact(true, previous, before)
		fact.Reason = &session.ResourceReason{Code: "RulesetRejected", Stage: "check",
			Message: "the firewall rejected the gateway ruleset; nothing was loaded"}
		return fact, err
	}
	policy := a.spec.policy()
	if previous != nil && previous.Policy != policy {
		return a.fact(true, previous, before), errors.New("release old gateway policy before changing mode")
	}
	if err := a.routes(ctx, policy, previous != nil, false); err != nil {
		return unknown(true, "PolicyConflict", "gateway requires ip-full and a free policy table 19876"), err
	}
	next := &receipt{Policy: policy, Version: receiptVersion, Stage: stagePending, Spec: a.comment, Ruleset: a.ruleset}
	if before.present {
		next.Previous = &ownedTable{Spec: before.comment, Observed: before.digest}
	}
	if err := saveReceipt(a.receiptPath, next); err != nil {
		return unknown(true, "ReceiptWriteFailed", "could not record the gateway takeover before loading it"), err
	}
	if err := a.routes(ctx, policy, true, true); err != nil {
		if previous == nil {
			if cleanup := a.unroute(context.Background(), policy); cleanup == nil {
				_ = localhost.RemovePrivate(a.receiptPath)
			} else {
				err = errors.Join(err, cleanup)
			}
		}
		return unknown(true, "PolicyFailed", "gateway policy route failed"), err
	}
	_, loadErr := a.runner.Run(ctx, a.nft, []string{"-f", "-"}, script)
	after, readErr := a.inspect(ctx)
	if readErr != nil {
		return unknown(true, "ReadbackFailed", "could not verify the loaded gateway ruleset"), errors.Join(loadErr, readErr)
	}
	if loadErr != nil || !after.ours(a.comment) {
		if !after.present {
			// nft transactions are atomic: nothing of ours is loaded.
			if cleanup := a.unroute(ctx, policy); cleanup != nil {
				return unknown(true, "PolicyFailed", "route rollback failed"), errors.Join(loadErr, cleanup)
			}
			if err := localhost.RemovePrivate(a.receiptPath); err != nil {
				loadErr = errors.Join(loadErr, err)
			}
			return reason(off(true), "ApplyFailed", "apply", "the gateway ruleset was not loaded"),
				errors.Join(loadErr, errors.New("gateway table is absent after load"))
		}
		return a.fact(true, next, after), errors.Join(loadErr, errors.New("gateway table could not be confirmed after load"))
	}
	next.Stage, next.Observed, next.Previous = stageApplied, after.digest, nil
	if err := saveReceipt(a.receiptPath, next); err != nil {
		return unknown(true, "ReceiptConfirmFailed", "the gateway was loaded but its receipt could not be confirmed"), err
	}
	return a.fact(true, next, after), nil
}

func (a *Adapter) Release(ctx context.Context) (session.ResourceFact, error) {
	if a.nft == "" {
		return unavailable(false), nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, err := loadReceipt(a.receiptPath)
	if err != nil {
		return unknown(false, "InvalidReceipt", "the saved gateway receipt cannot be trusted"), err
	}
	state, err := a.inspect(ctx)
	if err != nil {
		return unknown(false, "ReadbackFailed", "could not read the nftables ruleset"), err
	}
	if r == nil {
		return a.fact(false, nil, state), nil
	}
	switch r.attribute(state) {
	case foreign:
		if err := a.unroute(ctx, r.Policy); err != nil {
			return unknown(false, "PolicyFailed", "policy release failed"), err
		}
		if err := localhost.RemovePrivate(a.receiptPath); err != nil {
			return unknown(false, "ReceiptRemoveFailed", "could not clear the gateway receipt"), err
		}
		return a.fact(false, nil, state), nil
	case edited:
		return a.fact(false, r, state), fmt.Errorf("%w: rules were changed outside MimoX; nothing was removed", ErrConflict)
	}
	return a.removeLocked(ctx, r)
}

// Repair resolves a conflict on explicit request. restoreOriginal deletes a
// table that carries the MimoX comment even if its rules were changed;
// keepCurrent forgets the receipt and leaves the table to its new owner.
func (a *Adapter) Repair(ctx context.Context, action string) (session.ResourceFact, error) {
	if a.nft == "" {
		return unavailable(false), nil
	}
	if action != "restoreOriginal" && action != "keepCurrent" {
		return unknown(false, "InvalidRepairAction", "repair action must be restoreOriginal or keepCurrent"),
			errors.New("invalid gateway repair action")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, err := loadReceipt(a.receiptPath)
	if err != nil && action == "restoreOriginal" {
		return unknown(false, "InvalidReceipt", "the saved gateway receipt cannot be trusted"), err
	}
	state, err := a.inspect(ctx)
	if err != nil {
		return unknown(false, "ReadbackFailed", "could not read the nftables ruleset"), err
	}
	if action == "restoreOriginal" && r != nil && r.attribute(state) != foreign {
		return a.removeLocked(ctx, r)
	}
	if r != nil && !state.present {
		if err := a.unroute(ctx, r.Policy); err != nil {
			return unknown(false, "PolicyFailed", "policy release failed"), err
		}
	}
	if err := localhost.RemovePrivate(a.receiptPath); err != nil {
		return unknown(false, "ReceiptRemoveFailed", "could not clear the gateway receipt"), err
	}
	return a.fact(false, nil, state), nil
}

func (a *Adapter) removeLocked(ctx context.Context, r *receipt) (session.ResourceFact, error) {
	_, deleteErr := a.runner.Run(ctx, a.nft, []string{"delete", "table", TableFamily, TableName}, nil)
	after, err := a.inspect(ctx)
	if err != nil {
		return unknown(false, "ReadbackFailed", "could not verify the gateway release"), errors.Join(deleteErr, err)
	}
	if after.present {
		fact := a.fact(false, r, after)
		fact.Reason = &session.ResourceReason{Code: "ReleaseFailed", Stage: "release",
			Message: "the MimoX gateway table is still loaded"}
		return fact, errors.Join(deleteErr, errors.New("gateway table remains after delete"))
	}
	if err := a.unroute(ctx, r.Policy); err != nil {
		return unknown(false, "PolicyFailed", "policy release failed"), err
	}
	if err := localhost.RemovePrivate(a.receiptPath); err != nil {
		return unknown(false, "ReceiptRemoveFailed", "the gateway was removed but its receipt could not be cleared"), err
	}
	return off(false), nil
}

// fact classifies the live table against the receipt. Only a confirmed table
// whose comment and read-back digest match the receipt is reported as MimoX's.
func (a *Adapter) fact(requested bool, r *receipt, state tableState) session.ResourceFact {
	switch {
	case !state.present:
		return off(requested)
	case r == nil:
		return session.ResourceFact{Requested: requested, Observed: session.ResourceOn, Owner: session.OwnerExternal}
	case r.attribute(state) == foreign:
		return reason(on(requested, session.OwnerMixed), "ExternalConflict", "observe",
			"another program replaced the MimoX gateway table")
	case r.attribute(state) == edited:
		return reason(on(requested, session.OwnerMixed), "ExternalConflict", "observe",
			"the MimoX gateway rules were changed outside MimoX")
	case r.Stage != stageApplied:
		return reason(on(requested, session.OwnerUnknown), "OwnershipUnresolved", "observe",
			"a gateway load was interrupted and its result is not confirmed")
	case r.Spec != a.comment:
		fact := on(requested, session.OwnerMimoX)
		return reason(fact, "TargetMismatch", "observe", "the loaded gateway uses different settings than this service")
	}
	fact := on(requested, session.OwnerMimoX)
	fact.Target = a.CaptureTarget(session.Deployment{})
	return fact
}

var readGeneration func() (uint32, bool)
var watchNFT func() policyEvents
var readNFTProof func(context.Context) string

// A byte-identical live nft dump permits reusing its canonical digest.
// Never cache the ownership decision, receipt, or any failed observation.
func (s *tableSnapshot) invalidate() {
	if s.events != nil {
		s.events.close()
		s.events = nil
	}
	s.checked = time.Time{}
	s.generation = 0
	s.proof = ""
}

// Compare the live kernel generation on every read. A continuously
// subscribed socket guards against wraparound, including silent periods.
// Without multicast support the short bounded fallback is preserved.
func (s *tableSnapshot) current(gen uint32) bool {
	if !s.state.present || s.checked.IsZero() || s.generation != gen {
		return false
	}
	if s.events != nil {
		return s.events.quiet()
	}
	return time.Since(s.checked) < 30*time.Second
}

type tableSnapshot struct {
	events     policyEvents
	generation uint32
	proof      string
	checked    time.Time
	raw        []byte
	state      tableState
}

func (a *Adapter) inspect(ctx context.Context) (tableState, error) {
	// Only a static table between identical kernel generations is reusable.
	// Mutations never receive this snapshot. Receipt and route verification
	// stay independent of the static nft table digest.
	if _, real := a.runner.(ExecRunner); real && a.snapshot != nil && readGeneration != nil {
		snap := a.snapshot
		gen, ok := readGeneration()
		if ok && snap.current(gen) {
			return snap.state, nil
		}
		previous := snap.proof
		snap.invalidate()
		if !ok {
			return a.readTable(ctx)
		}
		var events policyEvents
		if watchNFT != nil {
			events = watchNFT()
		}
		// Only an identical complete kernel readback can bridge generations.
		// A new subscription brackets the entire dump. A raced read never
		// gets to authorize the old state, even for this one observation.
		proof := ""
		if events != nil && readNFTProof != nil {
			proof = readNFTProof(ctx)
			if proof != "" && proof == previous && snap.state.present {
				if end, ok := readGeneration(); ok && gen == end && events.quiet() && ctx.Err() == nil {
					snap.generation = gen
					snap.checked = time.Now()
					snap.events = events
					snap.proof = proof
					return snap.state, nil
				}
				proof = ""
			}
		}
		state, err := a.readTable(ctx)
		if err == nil && state.present {
			if end, ok := readGeneration(); ok && gen == end && (events == nil || events.quiet()) {
				snap.proof = proof
				snap.generation = gen
				snap.checked = time.Now()
				snap.events = events
				events = nil
			}
		}
		if events != nil {
			events.close()
		}
		return state, err
	}
	return a.readTable(ctx)
}
func (a *Adapter) readTable(ctx context.Context) (tableState, error) {
	if snap := a.snapshot; snap != nil && snap.state.present {
		raw, err := a.runner.Run(ctx, a.nft, []string{"-j", "list", "table", TableFamily, TableName}, nil)
		if err == nil {
			if bytes.Equal(raw, snap.raw) {
				return snap.state, nil
			}
			return a.parseTable(raw)
		}
		// Distinguish a removed table from a failed read.
	}

	out, err := a.runner.Run(ctx, a.nft, []string{"-j", "list", "tables"}, nil)
	if err != nil {
		return tableState{}, err
	}
	objects, err := decodeObjects(out)
	if err != nil {
		return tableState{}, err
	}
	if _, found := findTable(objects); !found {
		return tableState{}, nil
	}
	out, err = a.runner.Run(ctx, a.nft, []string{"-j", "list", "table", TableFamily, TableName}, nil)
	if err != nil {
		return tableState{}, err
	}
	return a.parseTable(out)
}
func (a *Adapter) parseTable(out []byte) (tableState, error) {
	objects, err := decodeObjects(out)
	if err != nil {
		return tableState{}, err
	}
	table, found := findTable(objects)
	if !found {
		return tableState{}, errors.New("gateway table disappeared while it was read")
	}
	comment, _ := table["comment"].(string)
	digest, err := rulesDigest(objects)
	if err != nil {
		return tableState{}, err
	}
	state := tableState{present: true, comment: comment, digest: digest}
	if a.snapshot != nil {
		*a.snapshot = tableSnapshot{raw: bytes.Clone(out), state: state}
	}
	return state, nil
}

func decodeObjects(data []byte) ([]map[string]any, error) {
	var doc struct {
		Nftables []map[string]any `json:"nftables"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode nft JSON: %w", err)
	}
	return doc.Nftables, nil
}

func findTable(objects []map[string]any) (map[string]any, bool) {
	for _, object := range objects {
		if table, ok := object["table"].(map[string]any); ok &&
			table["family"] == TableFamily && table["name"] == TableName {
			return table, true
		}
	}
	return nil, false
}

// rulesDigest hashes the table as the kernel reports it, without kernel
// handles, so a reload of the same rules keeps the digest and any edit
// changes it.
func rulesDigest(objects []map[string]any) (string, error) {
	kept := make([]any, 0, len(objects))
	for _, object := range objects {
		if _, meta := object["metainfo"]; !meta {
			kept = append(kept, stripHandles(object))
		}
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func stripHandles(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if key != "handle" {
				out[key] = stripHandles(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = stripHandles(item)
		}
		return out
	}
	return value
}

func on(requested bool, owner string) session.ResourceFact {
	return session.ResourceFact{Requested: requested, Observed: session.ResourceOn, Owner: owner}
}

func off(requested bool) session.ResourceFact {
	return session.ResourceFact{Requested: requested, Observed: session.ResourceOff, Owner: session.OwnerNone}
}

func unknown(requested bool, code, message string) session.ResourceFact {
	return reason(session.ResourceFact{Requested: requested, Observed: session.ResourceUnknown, Owner: session.OwnerUnknown},
		code, "gateway", message)
}

func unavailable(requested bool) session.ResourceFact {
	return reason(session.ResourceFact{Requested: requested, Observed: session.ResourceUnavailable, Owner: session.OwnerNone},
		"Unsupported", "gateway", "nftables (nft) is not available, so the router gateway cannot be managed")
}

func reason(f session.ResourceFact, code, stage, message string) session.ResourceFact {
	f.Reason = &session.ResourceReason{Code: code, Stage: stage, Message: message}
	return f
}

func loadReceipt(path string) (*receipt, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxReceipt {
		return nil, fmt.Errorf("%w: size", ErrInvalid)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var r receipt
	if err := decoder.Decode(&r); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrInvalid)
	}
	if r.Version != receiptVersion || r.Stage != stagePending && r.Stage != stageApplied ||
		r.Spec == "" || r.Ruleset == "" || r.Stage == stageApplied && r.Observed == "" ||
		r.Previous != nil && (r.Previous.Spec == "" || r.Previous.Observed == "") {
		return nil, fmt.Errorf("%w: fields", ErrInvalid)
	}
	return &r, nil
}

func saveReceipt(path string, r *receipt) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxReceipt {
		return errors.New("gateway receipt exceeds size limit")
	}
	return localhost.WritePrivate(path, data)
}
