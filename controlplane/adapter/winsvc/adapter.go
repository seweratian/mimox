package winsvc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

const privilegedStage = "privileged"

// Adapter implements session.PrivilegedAdapter over mimox-svc protocol v6.
type Adapter struct {
	dataDir string
	client  Client
	mu      sync.Mutex
}

var _ session.PrivilegedAdapter = (*Adapter)(nil)

// New creates a privileged capture adapter targeting pipeName (or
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
		return "AccessDenied", "access denied to mimox-svc"
	case errors.Is(err, ErrUnsupportedPlatform):
		return "Unsupported", "privileged capture is unavailable on this platform"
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

func receiptFailed(requested bool, observed, target string, err error) (session.ResourceFact, error) {
	return session.ResourceFact{
		Requested: requested,
		Observed:  observed,
		Owner:     session.OwnerUnknown,
		Target:    target,
		Reason:    &session.ResourceReason{Code: "ReceiptFailed", Stage: privilegedStage, Message: err.Error()},
	}, err
}

// unownedRun describes a running service whose run this control plane
// cannot prove it started: nothing recorded (External), a different mode
// (Mixed), or a recorded run that is gone (External: the service restarted or
// another client started it again).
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
	default:
		fact.Reason = reason("ExternalConflict", fmt.Sprintf("mimox-svc runs %s as a different run than the one MimoX started", mode))
	}
	return fact
}

// Observe reads mimox-svc status and compares it against the private
// ownership receipt, first settling a run left pending by a crash.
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
	if receipt, err = a.settleLocked(receipt, resp); err != nil {
		return receiptFailed(requested, session.ResourceUnknown, "", err)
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

	if receipt, err = a.settleLocked(receipt, status); err != nil {
		return receiptFailed(true, session.ResourceUnknown, "", err)
	}

	currentMode := observedMode(status)
	if currentMode != session.PrivilegedOff && !receipt.owns(status) {
		fact := unownedRun(receipt, status)
		fact.Requested = true
		return fact, errors.New(fact.Reason.Message)
	}

	rules := buildRules(intent.Rules, d)
	lacks := ""
	switch {
	case !status.Groups && slices.ContainsFunc(rules, func(r Rule) bool { return r.Action == "group" }):
		lacks = "force a policy group"
	case !status.SkipLAN && intent.SkipLAN:
		lacks = "leave the local network out"
	}
	if lacks != "" {
		// What runs now leads to the previous deployment.
		if fact, err := a.releaseLocked(ctx); err != nil {
			return fact, err
		}
		msg := "the installed mimox-svc cannot " + lacks + "; update it"
		return unavailableResource(true, "ServiceOutdated", msg), errors.New(msg)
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
		SkipLAN:  intent.SkipLAN,
	}
	wantProxify := intent.Mode == session.PrivilegedProxify
	cmd := "start"
	if wantProxify {
		cmd = "proxify"
	}

	// Record the run about to be created before asking for it, keeping the
	// run that is running now: whatever happens to the command, the next
	// status names one of the two.
	next := runRecord{
		Mode:         intent.Mode,
		Target:       targetFor(intent.Mode, d.ID),
		DeploymentID: d.ID,
		RunID:        newRunID(),
		CorePort:     d.PrivilegedSocksPort,
	}
	pending := ownershipReceipt{Pending: &next}
	expected := "" // the service must be idle, or run exactly this
	if currentMode != session.PrivilegedOff {
		pending.runRecord, expected = receipt.runRecord, receipt.RunID
	}
	if err := a.saveReceipt(pending); err != nil {
		return receiptFailed(true, session.ResourceUnknown, "", err)
	}

	// TUN and Proxify are mutually exclusive in mimox-svc: stop the owned
	// run of the other family first, only if it is still that run.
	if currentMode != session.PrivilegedOff && (currentMode == session.PrivilegedProxify) != wantProxify {
		stopCmd := "stop"
		if currentMode == session.PrivilegedProxify {
			stopCmd = "proxify_stop"
		}
		stopResp, stopErr := a.client.Call(ctx, Request{Cmd: stopCmd, ExpectedRunID: &expected})
		if stopErr != nil || !stopResp.OK {
			return a.commandFailed(ctx, d, intent, stopResp, stopErr, "stop previous privileged mode "+currentMode)
		}
		pending.runRecord, expected = runRecord{}, ""
		if err := a.saveReceipt(pending); err != nil {
			return receiptFailed(true, session.ResourceUnknown, "", err)
		}
	}

	resp, callErr := a.client.Call(ctx, Request{Cmd: cmd, Tun: tun, ExpectedRunID: &expected, RunID: next.RunID})
	if callErr != nil || !resp.OK {
		fact, err := a.commandFailed(ctx, d, intent, resp, callErr, cmd)
		if r, _ := a.loadReceipt(); r == nil || r.RunID != next.RunID || r.Pending != nil {
			return fact, err
		}
		// Only the answer was lost: the service runs the run MimoX asked for.
		resp = Response{OK: true, RunID: next.RunID, CorePort: next.CorePort}
	}
	if resp.RunID != next.RunID || resp.CorePort != next.CorePort {
		// Not the answer v6 gives; Observe settles the pending record
		// against whatever actually runs.
		msg := "mimox-svc did not confirm the run MimoX requested"
		fact, _ := a.observeLocked(ctx, &d, &intent)
		fact.Reason = &session.ResourceReason{Code: "OwnershipUnverified", Stage: privilegedStage, Message: msg}
		return fact, errors.New(msg)
	}
	if err := a.saveReceipt(ownershipReceipt{runRecord: next}); err != nil {
		// The pending record on disk still proves the run on the next status.
		return receiptFailed(true, session.ResourceOn, next.Target, err)
	}

	fact, obsErr := a.observeLocked(ctx, &d, &intent)
	if obsErr != nil {
		return fact, obsErr
	}
	if fact.Observed != session.ResourceOn || fact.Owner != session.OwnerMimoX || fact.Target != next.Target {
		return fact, errors.New("mimox-svc did not confirm the requested mode")
	}
	return fact, nil
}

// commandFailed reports a refused or unanswered command after settling the
// receipt against what the service now runs. A refusal for ownership means
// another client replaced the run in between: MimoX touched nothing.
func (a *Adapter) commandFailed(ctx context.Context, d session.Deployment, intent session.PrivilegedIntent, resp Response, callErr error, what string) (session.ResourceFact, error) {
	err := callErr
	if err == nil {
		err = errors.New(resp.Error)
	}
	err = fmt.Errorf("%s: %w", what, err)
	fact, _ := a.observeLocked(ctx, &d, &intent)
	switch {
	case callErr == nil && resp.Code == CodeOwnershipConflict:
		fact.Reason = &session.ResourceReason{Code: "ExternalConflict", Stage: privilegedStage, Message: err.Error()}
	case fact.Reason == nil:
		fact.Reason = &session.ResourceReason{Code: "ApplyFailed", Stage: privilegedStage, Message: err.Error()}
	}
	return fact, err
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
	if receipt, err = a.settleLocked(receipt, status); err != nil {
		return receiptFailed(false, session.ResourceUnknown, "", err)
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
				return receiptFailed(false, session.ResourceOn, currentMode, err)
			}
			return fact, nil
		}
		return fact, errors.New(fact.Reason.Message)
	}

	if currentMode != session.PrivilegedOff {
		stopCmd := "stop"
		if currentMode == session.PrivilegedProxify {
			stopCmd = "proxify_stop"
		}
		owned := receipt.RunID
		resp, err := a.client.Call(ctx, Request{Cmd: stopCmd, ExpectedRunID: &owned})
		if err == nil && resp.Code == CodeOwnershipConflict {
			// Our run ended after the status above: the service is now idle
			// (watchdog or another client stopped it) or runs someone
			// else's run, which it refused to stop. Nothing of ours is left.
			mode := observedMode(resp)
			if err := a.removeReceipt(); err != nil {
				return receiptFailed(false, session.ResourceUnknown, mode, err)
			}
			if mode == session.PrivilegedOff {
				return session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
			}
			return session.ResourceFact{
				Requested: false,
				Observed:  session.ResourceOn,
				Owner:     session.OwnerExternal,
				Target:    mode,
				Reason:    &session.ResourceReason{Code: "ExternalConflict", Stage: privilegedStage, Message: resp.Error},
			}, nil
		}
		if err != nil || !resp.OK {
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
		return receiptFailed(false, session.ResourceUnknown, "", err)
	}
	return session.ResourceFact{Requested: false, Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}

// Connections queries mimox-svc's "conns" command for per-application flows
// handled by the TUN or NDIS process proxy.
func (a *Adapter) Connections(ctx context.Context) ([]session.ConnectionInfo, error) {
	resp, err := a.client.Call(ctx, Request{Cmd: "conns"})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, errors.New(resp.Error)
	}
	out := make([]session.ConnectionInfo, 0, len(resp.Conns))
	for i, c := range resp.Conns {
		host, port, splitErr := net.SplitHostPort(c.Host)
		if splitErr != nil {
			host = c.Host
			port = ""
		}
		var destIP string
		if net.ParseIP(host) != nil {
			destIP = host
			host = ""
		}
		proc := strings.TrimSpace(c.Path)
		if proc == "" {
			proc = strings.TrimSpace(c.Process)
		}
		var chains []string
		if t := strings.TrimSpace(c.Target); t != "" {
			chains = []string{t}
		} else {
			chains = []string{}
		}
		up, down := session.Counter(0), session.Counter(0)
		if c.Up > 0 {
			up = session.Counter(c.Up)
		}
		if c.Down > 0 {
			down = session.Counter(c.Down)
		}
		start := ""
		if !c.Start.IsZero() {
			start = c.Start.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, session.ConnectionInfo{
			ID:              fmt.Sprintf("svc-%d", i+1),
			Network:         strings.ToLower(c.Network),
			Type:            "mimox-svc",
			Host:            host,
			DestinationIP:   destIP,
			DestinationPort: port,
			ProcessPath:     proc,
			Chains:          chains,
			Rule:            c.Rule,
			RulePayload:     c.Payload,
			Upload:          up,
			Download:        down,
			Start:           start,
			ProcessProxy:    byProgramRule(c),
		})
	}
	return out, nil
}

// ownPrograms are MimoX's: the service sends them out directly by a rule
// of its own.
var ownPrograms = []string{"xray", "mimox", "mimox-svc", "mihomo", "mimoxd"}

// byProgramRule reports whether a program rule of the user decided flow c:
// "PROCESS" of the process proxy, or a process rule of the TUN.
func byProgramRule(c SvcConn) bool {
	program := strings.TrimSuffix(strings.ToLower(c.Process), ".exe")
	return strings.HasPrefix(strings.ToUpper(c.Rule), "PROCESS") && !slices.Contains(ownPrograms, program)
}
