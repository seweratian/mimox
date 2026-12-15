package stockengine

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// ProxyGroups returns the live groups of this deployment through its private
// controller. The result carries neither native config nor its credentials.
func (a *Adapter) ProxyGroups(ctx context.Context, deploymentID string) ([]session.ProxyGroup, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return nil, err
	}
	groups, err := tcpController(r.deploy).ProxyGroups(ctx)
	if a.active() != r || !r.primary.running() {
		return nil, session.ErrDeploymentChanged
	}
	if err != nil {
		return nil, err
	}
	return session.OrderProxyGroups(groups, r.deploy.GroupOrder), nil
}

// ProxyGroups lists the controller's groups sorted by name.
func (c Controller) ProxyGroups(ctx context.Context) ([]session.ProxyGroup, error) {
	all, err := c.proxies(ctx)
	if err != nil {
		return nil, err
	}
	out := []session.ProxyGroup{}
	for name, p := range all {
		if p.All == nil {
			continue
		}
		out = append(out, session.ProxyGroup{Name: name, Type: p.Type, Current: p.Now, Options: p.All, Fixed: p.Fixed})
	}
	slices.SortFunc(out, func(a, b session.ProxyGroup) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Delay tests a node or its selected group path using the stock /proxies
// endpoint. The /group delay endpoint can unfix a selection, so is unsuitable
// for a read-only product probe.
func (a *Adapter) Delay(ctx context.Context, deploymentID, name, target string, timeout time.Duration) (int, error) {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return 0, err
	}
	delay, err := tcpController(r.deploy).Delay(ctx, name, target, timeout)
	if a.active() != r || !r.primary.running() {
		return 0, session.ErrDeploymentChanged
	}
	return delay, err
}

// Delay probes name through the controller within timeout.
func (c Controller) Delay(ctx context.Context, name, target string, timeout time.Duration) (int, error) {
	if timeout < time.Millisecond || timeout > 15*time.Second {
		return 0, errors.New("unsupported delay duration")
	}
	values := url.Values{"url": {target}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}
	route := "/proxies/" + url.PathEscape(name) + "/delay?" + values.Encode()
	deadline, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()
	client := *c.client
	client.Timeout = 0 // timeout is set by the upstream query and our context
	c.client = &client
	var response struct {
		Delay int `json:"delay"`
	}
	err := c.request(deadline, http.MethodGet, route, nil, &response)
	var status controllerStatusError
	if errors.As(err, &status) {
		switch status {
		case http.StatusNotFound:
			return 0, session.ErrProxyNotFound
		case http.StatusGatewayTimeout:
			return 0, context.DeadlineExceeded
		}
	}
	if err != nil {
		return 0, err
	}
	if response.Delay < 1 || response.Delay > 65535 {
		return 0, errors.New("invalid latency returned by controller")
	}
	return response.Delay, nil
}

// SetMode switches the tunnel mode of deploymentID in place.
func (a *Adapter) SetMode(ctx context.Context, deploymentID, mode string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = tcpController(r.deploy).SetMode(ctx, mode)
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
	err = tcpController(r.deploy).Unpin(ctx, group)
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
	snap, err := tcpController(r.deploy).Connections(ctx)
	if a.active() != r || !r.primary.running() {
		return session.ConnectionsSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = deploymentID
	return snap, err
}

// CloseConnection closes one live connection on deploymentID.
func (a *Adapter) CloseConnection(ctx context.Context, deploymentID, id string) error {
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return err
	}
	err = tcpController(r.deploy).CloseConnection(ctx, id)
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
	err = tcpController(r.deploy).CloseAllConnections(ctx)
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
	snap, err := tcpController(r.deploy).TrafficSample(ctx)
	if a.active() != r || !r.primary.running() {
		return session.TrafficSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = deploymentID
	return snap, err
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
