package androidhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/compiler"
)

type probeHost interface {
	Probe(input, output, xray, port string) error
}

// OfflineDelay uses the linked core's isolated URL test. No VpnService
// interface, system proxy or controller is opened for a measurement.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, url string, timeout int) (int, error) {
	host, ok := a.bridge.(probeHost)
	if !ok {
		return 0, errors.New("probe unavailable")
	}
	spec, sidecar, err := stockengine.ProbeOutbound(ctx, r, name)
	if err != nil {
		return 0, err
	}
	dir, err := os.MkdirTemp(a.home, "probe-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	input, output := filepath.Join(dir, "request"), filepath.Join(dir, "reply")
	xray, port := "", ""
	if len(sidecar) > 0 {
		xray, port = filepath.Join(dir, "xray.json"), fmt.Sprint(spec["port"])
		if err = os.WriteFile(xray, sidecar, 0600); err != nil {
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
