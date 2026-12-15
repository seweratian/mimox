// Package session coordinates deployments through a single durable writer.
package session

import (
	"context"
	"encoding/json"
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
	ProfileID   Counter           `json:"profileId,omitempty"`
	Group       string            `json:"group,omitempty"`
	Member      string            `json:"member,omitempty"`
	SystemProxy *bool             `json:"systemProxy,omitempty"`
	Action      string            `json:"action,omitempty"`
	Privileged  *PrivilegedIntent `json:"privileged,omitempty"`
}

// Inbounds come only from validated app settings, never from profile YAML.
type Inbounds struct {
	Mixed, HTTP, SOCKS      int
	Address, User, Password string
}

// Candidate is a compiled plan and its input bindings, before host adaptation.
type Candidate struct {
	PreferredNode string
	// SelectorOptions maps each select group in the compiled plan to its static members.
	SelectorOptions map[string][]string
	PrimaryGroup    string
	GroupOrder      []string
	Inbounds        Inbounds
	PlanID          string
	Plan, Bindings  map[string]any
	Unbound         []string
	Selections      map[string]string
}

// Planner resolves a profile into a fresh candidate. Rollback never calls it.
type Planner func(context.Context, int64) (Candidate, error)

// Deployment is a private receipt for exact, restorable engine artifacts.
// It is persisted by the session store and deliberately omitted from API views.
type Deployment struct {
	PreferredNode       string            `json:"preferredNode,omitempty"`
	HTTPPort            int               `json:"httpPort,omitempty"`
	SocksPort           int               `json:"socksPort,omitempty"`
	LANAddress          string            `json:"lanAddress,omitempty"`
	ID                  string            `json:"deploymentId"`
	PlanID              string            `json:"planId"`
	ProfileID           int64             `json:"profileId,string"`
	ConfigPath          string            `json:"configPath"`
	XrayPath            string            `json:"xrayPath,omitempty"`
	WorkDir             string            `json:"workDir"`
	ControllerAddr      string            `json:"controllerAddr"`
	ControllerSecret    string            `json:"controllerSecret"`
	ConfigSHA256        string            `json:"configSha256"`
	XraySHA256          string            `json:"xraySha256,omitempty"`
	MixedPort           int               `json:"mixedPort"`
	PrivilegedSocksPort int               `json:"privilegedSocksPort,omitempty"`
	PrivilegedSocksUser string            `json:"privilegedSocksUser,omitempty"`
	PrivilegedSocksPass string            `json:"privilegedSocksPass,omitempty"`
	Bindings            map[string]any    `json:"bindings"`
	Selections          map[string]string `json:"selections"`
	GroupOrder          []string          `json:"groupOrder,omitempty"`
}

// DeploymentView is the verified portion of a deployment safe for clients.
type DeploymentView struct {
	XrayActive bool              `json:"xrayActive"`
	ID         string            `json:"deploymentId"`
	PlanID     string            `json:"planId"`
	ProfileID  Counter           `json:"profileId"`
	MixedPort  int               `json:"mixedPort"`
	Selections map[string]string `json:"selections"`
}

// Observation describes the actual owned processes and selected members.
type Observation struct {
	Running      bool
	DeploymentID string
	Selections   map[string]string
}

// EngineAdapter performs the external actions for one owned engine stack.
// Observe confirms the actual stack, and Stop returns after releasing it.
type EngineAdapter interface {
	Prepare(context.Context, Candidate) (Deployment, error)
	Activate(context.Context, Deployment) error
	Observe(context.Context) (Observation, error)
	Select(context.Context, string, string) error
	Stop(context.Context) error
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
}

// Receipt is the durable, replayable outcome of a submitted request.
type Receipt struct {
	ClientID        string          `json:"clientId"`
	RequestID       string          `json:"requestId"`
	Command         string          `json:"command"`
	Status          string          `json:"status"`
	Generation      Counter         `json:"generation"`
	CatalogEpoch    Counter         `json:"catalogEpoch"`
	Failure         *Fault          `json:"failure,omitempty"`
	RecoveryFailure *Fault          `json:"recoveryFailure,omitempty"`
	Active          *DeploymentView `json:"active,omitempty"`
	Capabilities    Capabilities    `json:"capabilities"`
	Resources       Resources       `json:"resources"`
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
}

// ReconnectIntent is the session last confirmed running, kept so a daemon
// that restarts (a router reboot) can start it again. Only an explicit stop
// clears it; a shutdown keeps it.
type ReconnectIntent struct {
	CatalogEpoch Counter `json:"catalogEpoch"`
	ProfileID    int64   `json:"profileId,string"`
	SystemProxy  bool    `json:"systemProxy"`
}

// Storage commits complete journal images atomically. An absent file is a
// valid zero State. Implementations retain no mutable references to input.
type Storage interface {
	Load(context.Context) (State, error)
	Save(context.Context, State) error
}
