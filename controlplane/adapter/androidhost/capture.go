package androidhost

import (
	"context"
	"errors"

	"github.com/seweratian/mimox/controlplane/session"
)

// The session's systemProxy resource is the Android VPN: the interface and
// the foreground service that keeps it alive.
const vpnStage = "vpn"

// Capture is the session.CaptureAdapter facet of an Adapter. It shares the
// adapter's revocation state and host bridge.
type Capture struct{ a *Adapter }

// Capture returns the capture facet to pass to session.Open.
func (a *Adapter) Capture() *Capture { return &Capture{a} }

func (*Capture) Capabilities() session.Capabilities {
	return session.Capabilities{SystemProxySupported: true}
}

// CaptureCoupledWithEngine: the VPN and the core are one host stack, so the
// session never turns the VPN off alone and re-reads the engine after a repair.
func (*Capture) CaptureCoupledWithEngine() bool { return true }

// CaptureTarget is what an established VPN reports for d.
func (*Capture) CaptureTarget(d session.Deployment) string { return "vpn:" + d.ID }

// fact projects the host readback. A revocation is reported only while the
// VPN is still wanted, so a settled disconnect does not stay degraded.
func (c *Capture) fact(st HostState, requested bool) session.ResourceFact {
	f := session.ResourceFact{Requested: requested}
	switch {
	case st.VPNInterface == session.ResourceOff && st.ForegroundService == session.ResourceOff:
		f.Observed, f.Owner = session.ResourceOff, session.OwnerNone
	case st.VPNInterface == session.ResourceOn && st.ForegroundService == session.ResourceOn && st.DeploymentID != "":
		f.Observed, f.Owner, f.Target = session.ResourceOn, session.OwnerMimoX, "vpn:"+st.DeploymentID
	default:
		f.Observed, f.Owner = session.ResourceUnknown, session.OwnerUnknown
		f.Reason = &session.ResourceReason{Code: "VpnUnconfirmed", Stage: vpnStage,
			Message: "the VPN interface and its foreground service disagree", Fields: st.running()}
	}
	c.a.mu.Lock()
	revoked, revocation := c.a.revoked, c.a.revocation
	c.a.mu.Unlock()
	if requested && (revoked || st.Grant == GrantRevoked) {
		if revocation == "" {
			revocation = "VPN permission was revoked"
		}
		if f.Observed == session.ResourceOff {
			f.Observed = session.ResourceUnavailable
		}
		f.Reason = &session.ResourceReason{Code: "Revoked", Stage: vpnStage, Message: revocation}
	}
	return f
}

func (c *Capture) Observe(ctx context.Context, _ *session.Deployment, requested bool) (session.ResourceFact, error) {
	st, err := c.a.bridge.Observe(ctx)
	if err != nil {
		return unknown(requested, "ObserveFailed", "the Android host could not be read back"), err
	}
	return c.fact(st, requested), nil
}

// Apply confirms the VPN that Activate established for d. It never starts
// one itself: consent and the descriptor belong to the start.
func (c *Capture) Apply(ctx context.Context, d session.Deployment) (session.ResourceFact, error) {
	f, err := c.Observe(ctx, &d, true)
	if err != nil {
		return f, err
	}
	if f.Reason != nil && f.Reason.Code == "Revoked" {
		return f, ErrRevoked
	}
	if f.Observed != session.ResourceOn || f.Target != c.CaptureTarget(d) {
		return f, errors.New("the VPN is not established for this deployment")
	}
	return f, nil
}

// Release stops the host stack, since the VPN cannot outlive the core, and
// reports the readback.
func (c *Capture) Release(ctx context.Context) (session.ResourceFact, error) {
	f, err := c.Observe(ctx, nil, false)
	if err != nil || f.Observed == session.ResourceOff {
		return f, err
	}
	if err := c.a.release(ctx); err != nil {
		f, _ = c.Observe(ctx, nil, false)
		return f, err
	}
	return c.Observe(ctx, nil, false)
}

// Repair has nothing to reconcile on Android: another VPN taking over is a
// revocation. restoreOriginal releases; keepCurrent leaves the host as is.
func (c *Capture) Repair(ctx context.Context, action string) (session.ResourceFact, error) {
	if action == "restoreOriginal" {
		return c.Release(ctx)
	}
	return c.Observe(ctx, nil, false)
}

func unknown(requested bool, code, message string) session.ResourceFact {
	return session.ResourceFact{Requested: requested, Observed: session.ResourceUnknown, Owner: session.OwnerUnknown,
		Reason: &session.ResourceReason{Code: code, Stage: vpnStage, Message: message}}
}
