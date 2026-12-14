package stockengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

// ProbeOutbound resolves a standalone node, including the actual authenticated
// loopback binding for Xray. Never measure a preview placeholder or bypass a chain.
func ProbeOutbound(ctx context.Context, r compiler.Result, name string) (catalog.Config, []byte, error) {
	spec := r.ProxySpec(name)
	if spec == nil || !slices.Contains(r.Nodes, name) || spec["dialer-proxy"] != nil {
		return nil, nil, errors.New("not a standalone proxy")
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
	if spec == nil || spec["type"] != "socks5" || spec["server"] != loopback || len(hosted.Xray) == 0 {
		return nil, nil, errors.New("invalid probe binding")
	}
	return spec, hosted.Xray, nil
}

// OfflineDelay starts only a private controller and the requested outbound.
// No user listeners, capture, rules, provider downloads or live session state.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, target string, timeout int) (ms int, err error) {
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	spec, sidecar, err := ProbeOutbound(ctx, r, name)
	if err != nil {
		return 0, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(a.home), "probe-")
	if err != nil {
		return 0, err
	}
	task := &run{}
	defer func() { err = errors.Join(err, stopRun(context.WithoutCancel(ctx), task), os.RemoveAll(dir)) }()
	if len(sidecar) > 0 {
		task.endpoints, err = readSocksEndpoints(sidecar)
		if err != nil {
			return 0, err
		}
		path := filepath.Join(dir, "xray.json")
		if err = localhost.WritePrivate(path, sidecar); err != nil {
			return 0, err
		}
		binary, err := executable(a.xray)
		if err != nil {
			return 0, err
		}
		task.side, err = launch(binary, dir, "run", "-c", path)
		if err != nil {
			return 0, err
		}
		if err = waitReady(ctx, "Xray", task.side, func(ctx context.Context) error { return probeOwnedXray(ctx, task) }); err != nil {
			return 0, err
		}
	}
	binary, err := executable(a.mihomo)
	if err != nil {
		return 0, err
	}
	secret, err := randomToken(32)
	if err != nil {
		return 0, err
	}
	port, held, err := reservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		return 0, err
	}
	task.deploy = session.Deployment{ControllerAddr: address(port), ControllerSecret: secret}
	path := filepath.Join(dir, "probe.json")
	data, err := json.Marshal(catalog.Config{"external-controller": address(port), "secret": secret, "proxies": []any{spec}})
	if err == nil {
		err = localhost.WritePrivate(path, data)
	}
	if err = errors.Join(err, held[0].Close()); err != nil {
		return 0, err
	}
	task.primary, err = launch(binary, dir, "-d", dir, "-f", path)
	if err != nil {
		return 0, err
	}
	ctl := tcpController(task.deploy)
	err = waitReady(ctx, "mihomo", task.primary, func(ctx context.Context) error {
		if err := ownsTCP(task.primary.cmd.Process, []int{port}); err != nil {
			return err
		}
		_, err := ctl.proxies(ctx)
		return err
	})
	if err != nil {
		return 0, err
	}
	return ctl.Delay(ctx, name, target, time.Duration(timeout)*time.Millisecond)
}
