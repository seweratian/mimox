package stockengine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

var exitTraceEndpoints = []string{
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

func parseCloudflareTrace(body string) (country, exitIP string) {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "ip":
			if addr, err := netip.ParseAddr(v); err == nil {
				exitIP = addr.Unmap().String()
			}
		case "loc":
			u := strings.ToUpper(v)
			if len(u) == 2 && u[0] >= 'A' && u[0] <= 'Z' && u[1] >= 'A' && u[1] <= 'Z' && u != "XX" && u != "T1" {
				country = u
			}
		}
	}
	return country, exitIP
}

// ProbeExit launches an isolated short-lived engine containing only the
// requested node (and any dialer-proxy chain) and fetches Cloudflare trace
// through it to determine the true egress country and IP without affecting
// the active session.
func (a *Adapter) ProbeExit(ctx context.Context, r compiler.Result, name string, timeoutMS int) (country, exitIP string, err error) {
	if timeoutMS <= 0 {
		timeoutMS = 10000
	}
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	specs, sidecar, err := ProbeChainOutbounds(ctx, r, name)
	if err != nil {
		return "", "", err
	}
	dir, err := os.MkdirTemp(filepath.Dir(a.home), "exit-probe-")
	if err != nil {
		return "", "", err
	}
	task := &run{}
	defer func() { err = errors.Join(err, stopRun(context.WithoutCancel(ctx), task), os.RemoveAll(dir)) }()
	if len(sidecar) > 0 {
		task.endpoints, err = readSocksEndpoints(sidecar)
		if err != nil {
			return "", "", err
		}
		path := filepath.Join(dir, "xray.json")
		if err = localhost.WritePrivate(path, sidecar); err != nil {
			return "", "", err
		}
		binary, err := executable(a.xray)
		if err != nil {
			return "", "", err
		}
		task.side, err = launch(binary, dir, "run", "-c", path)
		if err != nil {
			return "", "", err
		}
		if err = waitReady(ctx, "Xray", task.side, func(ctx context.Context) error { return probeOwnedXray(ctx, task) }); err != nil {
			return "", "", err
		}
	}
	binary, err := executable(a.mihomo)
	if err != nil {
		return "", "", err
	}
	secret, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	ctlPort, ctlHeld, err := reservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		return "", "", err
	}
	mixedPort, mixedHeld, err := reservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		_ = ctlHeld[0].Close()
		return "", "", err
	}
	task.deploy = session.Deployment{ControllerAddr: address(ctlPort), ControllerSecret: secret}
	path := filepath.Join(dir, "probe.json")
	proxyList := make([]any, len(specs))
	for i, sp := range specs {
		proxyList[i] = sp
	}
	data, err := json.Marshal(catalog.Config{
		"mixed-port":          mixedPort,
		"bind-address":        loopback,
		"mode":                "rule",
		"external-controller": address(ctlPort),
		"secret":              secret,
		"proxies":             proxyList,
		"rules":               []string{"MATCH," + name},
	})
	if err == nil {
		err = localhost.WritePrivate(path, data)
	}
	if err = errors.Join(err, ctlHeld[0].Close(), mixedHeld[0].Close()); err != nil {
		return "", "", err
	}
	task.primary, err = launch(binary, dir, "-d", dir, "-f", path)
	if err != nil {
		return "", "", err
	}
	ctl := tcpController(task.deploy)
	err = waitReady(ctx, "mihomo", task.primary, func(ctx context.Context) error {
		if err := ownsTCP(task.primary.cmd.Process, []int{ctlPort, mixedPort}); err != nil {
			return err
		}
		_, err := ctl.proxies(ctx)
		return err
	})
	if err != nil {
		return "", "", err
	}

	proxyURL, err := url.Parse(fmt.Sprintf("http://%s", address(mixedPort)))
	if err != nil {
		return "", "", err
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(proxyURL),
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	var lastErr error
	for _, endpoint := range exitTraceEndpoints {
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if reqErr != nil {
			cancel()
			lastErr = reqErr
			continue
		}
		req.Header.Set("User-Agent", "MimoX-Probe/1.0")
		resp, doErr := client.Do(req)
		if doErr != nil {
			cancel()
			lastErr = doErr
			continue
		}
		buf, readErr := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body.Close()
		cancel()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("trace status %d", resp.StatusCode)
			continue
		}
		c, ip := parseCloudflareTrace(string(buf))
		if c != "" || ip != "" {
			return c, ip, nil
		}
		lastErr = errors.New("trace response lacked ip and loc")
	}
	if lastErr == nil {
		lastErr = errors.New("exit probe failed")
	}
	return "", "", lastErr
}
