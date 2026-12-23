// Package capture owns user-scoped system capture resources and their recovery receipts.
package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	TypeNone       uint32 = 0
	TypeSZ         uint32 = 1
	TypeExpandSZ   uint32 = 2
	TypeDWORD      uint32 = 4
	typeMax        uint32 = 11
	receiptVersion        = 1
	maxReceipt            = 1 << 20
)

// Fields is the WinINet write order: endpoint, bypass and PAC first, the
// ProxyEnable switch last, so restores turn the proxy off before anything else.
var Fields = []string{"ProxyServer", "ProxyOverride", "AutoConfigURL", "ProxyEnable"}

const DefaultBypass = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"

var (
	ErrUnsupported         = errors.New("system proxy is unavailable on this platform")
	ErrConflict            = errors.New("system proxy ownership conflicts with external changes")
	ErrOwnershipUnresolved = errors.New("system proxy receipt cannot prove ownership")
	ErrInvalidReceipt      = errors.New("invalid system proxy receipt")
)

type Value struct {
	Present bool   `json:"present"`
	Type    uint32 `json:"type,omitempty"`
	Data    []byte `json:"data,omitempty"`
}

func (v Value) Equal(other Value) bool {
	return v.Present == other.Present && (!v.Present || v.Type == other.Type && bytes.Equal(v.Data, other.Data))
}

func (v Value) valid() error {
	if !v.Present {
		if v.Type != 0 || len(v.Data) != 0 {
			return errors.New("absent system proxy setting contains data")
		}
		return nil
	}
	if v.Type > typeMax {
		return fmt.Errorf("unknown system proxy setting type %d", v.Type)
	}
	if v.Type == TypeDWORD && len(v.Data) != 4 {
		return fmt.Errorf("REG_DWORD has %d bytes", len(v.Data))
	}
	return nil
}

type Snapshot map[string]Value

func (sc Schema) validSnapshot(s Snapshot) error {
	if len(s) != len(sc.Fields) {
		return fmt.Errorf("proxy snapshot has %d values, want %d", len(s), len(sc.Fields))
	}
	for _, field := range sc.Fields {
		value, ok := s[field]
		if !ok {
			return fmt.Errorf("system proxy snapshot is missing %s", field)
		}
		if err := value.valid(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	return nil
}

type Store interface {
	Read() (Snapshot, error)
	Write(string, Value) error
	Notify()
}

// ContextStore is a Store whose reads and writes can follow the caller's
// context: they end when it is canceled or past its deadline. The adapter
// uses these when the store has them.
type ContextStore interface {
	Store
	ReadContext(ctx context.Context) (Snapshot, error)
	WriteContext(ctx context.Context, field string, value Value) error
}

// boundStore is a ContextStore fixed to one call's context.
type boundStore struct {
	ContextStore
	ctx context.Context
}

func (b boundStore) Read() (Snapshot, error)           { return b.ReadContext(b.ctx) }
func (b boundStore) Write(field string, v Value) error { return b.WriteContext(b.ctx, field, v) }

// Notify follows the call's context too when the store can, so a canceled
// or spent operation does not wait out a notify timeout of its own.
func (b boundStore) Notify() {
	if n, ok := b.ContextStore.(interface{ NotifyContext(context.Context) }); ok {
		n.NotifyContext(b.ctx)
		return
	}
	b.ContextStore.Notify()
}

// operationBudget bounds one whole Observe, Apply, Release or Repair:
// the lock wait and every read and write it makes share one deadline, so
// a slow settings tool cannot stretch an operation call by call. A caller
// deadline that comes sooner wins. A variable only so tests can shorten it.
var operationBudget = 30 * time.Second

// storeFor is the store as one call sees it: bound to ctx when it can be.
func (a *Adapter) storeFor(ctx context.Context) Store {
	if cs, ok := a.store.(ContextStore); ok {
		return boundStore{cs, ctx}
	}
	return a.store
}

type receipt struct {
	Version  int      `json:"v"`
	Stage    string   `json:"stage"`
	Original Snapshot `json:"original"`
	Desired  Snapshot `json:"desired"`
	// Previous is what the settings held when MimoX, already owning them,
	// began to move them to Desired: until the move is confirmed a field
	// may still hold it, and is MimoX's then too.
	Previous Snapshot `json:"previous,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

const (
	stagePending    = "pending"
	stageApplied    = "applied"
	stageRestoring  = "restoring"
	stageUnresolved = "unresolved"
)

// trusted reports whether every field can be attributed by comparing it with
// the original, desired and previous values. A pending receipt is the provable
// intermediate state of an interrupted apply; only an unresolved one is not.
func (r *receipt) trusted() bool {
	return r.Stage != stageUnresolved
}

// wrote reports whether value is one MimoX put, or was about to put, in field.
func (r *receipt) wrote(field string, value Value) bool {
	return value.Equal(r.Desired[field]) || r.Previous != nil && value.Equal(r.Previous[field])
}

type ownership struct {
	ours     []string
	external []string
	unknown  []string
}

type Adapter struct {
	store       Store
	schema      Schema
	receiptPath string
	supported   bool
	// why explains an unavailable capture, such as a headless Linux host.
	why string
}

// NewWithStore builds the adapter over store with the Windows Internet
// Settings schema; Linux and macOS use NewWithSchema.
func NewWithStore(dataDir string, store Store, supported bool) (*Adapter, error) {
	return newAdapter(dataDir, store, WindowsSchema, supported, "")
}

// NewWithSchema builds an adapter for another platform's proxy settings.
func NewWithSchema(dataDir string, store Store, schema Schema) (*Adapter, error) {
	return newAdapter(dataDir, store, schema, true, "")
}

// Unavailable builds an adapter that reports why capture cannot run here.
func Unavailable(dataDir, why string) (*Adapter, error) {
	return newAdapter(dataDir, nil, WindowsSchema, false, why)
}

func newAdapter(dataDir string, store Store, schema Schema, supported bool, why string) (*Adapter, error) {
	if dataDir == "" {
		return nil, errors.New("capture data directory is required")
	}
	if supported && store == nil {
		return nil, errors.New("supported capture requires a system proxy store")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "session", "sysproxy-receipt.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	return &Adapter{store: store, schema: schema, receiptPath: path, supported: supported, why: why}, nil
}

func (a *Adapter) Capabilities() session.Capabilities {
	return session.Capabilities{SystemProxySupported: a.supported}
}

func (a *Adapter) Observe(ctx context.Context, deployment *session.Deployment, requested bool) (fact session.ResourceFact, err error) {
	if !a.supported {
		return a.unavailable(false), nil
	}
	err = a.withLock(ctx, func(store Store) error {
		fact, err = a.observeLocked(store, deployment, requested)
		return err
	})
	return fact, err
}

func (a *Adapter) Apply(ctx context.Context, deployment session.Deployment) (fact session.ResourceFact, err error) {
	if !a.supported {
		return a.unavailable(true), ErrUnsupported
	}
	if deployment.MixedPort < 1 || deployment.MixedPort > 65535 {
		return unknown(true, "InvalidPort", "capture target port is invalid"), errors.New("invalid mixed proxy port")
	}
	err = a.withLock(ctx, func(store Store) error {
		fact, err = a.applyLocked(store, deployment)
		return err
	})
	return fact, err
}

func (a *Adapter) Release(ctx context.Context) (fact session.ResourceFact, err error) {
	if !a.supported {
		return a.unavailable(false), nil
	}
	err = a.withLock(ctx, func(store Store) error {
		fact, err = a.releaseLocked(store)
		return err
	})
	return fact, err
}

func (a *Adapter) Repair(ctx context.Context, action string) (fact session.ResourceFact, err error) {
	if !a.supported {
		return a.unavailable(false), nil
	}
	if action != "restoreOriginal" && action != "keepCurrent" {
		return unknown(false, "InvalidRepairAction", "repair action must be restoreOriginal or keepCurrent"), errors.New("invalid system proxy repair action")
	}
	err = a.withLock(ctx, func(store Store) error {
		fact, err = a.repairLocked(store, action)
		return err
	})
	return fact, err
}

// withLock runs one operation within operationBudget: it takes the
// receipt lock and hands action the store bound to the same deadline.
func (a *Adapter) withLock(ctx context.Context, action func(Store) error) (err error) {
	ctx, cancel := context.WithTimeout(ctx, operationBudget)
	defer cancel()
	unlock, err := lock(ctx, a.receiptPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	return action(a.storeFor(ctx))
}

func (a *Adapter) observeLocked(store Store, deployment *session.Deployment, requested bool) (session.ResourceFact, error) {
	current, err := store.Read()
	if err != nil {
		return unknown(requested, "SystemProxyReadFailed", "could not read system proxy settings"), err
	}
	if err := a.schema.validSnapshot(current); err != nil {
		return unknown(requested, "SystemProxyValueInvalid", "one or more system proxy settings are invalid"), err
	}
	r, err := loadReceipt(a.receiptPath, a.schema)
	if err != nil {
		return a.schema.factFrom(current, nil, requested, "InvalidReceipt", "the saved system proxy receipt cannot be trusted", nil), err
	}
	fact := a.schema.factFrom(current, r, requested, "", "", nil)
	if deployment != nil && r != nil && r.Stage == stageApplied {
		expected := a.schema.Desired(deployment.MixedPort)
		if !a.schema.snapshotsEqual(r.Desired, expected) {
			fact.Reason = &session.ResourceReason{
				Code: "TargetMismatch", Stage: "observe",
				Message: "the system proxy receipt targets a different mixed-port deployment",
			}
		}
	}
	return fact, nil
}

func (a *Adapter) applyLocked(store Store, deployment session.Deployment) (session.ResourceFact, error) {
	current, err := store.Read()
	if err != nil {
		return unknown(true, "SystemProxyReadFailed", "could not read system proxy settings"), err
	}
	if err := a.schema.validSnapshot(current); err != nil {
		return unknown(true, "SystemProxyValueInvalid", "one or more system proxy settings are invalid"), err
	}
	if a.schema.Precheck != nil {
		if err := a.schema.Precheck(current); err != nil {
			return a.schema.factFrom(current, nil, true, "UnsupportedSetting", err.Error(), nil), err
		}
	}
	original := cloneSnapshot(current)
	var held Snapshot
	previous, err := loadReceipt(a.receiptPath, a.schema)
	if err != nil {
		return a.schema.factFrom(current, nil, true, "InvalidReceipt", "the saved system proxy receipt cannot be trusted", nil), err
	}
	if previous != nil {
		if !previous.trusted() {
			if !a.schema.snapshotsEqual(current, previous.Original) {
				return a.schema.factFrom(current, previous, true, "OwnershipUnresolved", "the previous takeover did not complete and ownership is unknown", nil), ErrOwnershipUnresolved
			}
			if err := removeReceipt(a.receiptPath); err != nil {
				return unknown(true, "ReceiptRemoveFailed", "could not clear the settled system proxy receipt"), err
			}
		} else {
			owners := a.schema.classify(current, previous)
			if len(owners.unknown) != 0 || len(owners.external) != 0 {
				if len(owners.ours) != 0 {
					return a.schema.factFrom(current, previous, true, "ExternalConflict", "external changes overlap values still owned by MimoX", &owners), ErrConflict
				}
				if err := removeReceipt(a.receiptPath); err != nil {
					return unknown(true, "ReceiptRemoveFailed", "another program owns the current settings but the receipt could not be cleared"), err
				}
				return a.schema.factFrom(current, nil, true, "ExternalTakeover", "another program has taken over the system proxy", &owners), ErrConflict
			}
			original, held = cloneSnapshot(previous.Original), cloneSnapshot(current)
		}
	}

	next := &receipt{Version: receiptVersion, Stage: stagePending, Original: original, Desired: a.schema.Desired(deployment.MixedPort), Previous: held}
	if err := saveReceipt(a.receiptPath, a.schema, next); err != nil {
		return unknown(true, "ReceiptWriteFailed", "could not persist the original system proxy settings"), err
	}
	written := make([]string, 0, len(a.schema.Fields))
	for _, field := range a.schema.Fields {
		now, readErr := store.Read()
		if readErr != nil {
			return a.abortApply(store, next, written, nil, fmt.Errorf("re-read system proxy settings before writing %s: %w", field, readErr))
		}
		if !now[field].Equal(current[field]) {
			return a.abortApply(store, next, written, Snapshot{field: now[field]}, fmt.Errorf("%w: %s changed before write", ErrConflict, field))
		}
		if now[field].Equal(next.Desired[field]) {
			continue
		}
		if writeErr := store.Write(field, next.Desired[field]); writeErr != nil {
			return a.abortApply(store, next, written, nil, fmt.Errorf("write system proxy settings %s: %w", field, writeErr))
		}
		written = append(written, field)
	}
	store.Notify()
	back, err := store.Read()
	if err != nil {
		return unknown(true, "SystemProxyReadbackFailed", "could not verify system proxy settings"), err
	}
	if changed := a.schema.differing(back, next.Desired); len(changed) != 0 {
		foreign := make(Snapshot, len(changed))
		for _, field := range changed {
			foreign[field] = back[field]
		}
		return a.abortApply(store, next, written, foreign, fmt.Errorf("%w: readback differs for %s", ErrConflict, strings.Join(changed, ", ")))
	}
	next.Stage = stageApplied
	next.Previous = nil
	next.Reason = ""
	if err := saveReceipt(a.receiptPath, a.schema, next); err != nil {
		return unknown(true, "ReceiptConfirmFailed", "the system proxy was written but its ownership receipt could not be confirmed"), err
	}
	return a.schema.factFrom(back, next, true, "", "", nil), nil
}

func (a *Adapter) abortApply(store Store, r *receipt, written []string, foreign Snapshot, cause error) (session.ResourceFact, error) {
	// Fields this move has not reached still hold what MimoX put there before.
	ours, restore := cloneSnapshot(r.Desired), slices.Clone(written)
	for _, field := range a.schema.Fields {
		if r.Previous != nil && !slices.Contains(written, field) && !r.Previous[field].Equal(r.Original[field]) {
			ours[field] = r.Previous[field]
			restore = append(restore, field)
		}
	}
	for field, value := range foreign {
		if !r.wrote(field, value) {
			r.Original[field] = value
		}
	}
	r.Stage, r.Reason = stageUnresolved, cause.Error()
	saveErr := saveReceipt(a.receiptPath, a.schema, r)
	restoreErr := a.schema.writeBack(store, r.Original, ours, restore)
	back, readErr := store.Read()
	errs := []error{cause, restoreErr, readErr}
	if readErr == nil {
		if len(a.schema.differing(back, r.Original)) == 0 {
			if err := removeReceipt(a.receiptPath); err != nil {
				errs = append(errs, err)
			}
			return a.schema.factFrom(back, nil, true, "ApplyAborted", "system proxy takeover did not complete", nil), errors.Join(errs...)
		}
	}
	if saveErr != nil {
		errs = append(errs, saveErr)
	}
	fact := a.schema.factFrom(back, r, true, "OwnershipUnresolved", "system proxy takeover did not complete; explicit repair is required", nil)
	return fact, errors.Join(append(errs, ErrOwnershipUnresolved)...)
}

func (a *Adapter) releaseLocked(store Store) (session.ResourceFact, error) {
	current, err := store.Read()
	if err != nil {
		return unknown(false, "SystemProxyReadFailed", "could not read system proxy settings"), err
	}
	if err := a.schema.validSnapshot(current); err != nil {
		return unknown(false, "SystemProxyValueInvalid", "one or more system proxy settings are invalid"), err
	}
	r, err := loadReceipt(a.receiptPath, a.schema)
	if err != nil {
		return a.schema.factFrom(current, nil, false, "InvalidReceipt", "the saved system proxy receipt cannot be trusted", nil), err
	}
	if r == nil {
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	owners := a.schema.classify(current, r)
	if !r.trusted() {
		if len(owners.unknown) != 0 {
			return a.schema.factFrom(current, r, false, "OwnershipUnresolved", "the saved receipt does not prove which settings MimoX changed", &owners), ErrOwnershipUnresolved
		}
		if err := removeReceipt(a.receiptPath); err != nil {
			return unknown(false, "ReceiptRemoveFailed", "could not clear the settled system proxy receipt"), err
		}
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	if len(owners.external) != 0 && len(owners.ours) != 0 {
		return a.schema.factFrom(current, r, false, "ExternalConflict", "external and MimoX-owned system proxy settings are mixed; no settings were changed", &owners), ErrConflict
	}
	if len(owners.external) != 0 {
		if err := removeReceipt(a.receiptPath); err != nil {
			return unknown(false, "ReceiptRemoveFailed", "another program owns the current settings but the receipt could not be cleared"), err
		}
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	if len(owners.ours) == 0 {
		if err := removeReceipt(a.receiptPath); err != nil {
			return unknown(false, "ReceiptRemoveFailed", "could not clear the settled system proxy receipt"), err
		}
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	r.Stage = stageRestoring
	if err := saveReceipt(a.receiptPath, a.schema, r); err != nil {
		return unknown(false, "ReceiptWriteFailed", "could not persist system proxy release progress"), err
	}
	if err := a.schema.writeBack(store, r.Original, current, owners.ours); err != nil {
		return a.schema.factFrom(current, r, false, "RestoreFailed", "could not restore all MimoX-owned system proxy values", &owners), err
	}
	back, err := store.Read()
	if err != nil {
		return unknown(false, "SystemProxyReadbackFailed", "could not verify system proxy release"), err
	}
	if len(a.schema.differing(back, r.Original)) != 0 {
		after := a.schema.classify(back, r)
		return a.schema.factFrom(back, r, false, "ExternalConflict", "system proxy changed during release; remaining values were left untouched", &after), ErrConflict
	}
	if err := removeReceipt(a.receiptPath); err != nil {
		return unknown(false, "ReceiptRemoveFailed", "system proxy was restored but its receipt could not be cleared"), err
	}
	return a.schema.factFrom(back, nil, false, "", "", nil), nil
}

func (a *Adapter) repairLocked(store Store, action string) (session.ResourceFact, error) {
	current, err := store.Read()
	if err != nil {
		return unknown(false, "SystemProxyReadFailed", "could not read system proxy settings"), err
	}
	if err := a.schema.validSnapshot(current); err != nil {
		return unknown(false, "SystemProxyValueInvalid", "one or more system proxy settings are invalid"), err
	}
	r, err := loadReceipt(a.receiptPath, a.schema)
	if err != nil {
		return a.schema.factFrom(current, nil, false, "InvalidReceipt", "the saved system proxy receipt cannot be trusted", nil), err
	}
	if r == nil {
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	owners := a.schema.classify(current, r)
	if action == "keepCurrent" {
		if err := removeReceipt(a.receiptPath); err != nil {
			return unknown(false, "ReceiptRemoveFailed", "could not clear the system proxy receipt"), err
		}
		return a.schema.factFrom(current, nil, false, "", "", nil), nil
	}
	if err := a.schema.writeBack(store, r.Original, current, a.schema.differing(current, r.Original)); err != nil {
		return a.schema.factFrom(current, r, false, "RepairFailed", "could not restore the saved original system proxy values", &owners), err
	}
	back, err := store.Read()
	if err != nil {
		return unknown(false, "SystemProxyReadbackFailed", "could not verify the repaired system proxy"), err
	}
	if len(a.schema.differing(back, r.Original)) != 0 {
		after := a.schema.classify(back, r)
		return a.schema.factFrom(back, r, false, "ExternalConflict", "settings changed during explicit repair; the remaining values were not overwritten", &after), ErrConflict
	}
	if err := removeReceipt(a.receiptPath); err != nil {
		return unknown(false, "ReceiptRemoveFailed", "the original settings were restored but the receipt could not be cleared"), err
	}
	return a.schema.factFrom(back, nil, false, "", "", nil), nil
}

func (sc Schema) writeBack(store Store, original, expected Snapshot, fields []string) error {
	selected := make(map[string]bool, len(fields))
	for _, field := range fields {
		selected[field] = true
	}
	var errs []error
	for i := len(sc.Fields) - 1; i >= 0; i-- {
		field := sc.Fields[i]
		if !selected[field] {
			continue
		}
		now, err := store.Read()
		if err != nil {
			errs = append(errs, fmt.Errorf("re-read system proxy settings before restoring %s: %w", field, err))
			continue
		}
		if !now[field].Equal(expected[field]) {
			continue
		}
		if err := store.Write(field, original[field]); err != nil {
			errs = append(errs, fmt.Errorf("restore system proxy settings %s: %w", field, err))
		}
	}
	store.Notify()
	return errors.Join(errs...)
}

func loadReceipt(path string, sc Schema) (*receipt, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxReceipt {
		return nil, fmt.Errorf("%w: receipt size is invalid", ErrInvalidReceipt)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var r receipt
	if err := decoder.Decode(&r); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidReceipt, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrInvalidReceipt)
	}
	if r.Version != receiptVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidReceipt, r.Version)
	}
	switch r.Stage {
	case stagePending, stageApplied, stageRestoring, stageUnresolved:
	default:
		return nil, fmt.Errorf("%w: unknown receipt stage", ErrInvalidReceipt)
	}
	if err := sc.validSnapshot(r.Original); err != nil {
		return nil, fmt.Errorf("%w: original snapshot: %v", ErrInvalidReceipt, err)
	}
	if err := sc.validSnapshot(r.Desired); err != nil {
		return nil, fmt.Errorf("%w: desired snapshot: %v", ErrInvalidReceipt, err)
	}
	if r.Previous != nil {
		if err := sc.validSnapshot(r.Previous); err != nil {
			return nil, fmt.Errorf("%w: previous snapshot: %v", ErrInvalidReceipt, err)
		}
	}
	if len(r.Reason) > 4096 {
		return nil, fmt.Errorf("%w: reason is too large", ErrInvalidReceipt)
	}
	return &r, nil
}

func saveReceipt(path string, sc Schema, r *receipt) error {
	if r.Version != receiptVersion || sc.validSnapshot(r.Original) != nil || sc.validSnapshot(r.Desired) != nil {
		return errors.New("refusing to save an invalid system proxy receipt")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxReceipt {
		return errors.New("system proxy receipt exceeds size limit")
	}
	return localhost.WritePrivate(path, data)
}

func removeReceipt(path string) error { return localhost.RemovePrivate(path) }

func (sc Schema) classify(current Snapshot, r *receipt) ownership {
	result := ownership{ours: []string{}, external: []string{}, unknown: []string{}}
	for _, field := range sc.Fields {
		now, original := current[field], r.Original[field]
		if !r.trusted() {
			if !now.Equal(original) {
				result.unknown = append(result.unknown, field)
			}
			continue
		}
		switch {
		case now.Equal(original):
		case r.wrote(field, now):
			result.ours = append(result.ours, field)
		default:
			result.external = append(result.external, field)
		}
	}
	return result
}

func (sc Schema) factFrom(current Snapshot, r *receipt, requested bool, code, message string, owners *ownership) session.ResourceFact {
	state, target := sc.State(current)
	fact := session.ResourceFact{Requested: requested, Observed: state, Owner: session.OwnerNone, Target: target}
	if r == nil {
		// Without a receipt MimoX owns nothing, whatever the values are.
		if fact.Observed != session.ResourceOff {
			fact.Owner = session.OwnerExternal
		}
	} else {
		if owners == nil {
			value := sc.classify(current, r)
			owners = &value
		}
		switch {
		case len(owners.unknown) != 0 || fact.Observed == session.ResourceUnknown:
			fact.Owner = session.OwnerUnknown
			if code == "" {
				code, message = "OwnershipUnresolved", "the receipt cannot prove which system proxy settings belong to MimoX"
			}
		case len(owners.ours) != 0 && len(owners.external) != 0:
			fact.Owner = session.OwnerMixed
			if code == "" {
				code, message = "ExternalConflict", "external and MimoX-owned system proxy settings are mixed"
			}
		case len(owners.ours) != 0:
			fact.Owner = session.OwnerMimoX
		case len(owners.external) != 0:
			fact.Owner = session.OwnerExternal
		case fact.Observed == session.ResourceOn:
			fact.Owner = session.OwnerExternal
		}
	}
	if code != "" {
		fact.Reason = &session.ResourceReason{Code: code, Stage: "systemProxy", Message: message}
		if owners != nil {
			fields := append(append(append([]string{}, owners.ours...), owners.external...), owners.unknown...)
			fact.Reason.Fields = fields
		}
	}
	return fact
}

// currentProxyTarget names the endpoint the current values send traffic to.
func currentProxyTarget(current Snapshot) string {
	if enabled, ok := current["ProxyEnable"].dword(); ok && enabled != 0 {
		return current["ProxyServer"].stringValue()
	}
	return current["AutoConfigURL"].stringValue()
}

func observed(current Snapshot) string {
	enable := current["ProxyEnable"]
	if enable.Present && (enable.Type != TypeDWORD || len(enable.Data) != 4) {
		return session.ResourceUnknown
	}
	pac := current["AutoConfigURL"]
	if pac.Present && pac.Type != TypeSZ && pac.Type != TypeExpandSZ {
		return session.ResourceUnknown
	}
	if pac.Present && len(pac.Data)%2 != 0 {
		return session.ResourceUnknown
	}
	enabled, ok := enable.dword()
	if ok && enabled != 0 || pac.stringValue() != "" {
		return session.ResourceOn
	}
	if !enable.Present || ok && enabled == 0 {
		return session.ResourceOff
	}
	return session.ResourceUnknown
}

func (v Value) dword() (uint32, bool) {
	if !v.Present || v.Type != TypeDWORD || len(v.Data) != 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(v.Data), true
}

func (v Value) stringValue() string {
	if !v.Present || v.Type != TypeSZ && v.Type != TypeExpandSZ || len(v.Data)%2 != 0 {
		return ""
	}
	raw := make([]uint16, len(v.Data)/2)
	for i := range raw {
		raw[i] = binary.LittleEndian.Uint16(v.Data[i*2:])
		if raw[i] == 0 {
			raw = raw[:i]
			break
		}
	}
	return string(utf16.Decode(raw))
}

func desired(port int) Snapshot {
	return Snapshot{
		"ProxyEnable":   DWORD(1),
		"ProxyServer":   SZ(fmt.Sprintf("127.0.0.1:%d", port)),
		"ProxyOverride": SZ(DefaultBypass),
		"AutoConfigURL": {},
	}
}

func DWORD(value uint32) Value {
	data := make([]byte, 4)
	binary.LittleEndian.PutUint32(data, value)
	return Value{Present: true, Type: TypeDWORD, Data: data}
}

func SZ(value string) Value {
	units := append(utf16.Encode([]rune(value)), 0)
	data := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(data[i*2:], unit)
	}
	return Value{Present: true, Type: TypeSZ, Data: data}
}

func cloneSnapshot(source Snapshot) Snapshot {
	copy := make(Snapshot, len(source))
	for key, value := range source {
		value.Data = append([]byte(nil), value.Data...)
		copy[key] = value
	}
	return copy
}

func (sc Schema) differing(left, right Snapshot) []string {
	var fields []string
	for _, field := range sc.Fields {
		if !left[field].Equal(right[field]) {
			fields = append(fields, field)
		}
	}
	return fields
}

func (sc Schema) snapshotsEqual(left, right Snapshot) bool {
	return len(sc.differing(left, right)) == 0
}

func (a *Adapter) unavailable(requested bool) session.ResourceFact {
	why := a.why
	if why == "" {
		why = "system proxy capture is unavailable on this platform"
	}
	return session.ResourceFact{
		Requested: requested, Observed: session.ResourceUnavailable, Owner: session.OwnerNone,
		Reason: &session.ResourceReason{Code: "Unsupported", Stage: "systemProxy", Message: why},
	}
}

func unknown(requested bool, code, message string) session.ResourceFact {
	return session.ResourceFact{
		Requested: requested, Observed: session.ResourceUnknown, Owner: session.OwnerUnknown,
		Reason: &session.ResourceReason{Code: code, Stage: "systemProxy", Message: message},
	}
}

func emptySnapshot() Snapshot {
	return Snapshot{
		"ProxyEnable":   {},
		"ProxyServer":   {},
		"ProxyOverride": {},
		"AutoConfigURL": {},
	}
}
