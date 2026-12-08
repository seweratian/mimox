package stockengine

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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
	all, err := proxyStatusMap(ctx, r.deploy)
	if a.active() != r || !r.primary.running() {
		return nil, session.ErrDeploymentChanged
	}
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
	slices.SortFunc(out, func(a, b session.ProxyGroup) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})
	return out, nil
}

// Delay tests a node or its selected group path using the stock /proxies
// endpoint. The /group delay endpoint can unfix a selection, so is unsuitable
// for a read-only product probe.
func (a *Adapter) Delay(ctx context.Context, deploymentID, name, target string, timeout time.Duration) (int, error) {
	if timeout < time.Millisecond || timeout > 15*time.Second {
		return 0, errors.New("unsupported delay duration")
	}
	r, err := a.runtimeRun(deploymentID)
	if err != nil {
		return 0, err
	}
	values := url.Values{"url": {target}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}
	route := "/proxies/" + url.PathEscape(name) + "/delay?" + values.Encode()
	deadline, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()
	client := *localHTTP
	client.Timeout = 0 // timeout is set by the upstream query and our context
	var response struct {
		Delay int `json:"delay"`
	}
	err = controllerRequestWith(deadline, &client, r.deploy, http.MethodGet, route, nil, &response)
	if a.active() != r || !r.primary.running() {
		return 0, session.ErrDeploymentChanged
	}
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
