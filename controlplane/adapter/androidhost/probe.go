package androidhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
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
	spec, sidecar, err := shared.ProbeOutbound(ctx, r, name)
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

// ProbeExit uses the linked core's isolated exit-location probe to observe the
// real egress country, IP and Cloudflare colo through the named proxy without
// disturbing VPN.
func (a *Adapter) ProbeExit(ctx context.Context, r compiler.Result, name string, timeout int) (country, exitIP, colo string, err error) {
	host, ok := a.bridge.(probeHost)
	if !ok {
		return "", "", "", errors.New("probe unavailable")
	}
	spec, sidecar, err := shared.ProbeOutbound(ctx, r, name)
	if err != nil {
		return "", "", "", err
	}
	dir, err := os.MkdirTemp(a.home, "exit-probe-")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(dir)
	input, output := filepath.Join(dir, "request"), filepath.Join(dir, "reply")
	xray, port := "", ""
	if len(sidecar) > 0 {
		xray, port = filepath.Join(dir, "xray.json"), fmt.Sprint(spec["port"])
		if err = os.WriteFile(xray, sidecar, 0600); err != nil {
			return "", "", "", err
		}
	}
	if timeout <= 0 {
		timeout = 10000
	}
	request, err := json.Marshal(map[string]any{"method": "exit", "target": name, "timeoutMs": timeout, "proxies": []any{spec}})
	if err != nil {
		return "", "", "", err
	}
	if err = os.WriteFile(input, request, 0600); err != nil {
		return "", "", "", err
	}
	if err = ctx.Err(); err != nil {
		return "", "", "", err
	}
	if err = host.Probe(input, output, xray, port); err != nil {
		return "", "", "", err
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return "", "", "", err
	}
	var reply struct {
		Error   string `json:"error"`
		Country string `json:"country"`
		ExitIP  string `json:"exitIp"`
		Colo    string `json:"colo"`
	}
	if err = json.Unmarshal(data, &reply); err != nil {
		return "", "", "", err
	}
	if reply.Error != "" {
		return "", "", "", errors.New(reply.Error)
	}
	if reply.Country == "" && reply.ExitIP == "" {
		return "", "", "", errors.New("exit probe returned empty result")
	}
	return reply.Country, reply.ExitIP, reply.Colo, nil
}
