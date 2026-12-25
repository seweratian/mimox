// Package session coordinates deployments through a single durable writer.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// Counter is a nonnegative 64-bit protocol value carried as a decimal string.
type Counter int64

func (n Counter) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatInt(int64(n), 10))
}
func (n *Counter) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("expected decimal string: %w", err)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 || strconv.FormatInt(value, 10) != raw {
		return fmt.Errorf("invalid counter decimal string")
	}
	*n = Counter(value)
	return nil
}

// Request identifies one immutable command within a catalog epoch.
type Request struct {
	ClientID           string  `json:"clientId"`
	RequestID          string  `json:"requestId"`
	CatalogEpoch       Counter `json:"catalogEpoch"`
	ExpectedGeneration Counter `json:"expectedGeneration"`
	Command            string  `json:"command"`
	Payload            Payload `json:"payload"`
}

// Payload describes the desired profile, capture intent or online group change.
type Payload struct {
	ProfileID Counter `json:"profileId,omitempty"`
	Group     string  `json:"group,omitempty"`
	Member    string  `json:"member,omitempty"`
	// Path selects Member, which may sit in a nested group of Group, by
	// switching every group on the shortest path from Group down to it.
	Path       bool              `json:"path,omitempty"`
	Capture    *bool             `json:"systemProxy,omitempty"`
	Action     string            `json:"action,omitempty"`
	Privileged *PrivilegedChoice `json:"privileged,omitempty"`
}

// LANInbound starts the name of every listener other devices connect to.
const LANInbound = "mimox-lan-"

// Inbounds come only from validated app settings, never from profile YAML.
type Inbounds struct {
	Mixed, HTTP, SOCKS      int
	Address, User, Password string
}

// SelectionIntent is the choice a deployment replays for one group. Fixed
// pins a URLTest or Fallback group; a Selector choice is never fixed.
type SelectionIntent struct {
	Member string `json:"member"`
	Fixed  bool   `json:"fixed,omitempty"`
	// Runtime marks a proxy a provider loads at run time, and Provider the
	// one proxy provider it was chosen from, when that was known. A choice
	// keeps them from the compiler or the selection that made it, through
	// the journal, a replay and a provider retry; what the engine shows
	// does not carry them.
	Runtime  bool   `json:"runtime,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// Warning reports s for group with its whole identity.
func (s SelectionIntent) Warning(group, code, reason string) SelectionWarning {
	return SelectionWarning{Group: group, Member: s.Member, Fixed: s.Fixed, Runtime: s.Runtime, Provider: s.Provider, Code: code, Reason: reason}
}

// SelectionWarning reports a saved choice a deployment does not apply, or a
// provider that has not delivered the members a choice needs.
type SelectionWarning struct {
	Group  string `json:"group"`
	Member string `json:"member"`
	Fixed  bool   `json:"fixed,omitempty"`
	// Runtime and Provider are the choice's, so a choice that waits for a
	// provider is retried as the runtime proxy it was.
	Runtime  bool   `json:"runtime,omitempty"`
	Provider string `json:"provider,omitempty"`
	// Code is SelectionStale, ProviderFailed, PreferredNodeUnapplied,
	// PreferredNodeAmbiguous, AmbiguousRuntimeMember,
	// PendingSelectionUnsynced or PendingSelectionDiscarded.
	Code string `json:"code"`
	// Reason is group_missing, node_deleted, member_missing, not_selectable,
	// fixed_unhealthy, provider_initial_failed, provider_update_failed,
	// provider_update_in_flight, primary_unbound, not_reachable, ambiguous,
	// runtime_changed, provider_changed, catalog_unavailable or
	// selection_rejected.
	Reason string `json:"reason"`
	// PendingProviders are "<kind>:<name>" keys, such as "proxy:sub-a".
	PendingProviders []string `json:"pendingProviders,omitempty"`
}

// ProviderMeta describes one proxy or rule provider of a deployment.
type ProviderMeta struct {
	Kind        string `json:"kind"`        // "proxy" | "rule"
	Name        string `json:"name"`        // provider name
	VehicleType string `json:"vehicleType"` // "http" | "file" | "inline" | "compatible"
	// Interval in seconds; an HTTP provider with a positive interval is
	// refreshed by the engine itself and is never updated by MimoX.
	Interval int `json:"interval"`
}

// DeploymentIdentity maps runtime names back to stable catalog identities.
type DeploymentIdentity struct {
	NodeIDByName map[string]int64 `json:"nodeIdByName,omitempty"`
	// GroupProviders lists the proxy providers each group uses.
	GroupProviders map[string][]string `json:"groupProviders,omitempty"`
	// Providers is keyed by "<kind>:<name>".
	Providers map[string]ProviderMeta `json:"providers,omitempty"`
}

// ProviderKey is the "<kind>:<name>" key of a provider.
func ProviderKey(kind, name string) string { return kind + ":" + name }

// Candidate is a compiled plan and its input bindings, before host adaptation.
type Candidate struct {
	ProfileID      int64
	AutoGroup      string // the control group while the profile binds none
	HonorsBinding  bool   // whether the group bound to the profile counts
	GroupOrder     []string
	Inbounds       Inbounds
	PlanID         string
	Plan, Bindings map[string]any
	Unbound        []string
	Selections     map[string]SelectionIntent
	// Warnings are choices the compiler could not apply.
	Warnings []SelectionWarning
	Identity DeploymentIdentity
	// ForcedGroups are the policy groups that need a listener of their own,
	// for the programs forced through them.
	ForcedGroups []string
}

// Planner resolves a profile into a fresh candidate. Rollback never calls it.
type Planner func(context.Context, int64) (Candidate, error)

// Deployment is a private receipt for exact, restorable engine artifacts.
// It is persisted by the session store and deliberately omitted from API views.
type Deployment struct {
	HTTPPort            int    `json:"httpPort,omitempty"`
	SocksPort           int    `json:"socksPort,omitempty"`
	LANAddress          string `json:"lanAddress,omitempty"`
	ID                  string `json:"deploymentId"`
	PlanID              string `json:"planId"`
	ProfileID           int64  `json:"profileId,string"`
	ConfigPath          string `json:"configPath"`
	XrayPath            string `json:"xrayPath,omitempty"`
	WorkDir             string `json:"workDir"`
	ControllerAddr      string `json:"controllerAddr"`
	ControllerSecret    string `json:"controllerSecret"`
	ConfigSHA256        string `json:"configSha256"`
	XraySHA256          string `json:"xraySha256,omitempty"`
	MixedPort           int    `json:"mixedPort"`
	PrivilegedSocksPort int    `json:"privilegedSocksPort,omitempty"`
	// ReadyProbePort is the private DIRECT SOCKS listener that proves the
	// engine left its loading state.
	ReadyProbePort int `json:"readyProbePort,omitempty"`
	// ProviderCache is the deployment's provider cache generation,
	// relative to WorkDir; it is committed once the engine is ready.
	ProviderCache       string `json:"providerCache,omitempty"`
	PrivilegedSocksUser string `json:"privilegedSocksUser,omitempty"`
	PrivilegedSocksPass string `json:"privilegedSocksPass,omitempty"`
	// GroupPorts are the private listeners whose traffic goes through one
	// policy group whatever the rules say; they take the same account.
	GroupPorts map[string]int `json:"groupPorts,omitempty"`
	Bindings   map[string]any `json:"bindings"`
	// Selections are the intents the engine confirmed for this deployment.
	Selections map[string]SelectionIntent `json:"selections"`
	// SelectionWarnings are what the last activation or provider reconcile
	// left unapplied; CompileWarnings are the compiler's and PreferExit's.
	SelectionWarnings []SelectionWarning `json:"selectionWarnings,omitempty"`
	CompileWarnings   []SelectionWarning `json:"compileWarnings,omitempty"`
	GroupOrder        []string           `json:"groupOrder,omitempty"`
	AutoGroup         string             `json:"autoGroup,omitempty"`
	HonorsBinding     bool               `json:"honorsBinding,omitempty"`
	Identity          DeploymentIdentity `json:"identity"`
}

// DeploymentView is the verified portion of a deployment safe for clients.
type DeploymentView struct {
	XrayActive        bool               `json:"xrayActive"`
	ID                string             `json:"deploymentId"`
	PlanID            string             `json:"planId"`
	ProfileID         Counter            `json:"profileId"`
	AutoGroup         string             `json:"-"`
	HonorsBinding     bool               `json:"-"`
	MixedPort         int                `json:"mixedPort"`
	LANAddress        string             `json:"lanAddress,omitempty"` // where other devices connect
	Selections        map[string]string  `json:"selections"`           // group -> member
	SelectionWarnings []SelectionWarning `json:"selectionWarnings,omitempty"`
}

// ObservedGroup is one proxy group as the running engine reports it.
type ObservedGroup struct {
	Type  string   `json:"type"`            // "Selector" | "URLTest" | "Fallback" | "LoadBalance" | ...
	Now   string   `json:"now,omitempty"`   // current member; empty for LoadBalance
	Fixed string   `json:"fixed,omitempty"` // a URLTest or Fallback pin; empty when automatic
	All   []string `json:"all,omitempty"`   // every member the engine knows
}

// Observation describes the actual owned processes and their groups.
type Observation struct {
	Running      bool                     `json:"running"`
	DeploymentID string                   `json:"deploymentId"`
	Groups       map[string]ObservedGroup `json:"groups"`
}

// ActivateResult is what an activation or provider reconcile actually
// applied, and the choices it left unapplied.
type ActivateResult struct {
	AppliedSelections map[string]SelectionIntent `json:"appliedSelections"`
	Warnings          []SelectionWarning         `json:"warnings,omitempty"`
}

// EngineAdapter performs the external actions for one owned engine stack.
// Observe confirms the actual stack, and Stop returns after releasing it.
type EngineAdapter interface {
	Prepare(context.Context, Candidate) (Deployment, error)
	// Activate starts d and replays its selections and warnings.
	Activate(context.Context, Deployment) (ActivateResult, error)
	Observe(context.Context) (Observation, error)
	Select(ctx context.Context, group, member string) error
	// Unpin returns a URLTest or Fallback group to automatic selection.
	Unpin(ctx context.Context, group string) error
	// ReconcileProviders updates the providers MimoX may update and replays
	// the choices that waited for them.
	ReconcileProviders(ctx context.Context, d Deployment) (ActivateResult, error)
	// ProviderMembers lists the proxy names each loaded proxy provider holds.
	ProviderMembers(context.Context) (map[string][]string, error)
	Stop(context.Context) error
}

// Selection writes the catalog refuses for good: a retry never succeeds.
var (
	ErrEpochMismatch = errors.New("the catalog epoch changed")
	// ErrSelectionRejected is a choice the catalog refuses to store, such as
	// a node that was deleted or a profile that is gone.
	ErrSelectionRejected = errors.New("the catalog refused the selection")
)

// PendingSelectionEntry is a group's latest confirmed choice that the
// catalog could not save, kept per "<profileId>:<group>". Any later write
// to the group first settles it, so it never outlives a newer choice.
type PendingSelectionEntry struct {
	ProfileID    int64   `json:"profileId,string"`
	Group        string  `json:"group"`
	CatalogEpoch Counter `json:"catalogEpoch"`
	// MemberJSON is the catalog member to store; empty for a Delete.
	MemberJSON      json.RawMessage `json:"memberJson,omitempty"`
	Intent          SelectionIntent `json:"intent"`
	Delete          bool            `json:"delete,omitempty"`
	UpdatedAtUnixMs int64           `json:"updatedAtUnixMs,string"`
}

// SelectionPersister stores selections in the catalog. It only runs catalog
// transactions: it never calls back into the Coordinator or takes the API
// gate. A write refused with ErrEpochMismatch or ErrSelectionRejected can
// never succeed; any other error may succeed on a retry.
type SelectionPersister interface {
	// Member names member of group by its catalog identity in dep, and
	// reports whether that is a proxy a provider loads at run time. sources
	// are the proxy providers of group that hold the name, when known.
	Member(dep Deployment, group, member string, sources []string) (json.RawMessage, bool, error)
	// Write stores member as group's choice in profileID, or deletes the
	// choice when member is nil, if the catalog is still in epoch.
	Write(ctx context.Context, profileID int64, group string, epoch Counter, member json.RawMessage, fixed bool) error
}

// StartupCleaner can independently identify and release leftovers using
// exact deployment facts. It must never signal an unproven external process.
type StartupCleaner interface {
	CleanupStartup(context.Context, []Deployment) error
}

// Fault describes the stage at which an accepted command failed.
type Fault struct {
	Code    string `json:"code"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
	Reason  string `json:"reason,omitempty"` // see the Reason constants
}

// Error implements error, in the form of wire.Error.
func (f Fault) Error() string {
	if f.Reason != "" {
		return f.Code + " (" + f.Reason + "): " + f.Message
	}
	return f.Code + ": " + f.Message
}

// Receipt is the durable, replayable outcome of a submitted request.
type Receipt struct {
	ClientID        string  `json:"clientId"`
	RequestID       string  `json:"requestId"`
	Command         string  `json:"command"`
	Status          string  `json:"status"`
	Generation      Counter `json:"generation"`
	CatalogEpoch    Counter `json:"catalogEpoch"`
	Failure         *Fault  `json:"failure,omitempty"`
	RecoveryFailure *Fault  `json:"recoveryFailure,omitempty"`
	// Durability is "durable" once the outcome is on disk, "volatile" when
	// its journal write failed, and "unknown" when the process stopped first.
	Durability   string          `json:"durability,omitempty"`
	Active       *DeploymentView `json:"active,omitempty"`
	Capabilities Capabilities    `json:"capabilities"`
	Resources    Resources       `json:"resources"`
	// Changed lists the groups a select changed, innermost first.
	Changed []string `json:"changed,omitempty"`
}

// Snapshot is an atomic view of session state and its watch cursor.
type Snapshot struct {
	InstanceID   string          `json:"instanceId"`
	EventSeq     Counter         `json:"eventSeq"`
	Generation   Counter         `json:"generation"`
	CatalogEpoch Counter         `json:"catalogEpoch"`
	Status       string          `json:"status"`
	Active       *DeploymentView `json:"active,omitempty"`
	Operation    *Receipt        `json:"operation,omitempty"`
	Fault        *Fault          `json:"fault,omitempty"`
	Capabilities Capabilities    `json:"capabilities"`
	Resources    Resources       `json:"resources"`
	// BlockedPrograms are the patterns of the process rules in use whose
	// policy group this deployment does not have.
	BlockedPrograms []string `json:"blockedPrograms,omitempty"`
}

// Cursor is valid for one running daemon instance and one retained event window.
type Cursor struct {
	InstanceID string  `json:"instanceId"`
	EventSeq   Counter `json:"eventSeq"`
}

// Event contains a new durable snapshot and the receipt that triggered it.
type Event struct {
	Snapshot
	Receipt *Receipt `json:"receipt,omitempty"`
}

// ProtocolError is a request rejection before any new receipt is accepted.
type ProtocolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *ProtocolError) Error() string { return e.Code + ": " + e.Message }

// Record is persisted scope information and the rollback facts for an operation.
type Record struct {
	Digest  string      `json:"digest"`
	Receipt Receipt     `json:"receipt"`
	Before  *Deployment `json:"before,omitempty"`
	Desired *Deployment `json:"desired,omitempty"`
}

// State is the private on-disk journal image.
type State struct {
	Cleanup          []Deployment      `json:"cleanup,omitempty"`
	Generation       Counter           `json:"generation"`
	Status           string            `json:"status"`
	Active           *Deployment       `json:"active,omitempty"`
	Fault            *Fault            `json:"fault,omitempty"`
	Capabilities     Capabilities      `json:"capabilities"`
	Resources        Resources         `json:"resources"`
	PrivilegedIntent *PrivilegedIntent `json:"privilegedIntent,omitempty"`
	Reconnect        *ReconnectIntent  `json:"reconnect,omitempty"`
	Records          []Record          `json:"records"`
	// PendingSelectionSync holds confirmed choices not yet in the catalog.
	PendingSelectionSync map[string]PendingSelectionEntry `json:"pendingSelectionSync,omitempty"`
}

// ReconnectIntent is the session last confirmed running, kept so a daemon
// that restarts (a router reboot) can start it again. Only an explicit stop
// clears it; a shutdown keeps it.
type ReconnectIntent struct {
	CatalogEpoch Counter `json:"catalogEpoch"`
	ProfileID    int64   `json:"profileId,string"`
	Capture      bool    `json:"systemProxy"`
}

// Storage commits complete journal images atomically. An absent file is a
// valid zero State. Implementations retain no mutable references to input.
type Storage interface {
	Load(context.Context) (State, error)
	Save(context.Context, State) error
}
