package shared

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

// ProbeOutbound resolves a standalone node, including the actual authenticated
// loopback binding for Xray. Never measure a preview placeholder or bypass a chain.
func ProbeOutbound(ctx context.Context, r compiler.Result, name string) (catalog.Config, []byte, error) {
	spec := r.ProxySpec(name)
	if spec == nil || !slices.Contains(r.Nodes, name) {
		return nil, nil, errors.New("proxy not found")
	}
	if spec["dialer-proxy"] != nil {
		return nil, nil, session.ErrProbeChain
	}
	if !slices.Contains(r.XrayRunIDs, r.NodeIDByName[name]) {
		return spec, nil, nil
	}
	if r.PlanID == nil {
		return nil, nil, errors.New("missing probe plan")
	}
	hosted, err := RenderHosted(ctx, session.Candidate{PlanID: *r.PlanID, Plan: r.Plan, Bindings: r.Bindings, Unbound: r.Unbound})
	if err != nil {
		return nil, nil, err
	}
	var cfg catalog.Config
	if err = yaml.Unmarshal(hosted.Mihomo, &cfg); err != nil {
		return nil, nil, err
	}
	spec = (compiler.Result{Config: cfg}).ProxySpec(name)
	if spec == nil || spec["type"] != "socks5" || spec["server"] != Loopback || len(hosted.Xray) == 0 {
		return nil, nil, errors.New("invalid probe binding")
	}
	return spec, hosted.Xray, nil
}

// ProbeChainOutbounds resolves a node and any dialer-proxy front chain it
// depends on (up to 4 hops), hosting Xray bindings if any hop uses Xray.
func ProbeChainOutbounds(ctx context.Context, r compiler.Result, name string) ([]catalog.Config, []byte, error) {
	names := make([]string, 0, 4)
	seen := map[string]bool{}
	cur := name
	needsXray := false
	for cur != "" {
		if seen[cur] || len(names) >= 4 {
			return nil, nil, errors.New("invalid proxy chain")
		}
		seen[cur] = true
		spec := r.ProxySpec(cur)
		if spec == nil || !slices.Contains(r.Nodes, cur) {
			return nil, nil, errors.New("proxy not found")
		}
		names = append(names, cur)
		if slices.Contains(r.XrayRunIDs, r.NodeIDByName[cur]) {
			needsXray = true
		}
		next, _ := spec["dialer-proxy"].(string)
		cur = strings.TrimSpace(next)
	}
	source := r
	var sidecar []byte
	if needsXray {
		if r.PlanID == nil {
			return nil, nil, errors.New("missing probe plan")
		}
		hosted, err := RenderHosted(ctx, session.Candidate{PlanID: *r.PlanID, Plan: r.Plan, Bindings: r.Bindings, Unbound: r.Unbound})
		if err != nil {
			return nil, nil, err
		}
		var cfg catalog.Config
		if err = yaml.Unmarshal(hosted.Mihomo, &cfg); err != nil {
			return nil, nil, err
		}
		if len(hosted.Xray) == 0 {
			return nil, nil, errors.New("invalid probe binding")
		}
		source = compiler.Result{Config: cfg}
		sidecar = hosted.Xray
	}
	specs := make([]catalog.Config, 0, len(names))
	for _, n := range names {
		spec := source.ProxySpec(n)
		if spec == nil {
			return nil, nil, errors.New("missing hosted proxy")
		}
		specs = append(specs, spec)
	}
	return specs, sidecar, nil
}
