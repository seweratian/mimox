package androidhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

type probeHost interface {
	Probe(input, output, xray, port string) error
}

// OfflineDelay uses the linked core's isolated URL test. No VpnService
// interface, system proxy or controller is opened for a measurement.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, url string, timeout int) (int, error) {
	host, ok := a.bridge.(probeHost)
	spec := r.ProxySpec(name)
	if !ok || spec == nil || !slices.Contains(r.Nodes, name) || spec["dialer-proxy"] != nil {
		return 0, errors.New("not a standalone proxy")
	}
	dir, err := os.MkdirTemp(a.home, "probe-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	input, output := filepath.Join(dir, "request"), filepath.Join(dir, "reply")
	xray, port := "", ""
	if slices.Contains(r.XrayRunIDs, r.NodeIDByName[name]) {
		// Never probe the placeholder SOCKS port used by the compile preview.
		hosted, err := stockengine.RenderHosted(ctx, session.Candidate{PlanID: *r.PlanID, Plan: r.Plan, Bindings: r.Bindings, Unbound: r.Unbound})
		if err != nil {
			return 0, err
		}
		var cfg map[string]any
		if err = yaml.Unmarshal(hosted.Mihomo, &cfg); err != nil {
			return 0, err
		}
		spec = (compiler.Result{Config: cfg}).ProxySpec(name)
		if spec == nil || spec["type"] != "socks5" || spec["server"] != "127.0.0.1" || len(hosted.Xray) == 0 {
			return 0, errors.New("invalid probe binding")
		}
		xray, port = filepath.Join(dir, "xray.json"), fmt.Sprint(spec["port"])
		if err = os.WriteFile(xray, hosted.Xray, 0600); err != nil {
			return 0, err
		}
	}
	request, err := json.Marshal(map[string]any{"method": "delay", "url": url, "timeoutMs": timeout, "proxies": []any{spec}})
	if err != nil {
		return 0, err
	}
	if err = os.WriteFile(input, request, 0600); err != nil {
		return 0, err
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err = host.Probe(input, output, xray, port); err != nil {
		return 0, err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return 0, err
	}
	var reply struct{ Delays map[string]int }
	if err = json.Unmarshal(data, &reply); err != nil {
		return 0, err
	}
	ms, ok := reply.Delays[name]
	if !ok || ms < 0 {
		return 0, errors.New("proxy test failed")
	}
	return ms, nil
}
