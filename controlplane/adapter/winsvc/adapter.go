package winsvc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/seweratian/mimox/controlplane/session"
)

const privilegedStage = "privileged"

// Adapter implements session.PrivilegedAdapter over mimox-svc protocol v5.
type Adapter struct {
	dataDir string
	client  Client
	mu      sync.Mutex
}

var _ session.PrivilegedAdapter = (*Adapter)(nil)

// New creates a Windows privileged capture adapter targeting pipeName (or
// DefaultPipeName when empty).
func New(dataDir, pipeName string) (*Adapter, error) {
	return NewWithClient(dataDir, LineClient{Transport: PipeTransport{PipeName: pipeName}})
}

// NewWithClient constructs an adapter with an injectable Client (for tests).
func NewWithClient(dataDir string, client Client) (*Adapter, error) {
	if dataDir == "" {
		return nil, errors.New("privileged adapter data directory is required")
	}
	if client == nil {
		return nil, errors.New("privileged service client is required")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	return &Adapter{dataDir: root, client: client}, nil
}

// Capabilities probes mimox-svc and classifies install, permission, protocol
// version and NDIS driver availability.
func (a *Adapter) Capabilities(ctx context.Context) session.PrivilegedCapabilities {
	resp, err := a.client.Call(ctx, Request{Cmd: "status"})
	if err != nil {
		code, _ := classifyError(err)
		return session.PrivilegedCapabilities{
			ServiceAvailable: false,
			Reason:           code,
		}
	}
	if resp.Version != ProtocolVersion {
		return session.PrivilegedCapabilities{
			ServiceAvailable: true,
			ServiceVersion:   resp.Version,
			Reason:           "ProtocolMismatch",
		}
	}
	return session.PrivilegedCapabilities{
		ServiceAvailable:   true,
		ServiceVersion:     resp.Version,
		TunSupported:       true,
		ProxifierSupported: true,
		NdisAvailable:      resp.Ndis,
	}
}

func observedMode(resp Response) string {
	switch {
	case resp.Running && resp.Only:
		return session.PrivilegedTunOnly
	case resp.Running:
		return session.PrivilegedTun
	case resp.Proxify:
		return session.PrivilegedProxify
	default:
		return session.PrivilegedOff
	}
}

func targetFor(mode, deploymentID string) string {
	return mode + ":" + deploymentID
}

func classifyError(err error) (code, message string) {
	switch {
	case errors.Is(err, ErrServiceNotInstalled):
		return "ServiceNotInstalled", "mimox-svc is not installed or not running"
	case errors.Is(err, ErrAccessDenied):
		return "AccessDenied", "access denied to the mimox-svc named pipe"
	case errors.Is(err, ErrUnsupportedPlatform):
		return "Unsupported", "Windows privileged capture is unavailable on this platform"
	default:
		return "ServiceUnavailable", err.Error()
	}
}

func unavailableResource(requested bool, code, message string) session.ResourceFact {
	return session.ResourceFact{
		Requested: requested,
		Observed:  session.ResourceUnavailable,
		Owner:     session.OwnerNone,
		Reason:    &session.ResourceReason{Code: code, Stage: privilegedStage, Message: message},
	}
}

// unownedRun describes a running service whose run this control plane
// cannot prove it started: nothing recorded (External), a different mode
// (Mixed), a recorded run that is gone (External: the service restarted or
// another client started it again), or no run ID to compare (Unknown).
func unownedRun(receipt *ownershipReceipt, resp Response) session.ResourceFact {
	mode := observedMode(resp)
	fact := session.ResourceFact{Observed: session.ResourceOn, Owner: session.OwnerExternal, Target: mode}
	reason := func(code, msg string) *session.ResourceReason {
		return &session.ResourceReason{Code: code, Stage: privilegedStage, Message: msg}
	}
	switch {
	case receipt == nil:
		fact.Reason = reason("ExternalConflict", fmt.Sprintf("mimox-svc is already running %s outside this control plane", mode))
	case receipt.Mode != mode:
		fact.Owner = session.OwnerMixed
		fact.Reason = reason("ExternalConflict", fmt.Sprintf("mimox-svc is running %s instead of owned mode %s", mode, receipt.Mode))
	case receipt.RunID == "":
		fact.Owner = session.OwnerUnknown
		fact.Reason = reason("OwnershipUnverified", fmt.Sprintf("mimox-svc runs %s but MimoX has no run ID proving it started it", mode))
	default:
		fact.Reason = reason("ExternalConflict", fmt.Sprintf("mimox-svc runs %s as a different run than the one MimoX started", mode))
	}
	return fact
}

// Observe reads mimox-svc status and compares it against the private ownership receipt.
func (a *Adapter) Observe(ctx context.Context, deployment *session.Deployment, intent *session.PrivilegedIntent) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.observeLocked(ctx, deployment, intent)
}

func (a *Adapter) observeLocked(ctx context.Context, deployment *session.Deployment, intent *session.PrivilegedIntent) (session.ResourceFact, error) {
	requested := intent != nil && intent.Mode != "" && intent.Mode != session.PrivilegedOff
	receipt, receiptErr := a.loadReceipt()
	if receiptErr != nil {
		return session.ResourceFact{
			Requested: requested,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "InvalidReceipt", Stage: privilegedStage, Message: receiptErr.Error()},
		}, receiptErr
	}

	resp, err := a.client.Call(ctx, Request{Cmd: "status"})
	if err != nil {
		code, msg := classifyError(err)
		if receipt != nil {
			// We previously started the service, so losing contact while holding
			// a receipt is an observable fault rather than clean unavailability.
			return session.ResourceFact{
				Requested: requested,
				Observed:  session.ResourceUnknown,
				Owner:     session.OwnerUnknown,
				Target:    receipt.Target,
				Reason:    &session.ResourceReason{Code: code, Stage: privilegedStage, Message: msg},
			}, err
		}
		fact := unavailableResource(requested, code, msg)
		if requested {
			return fact, err
		}
		return fact, nil
	}
	if resp.Version != ProtocolVersion {
		msg := fmt.Sprintf("mimox-svc protocol version %q is unsupported (need %q)", resp.Version, ProtocolVersion)
		fact := unavailableResource(requested, "ProtocolMismatch", msg)
		if requested || receipt != nil {
			return fact, errors.New(msg)
		}
		return fact, nil
	}

	mode := observedMode(resp)
	if mode == session.PrivilegedOff {
		if receipt != nil {
			msg := "mimox-svc stopped unexpectedly"
			if resp.Stopped != "" {
				msg = resp.Stopped
			}
			return session.ResourceFact{
				Requested: requested,
				Observed:  session.ResourceOff,
				Owner:     session.OwnerNone,
				Reason:    &session.ResourceReason{Code: "ServiceStopped", Stage: privilegedStage, Message: msg},
			}, nil
		}
		if requested && intent.Mode == session.PrivilegedProxify && !resp.Ndis {
			return unavailableResource(true, "DriverUnavailable", "Windows Packet Filter (NDIS) driver is not available"), nil
		}
		return session.ResourceFact{
			Requested: requested,
			Observed:  session.ResourceOff,
			Owner:     session.OwnerNone,
		}, nil
	}

	// Service is actively running (TUN or Proxify).
	if !receipt.owns(resp) {
		fact := unownedRun(receipt, resp)
		fact.Requested = requested
		if receipt == nil && !requested {
			fact.Reason = nil
		}
		return fact, nil
	}

	fact := session.ResourceFact{
		Requested: requested,
		Observed:  session.ResourceOn,
		Owner:     session.OwnerMimoX,
		Target:    receipt.Target,
	}
	if deployment != nil && receipt.DeploymentID != deployment.ID {
		fact.Reason = &session.ResourceReason{
			Code:    "TargetMismatch",
			Stage:   privilegedStage,
			Message: "mimox-svc points at a different deployment",
		}
	}
	if requested && intent.Mode != mode {
		fact.Reason = &session.ResourceReason{
			Code:    "ModeMismatch",
			Stage:   privilegedStage,
			Message: fmt.Sprintf("mimox-svc runs %s instead of requested %s", mode, intent.Mode),
		}
	}
	return fact, nil
}

// Apply transitions mimox-svc to the requested privileged mode for deployment.
func (a *Adapter) Apply(ctx context.Context, d session.Deployment, intent session.PrivilegedIntent) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := ValidateIntent(intent); err != nil {
		return session.ResourceFact{
			Requested: intent.Mode != session.PrivilegedOff,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "InvalidRequest", Stage: privilegedStage, Message: err.Error()},
		}, err
	}
	if intent.Mode == session.PrivilegedOff {
		return a.releaseLocked(ctx)
	}

	if d.PrivilegedSocksPort < 1 || d.PrivilegedSocksPort > 65535 ||
		!accountRe.MatchString(d.PrivilegedSocksUser) || !accountRe.MatchString(d.PrivilegedSocksPass) {
		err := errors.New("deployment has no valid privileged SOCKS5 upstream listener")
		return session.ResourceFact{
			Requested: true,
			Observed:  session.ResourceOff,
			Owner:     session.OwnerNone,
			Reason:    &session.ResourceReason{Code: "UpstreamUnavailable", Stage: privilegedStage, Message: err.Error()},
		}, err
	}

	receipt, receiptErr := a.loadReceipt()
	if receiptErr != nil {
		return session.ResourceFact{
			Requested: true,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "InvalidReceipt", Stage: privilegedStage, Message: receiptErr.Error()},
		}, receiptErr
	}

	status, err := a.client.Call(ctx, Request{Cmd: "status"})
	if err != nil {
		code, msg := classifyError(err)
		return unavailableResource(true, code, msg), err
	}
	if status.Version != ProtocolVersion {
		msg := fmt.Sprintf("mimox-svc protocol version %q is unsupported (need %q)", status.Version, ProtocolVersion)
		return unavailableResource(true, "ProtocolMismatch", msg), errors.New(msg)
	}
	if intent.Mode == session.PrivilegedProxify && !status.Ndis {
		msg := "Windows Packet Filter (NDIS) driver is not available"
		return unavailableResource(true, "DriverUnavailable", msg), errors.New(msg)
	}

	currentMode := observedMode(status)
	if currentMode != session.PrivilegedOff && !receipt.owns(status) {
		fact := unownedRun(receipt, status)
		fact.Requested = true
		return fact, errors.New(fact.Reason.Message)
	}

	// TUN and Proxify are mutually exclusive in mimox-svc: stop the previous
	// owned mode before switching families.
	wantProxify := intent.Mode == session.PrivilegedProxify
	if currentMode != session.PrivilegedOff && (currentMode == session.PrivilegedProxify) != wantProxify {
		stopCmd := "stop"
		if currentMode == session.PrivilegedProxify {
			stopCmd = "proxify_stop"
		}
		if stopResp, stopErr := a.client.Call(ctx, Request{Cmd: stopCmd}); stopErr != nil || !stopResp.OK {
			err := stopErr
			if err == nil {
				err = errors.New(stopResp.Error)
			}
			fact, _ := a.observeLocked(ctx, &d, &intent)
			return fact, fmt.Errorf("stop previous privileged mode %s: %w", currentMode, err)
		}
	}

	rules, err := buildRules(intent.Rules)
	if err != nil {
		return session.ResourceFact{
			Requested: true,
			Observed:  session.ResourceOff,
			Owner:     session.OwnerNone,
			Reason:    &session.ResourceReason{Code: "InvalidRequest", Stage: privilegedStage, Message: err.Error()},
		}, err
	}

	tun := &TunRequest{
		CorePort: d.PrivilegedSocksPort,
		User:     d.PrivilegedSocksUser,
		Pass:     d.PrivilegedSocksPass,
		Rules:    rules,
		Stack:    intent.Stack,
		MTU:      intent.MTU,
		IPv6:     intent.IPv6,
		Only:     intent.Mode == session.PrivilegedTunOnly,
	}
	cmd := "start"
	if wantProxify {
		cmd = "proxify"
		tun.Engine = "ndis"
	}

	nextReceipt := ownershipReceipt{
		Mode:         intent.Mode,
		Target:       targetFor(intent.Mode, d.ID),
		DeploymentID: d.ID,
	}
	if err := a.saveReceipt(nextReceipt); err != nil {
		return session.ResourceFact{
			Requested: true,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "ReceiptFailed", Stage: privilegedStage, Message: err.Error()},
		}, err
	}

	resp, callErr := a.client.Call(ctx, Request{Cmd: cmd, Tun: tun})
	if callErr != nil || !resp.OK {
		err := callErr
		if err == nil {
			err = errors.New(resp.Error)
		}
		// The receipt must name what actually runs: nothing, or the previous
		// owned deployment the service kept after refusing the new one.
		if st, stErr := a.client.Call(ctx, Request{Cmd: "status"}); stErr == nil {
			switch mode := observedMode(st); {
			case mode == session.PrivilegedOff:
				_ = a.removeReceipt()
			case receipt.owns(st):
				_ = a.saveReceipt(*receipt)
			}
		}
		fact, _ := a.observeLocked(ctx, &d, &intent)
		if fact.Reason == nil {
			fact.Reason = &session.ResourceReason{Code: "ApplyFailed", Stage: privilegedStage, Message: err.Error()}
		}
		return fact, err
	}
	if resp.RunID == "" {
		// An older mimox-svc names no run; the pending receipt stays so the
		// run is reported as unverified and never stopped on a guess.
		msg := "mimox-svc did not return a run ID; update the service so MimoX can prove ownership"
		fact, _ := a.observeLocked(ctx, &d, &intent)
		fact.Reason = &session.ResourceReason{Code: "OwnershipUnverified", Stage: privilegedStage, Message: msg}
		return fact, errors.New(msg)
	}
	nextReceipt.RunID, nextReceipt.CorePort = resp.RunID, resp.CorePort
	if err := a.saveReceipt(nextReceipt); err != nil {
		return session.ResourceFact{
			Requested: true,
			Observed:  session.ResourceOn,
			Owner:     session.OwnerUnknown,
			Target:    nextReceipt.Target,
			Reason:    &session.ResourceReason{Code: "ReceiptFailed", Stage: privilegedStage, Message: err.Error()},
		}, err
	}

	fact, obsErr := a.observeLocked(ctx, &d, &intent)
	if obsErr != nil {
		return fact, obsErr
	}
	if fact.Observed != session.ResourceOn || fact.Owner != session.OwnerMimoX || fact.Target != nextReceipt.Target {
		return fact, errors.New("mimox-svc did not confirm the requested mode")
	}
	return fact, nil
}

// Release stops any privileged mode owned by this control plane and confirms
// the service is off. An externally owned or uninstalled service is left alone.
func (a *Adapter) Release(ctx context.Context) (session.ResourceFact, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.releaseLocked(ctx)
}

func (a *Adapter) releaseLocked(ctx context.Context) (session.ResourceFact, error) {
	receipt, receiptErr := a.loadReceipt()
	if receiptErr != nil {
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "InvalidReceipt", Stage: privilegedStage, Message: receiptErr.Error()},
		}, receiptErr
	}

	status, err := a.client.Call(ctx, Request{Cmd: "status"})
	if err != nil {
		code, msg := classifyError(err)
		if errors.Is(err, ErrServiceNotInstalled) || errors.Is(err, ErrUnsupportedPlatform) {
			_ = a.removeReceipt()
			return unavailableResource(false, code, msg), nil
		}
		if receipt == nil {
			return unavailableResource(false, code, msg), nil
		}
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Target:    receipt.Target,
			Reason:    &session.ResourceReason{Code: code, Stage: privilegedStage, Message: msg},
		}, err
	}
	if status.Version != ProtocolVersion {
		msg := fmt.Sprintf("mimox-svc protocol version %q is unsupported (need %q)", status.Version, ProtocolVersion)
		if receipt == nil {
			return unavailableResource(false, "ProtocolMismatch", msg), nil
		}
		return unavailableResource(false, "ProtocolMismatch", msg), errors.New(msg)
	}

	currentMode := observedMode(status)
	if receipt == nil {
		if currentMode == session.PrivilegedOff {
			return session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
		}
		// Running externally: never stop a service we do not own.
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceOn,
			Owner:     session.OwnerExternal,
			Target:    currentMode,
		}, nil
	}

	if currentMode != session.PrivilegedOff && !receipt.owns(status) {
		// Never stop a run MimoX cannot prove it started.
		fact := unownedRun(receipt, status)
		if fact.Owner == session.OwnerExternal {
			// The recorded run is gone: nothing of ours is left to release.
			if err := a.removeReceipt(); err != nil {
				return session.ResourceFact{
					Requested: false,
					Observed:  session.ResourceOn,
					Owner:     session.OwnerUnknown,
					Target:    currentMode,
					Reason:    &session.ResourceReason{Code: "ReceiptFailed", Stage: privilegedStage, Message: err.Error()},
				}, err
			}
			return fact, nil
		}
		return fact, errors.New(fact.Reason.Message)
	}

	if status.Running {
		if resp, err := a.client.Call(ctx, Request{Cmd: "stop"}); err != nil || !resp.OK {
			if err == nil {
				err = errors.New(resp.Error)
			}
			return session.ResourceFact{
				Requested: false,
				Observed:  session.ResourceUnknown,
				Owner:     session.OwnerUnknown,
				Target:    receipt.Target,
				Reason:    &session.ResourceReason{Code: "ReleaseFailed", Stage: privilegedStage, Message: err.Error()},
			}, err
		}
	}
	if status.Proxify {
		if resp, err := a.client.Call(ctx, Request{Cmd: "proxify_stop"}); err != nil || !resp.OK {
			if err == nil {
				err = errors.New(resp.Error)
			}
			return session.ResourceFact{
				Requested: false,
				Observed:  session.ResourceUnknown,
				Owner:     session.OwnerUnknown,
				Target:    receipt.Target,
				Reason:    &session.ResourceReason{Code: "ReleaseFailed", Stage: privilegedStage, Message: err.Error()},
			}, err
		}
	}

	after, err := a.client.Call(ctx, Request{Cmd: "status"})
	if err != nil {
		code, msg := classifyError(err)
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Target:    receipt.Target,
			Reason:    &session.ResourceReason{Code: code, Stage: privilegedStage, Message: msg},
		}, err
	}
	if observedMode(after) != session.PrivilegedOff {
		err := errors.New("mimox-svc still reports an active mode after stop")
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Target:    receipt.Target,
			Reason:    &session.ResourceReason{Code: "ReleaseFailed", Stage: privilegedStage, Message: err.Error()},
		}, err
	}
	if err := a.removeReceipt(); err != nil {
		return session.ResourceFact{
			Requested: false,
			Observed:  session.ResourceUnknown,
			Owner:     session.OwnerUnknown,
			Reason:    &session.ResourceReason{Code: "ReceiptFailed", Stage: privilegedStage, Message: err.Error()},
		}, err
	}
	return session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
