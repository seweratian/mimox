package androidhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

type probeHost interface {
	// Probe runs the test once the Xray of config xray answers as socks; no
	// config needs none.
	Probe(input, output, xray string, socks shared.SOCKSEndpoint) error
}

// probeRequest and probeReply are Request and Response of core/tools.
type probeRequest struct {
	Method    string `json:"method"`
	Target    string `json:"target"`
	URL       string `json:"url,omitempty"`
	TimeoutMS int    `json:"timeoutMs"`
	Proxies   any    `json:"proxies"`
}

type probeReply struct {
	Error   string         `json:"error"`
	Delays  map[string]int `json:"delays"`
	Country string         `json:"country"`
	ExitIP  string         `json:"exitIp"`
	Colo    string         `json:"colo"`
	City    string         `json:"city"`
	Lat     float64        `json:"lat"`
	Lon     float64        `json:"lon"`
}

// probe has the linked core test req.Target and its fronts on their own. No
// VpnService interface, system proxy or controller is opened for it.
func (a *Adapter) probe(ctx context.Context, r compiler.Result, req probeRequest) (reply probeReply, err error) {
	host, ok := a.bridge.(probeHost)
	if !ok {
		return reply, errors.New("probe unavailable")
	}
	specs, sidecar, err := shared.ProbeChainOutbounds(ctx, r, req.Target)
	if err != nil {
		return reply, err
	}
	req.Proxies = specs
	dir, err := os.MkdirTemp(a.home, "probe-")
	if err != nil {
		return reply, err
	}
	defer os.RemoveAll(dir)
	input, output := filepath.Join(dir, "request"), filepath.Join(dir, "reply")
	xray, socks := "", shared.SOCKSEndpoint{}
	if len(sidecar) > 0 {
		// The host waits for one listener of Xray; any hop's will do.
		for _, spec := range specs {
			if name, _ := spec["name"].(string); slices.Contains(r.XrayRunIDs, r.NodeIDByName[name]) {
				socks.Port, _ = spec["port"].(int)
				socks.User, _ = spec["username"].(string)
				socks.Password, _ = spec["password"].(string)
			}
		}
		xray = filepath.Join(dir, "xray.json")
		if err = os.WriteFile(xray, sidecar, 0600); err != nil {
			return reply, err
		}
	}
	request, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	if err = os.WriteFile(input, request, 0600); err != nil {
		return reply, err
	}
	if err = ctx.Err(); err != nil {
		return reply, err
	}
	if err = host.Probe(input, output, xray, socks); err != nil {
		return reply, err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return reply, err
	}
	if err = json.Unmarshal(data, &reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

// OfflineDelay is the delay of the named proxy without the VPN.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, url string, timeout int) (int, error) {
	reply, err := a.probe(ctx, r, probeRequest{Method: "delay", Target: name, URL: url, TimeoutMS: timeout})
	if err != nil {
		return 0, err
	}
	ms, ok := reply.Delays[name]
	if !ok || ms < 0 {
		return 0, errors.New("proxy test failed")
	}
	return ms, nil
}

// ProbeExit asks Cloudflare through the named proxy where its traffic
// leaves, without disturbing the VPN.
func (a *Adapter) ProbeExit(ctx context.Context, r compiler.Result, name string, timeout int) (session.ExitLocation, error) {
	if timeout <= 0 {
		timeout = 10000
	}
	reply, err := a.probe(ctx, r, probeRequest{Method: "exit", Target: name, TimeoutMS: timeout})
	if err != nil {
		return session.ExitLocation{}, err
	}
	if reply.Country == "" && reply.ExitIP == "" {
		return session.ExitLocation{}, errors.New("exit probe returned empty result")
	}
	return session.ExitLocation{Country: reply.Country, IP: reply.ExitIP, Colo: reply.Colo, City: reply.City, Lat: reply.Lat, Lon: reply.Lon}, nil
}
