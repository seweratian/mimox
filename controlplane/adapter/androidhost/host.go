// Package androidhost adapts the Android VpnService host to the session.
//
// The control plane runs as a library inside the app's :core process. The
// host bridge owns everything Android owns: VPN consent, the TUN descriptor,
// the foreground service and the stock core linked into the process. This
// package owns the deployment artifacts, the decision to start or stop, and
// the R6 rule that a revocation wins over any start still in flight.
package androidhost

import (
	"context"
	"errors"
	"fmt"
)

// Grant states as the host reports VPN consent.
const (
	GrantGranted = "granted"
	GrantRevoked = "revoked"
	GrantUnknown = "unknown"
)

// StartRequest is everything the host needs to start the stock core for one
// deployment. The config has no controller and no TUN descriptor: the host
// injects its private controller socket, Secret and the VpnService TUN.
type StartRequest struct {
	DeploymentID     string `json:"deploymentId"`
	HomeDir          string `json:"homeDir"`
	ConfigPath       string `json:"configPath"`
	XrayPath         string `json:"xrayPath,omitempty"`
	ControllerSocket string `json:"controllerSocket"`
	Secret           string `json:"secret"`
	// GrantEpoch is the host's own grant epoch, as last reported to the
	// adapter, that this start was issued under. The host refuses any start
	// whose epoch is not its current one (StaleGrantEpoch).
	GrantEpoch uint64 `json:"grantEpoch,string"`
}

// HostState is the host's independent readback of its three resources.
// Each resource is a session.Resource* value: on, off, starting, stopping
// or unknown.
type HostState struct {
	Grant             string `json:"grant"`
	DeploymentID      string `json:"deploymentId,omitempty"`
	VPNInterface      string `json:"vpnInterface"`
	ForegroundService string `json:"foregroundService"`
	Core              string `json:"coreResource"`
}

// HostBridge is the narrow platform boundary. Implementations must not call
// back into the adapter, and every call may run on any goroutine.
type HostBridge interface {
	SetMode(ctx context.Context, deploymentID, mode string) error
	// Validate checks the configs with the linked stock core, without starting.
	Validate(context.Context, StartRequest) error
	// Start establishes the VPN, the foreground service and the core. A
	// failed start releases whatever it created before returning.
	Start(context.Context, StartRequest) error
	// Stop releases all three resources. Repeated calls are harmless.
	Stop(context.Context) error
	Observe(context.Context) (HostState, error)
}

// HostError is a structured refusal from the platform, such as
// PermissionDenied when the user declined VPN consent.
type HostError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *HostError) Error() string { return e.Code + ": " + e.Message }

// ErrRevoked reports that VPN consent was revoked; no start is admitted
// until the host reports a new grant.
var ErrRevoked = errors.New("VPN permission was revoked")

// ErrStaleEpoch reports a grant or revocation older than one already seen.
var ErrStaleEpoch = errors.New("stale VPN grant epoch")

// ErrArtifact reports a deployment whose artifacts are not this adapter's.
var ErrArtifact = errors.New("deployment artifacts are invalid")

func artifactError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrArtifact, fmt.Sprintf(format, args...))
}
