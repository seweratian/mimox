package stockengine

import (
	"context"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// ProxyGroups returns the live groups of this deployment through its private
// controller. The result carries neither native config nor its credentials.
func (a *Adapter) ProxyGroups(ctx context.Context, deploymentID string) ([]session.ProxyGroup, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return nil, err
	}
	groups, err := shared.TCPController(r.deploy).ProxyGroups(ctx)
	if a.active() != r || !r.primary.running() {
		return nil, session.ErrDeploymentChanged
	}
	if err != nil {
		return nil, err
	}
	return session.OrderProxyGroups(groups, r.deploy.GroupOrder), nil
}

// Delay tests a node or its selected group path using the stock /proxies
// endpoint. The /group delay endpoint can unfix a selection, so is unsuitable
// for a read-only product probe.
func (a *Adapter) Delay(ctx context.Context, deploymentID, name, target string, timeout time.Duration) (int, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return 0, err
	}
	delay, err := shared.TCPController(r.deploy).Delay(ctx, name, target, timeout)
	if a.active() != r || !r.primary.running() {
		return 0, session.ErrDeploymentChanged
	}
	return delay, err
}

// SetMode switches the tunnel mode of deploymentID in place.
func (a *Adapter) SetMode(ctx context.Context, deploymentID, mode string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = shared.TCPController(r.deploy).SetMode(ctx, mode)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}

// UnpinProxy restores automatic selection on a fixed group in deploymentID.
func (a *Adapter) UnpinProxy(ctx context.Context, deploymentID, group string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = shared.TCPController(r.deploy).Unpin(ctx, group)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}

// Connections returns the live connection table for deploymentID.
func (a *Adapter) Connections(ctx context.Context, deploymentID string) (session.ConnectionsSnapshot, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return session.ConnectionsSnapshot{}, err
	}
	snap, err := shared.TCPController(r.deploy).Connections(ctx)
	if a.active() != r || !r.primary.running() {
		return session.ConnectionsSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = deploymentID
	return snap, err
}

// Rules reads the rules deploymentID runs.
func (a *Adapter) Rules(ctx context.Context, deploymentID string) ([]session.RuleInfo, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return nil, err
	}
	rules, err := shared.TCPController(r.deploy).Rules(ctx)
	if a.active() != r || !r.primary.running() {
		return nil, session.ErrDeploymentChanged
	}
	return rules, err
}

// RuleProviders lists the rule providers of deploymentID.
func (a *Adapter) RuleProviders(ctx context.Context, deploymentID string) ([]session.RuleProvider, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return nil, err
	}
	providers, err := shared.RuleProviders(ctx, shared.TCPController(r.deploy))
	if a.active() != r || !r.primary.running() {
		return nil, session.ErrDeploymentChanged
	}
	return providers, err
}

// ProviderSource implements the API's RuntimeDiagnostics.
func (a *Adapter) ProviderSource(deploymentID, name string) (catalog.Config, []byte, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return nil, nil, err
	}
	return shared.ProviderSource(r.deploy, name)
}

// UpdateRuleProvider fetches one rule provider of deploymentID now.
func (a *Adapter) UpdateRuleProvider(ctx context.Context, deploymentID, name string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = shared.UpdateRuleProvider(ctx, shared.TCPController(r.deploy), &a.flights, deploymentID, name)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}

// DNSQuery asks the resolver of deploymentID.
func (a *Adapter) DNSQuery(ctx context.Context, deploymentID, name, qtype string) (session.DNSResult, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return session.DNSResult{}, err
	}
	res, err := shared.TCPController(r.deploy).DNSQuery(ctx, name, qtype)
	if a.active() != r || !r.primary.running() {
		return session.DNSResult{}, session.ErrDeploymentChanged
	}
	return res, err
}

// CloseConnection closes one live connection on deploymentID.
func (a *Adapter) CloseConnection(ctx context.Context, deploymentID, id string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = shared.TCPController(r.deploy).CloseConnection(ctx, id)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}

// CloseAllConnections closes all live connections on deploymentID.
func (a *Adapter) CloseAllConnections(ctx context.Context, deploymentID string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = shared.TCPController(r.deploy).CloseAllConnections(ctx)
	if a.active() != r || !r.primary.running() {
		return session.ErrDeploymentChanged
	}
	return err
}

// Traffic returns a single upload/download throughput sample for deploymentID.
func (a *Adapter) Traffic(ctx context.Context, deploymentID string) (session.TrafficSnapshot, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return session.TrafficSnapshot{}, err
	}
	snap, err := shared.TCPController(r.deploy).TrafficSample(ctx)
	if a.active() != r || !r.primary.running() {
		return session.TrafficSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = deploymentID
	return snap, err
}

// Memory returns what deploymentID's mihomo process holds.
func (a *Adapter) Memory(ctx context.Context, deploymentID string) (session.MemorySnapshot, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return session.MemorySnapshot{}, err
	}
	inUse, err := shared.TCPController(r.deploy).Memory(ctx)
	if a.active() != r || !r.primary.running() {
		return session.MemorySnapshot{}, session.ErrDeploymentChanged
	}
	return session.MemorySnapshot{DeploymentID: deploymentID, InUse: inUse}, err
}

func (a *Adapter) runtimeRun(deploymentID string) (*run, error) {
	r := a.active()
	if r == nil || r.deploy.ID != deploymentID || !r.primary.running() ||
		r.deploy.XrayPath != "" && !r.side.running() {
		return nil, session.ErrDeploymentChanged
	}
	if err := verifyMihomoListeners(r); err != nil {
		return nil, err
	}
	return r, nil
}
