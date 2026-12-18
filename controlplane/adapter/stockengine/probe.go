package stockengine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// OfflineDelay starts only a private controller and the requested outbound.
// No user listeners, capture, rules, provider downloads or live session state.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, target string, timeout int) (ms int, err error) {
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	spec, sidecar, err := shared.ProbeOutbound(ctx, r, name)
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
		task.endpoints, err = shared.ReadSOCKSEndpoints(sidecar)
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
	secret, err := shared.RandomToken(32)
	if err != nil {
		return 0, err
	}
	port, held, err := shared.ReservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		return 0, err
	}
	task.deploy = session.Deployment{ControllerAddr: shared.Address(port), ControllerSecret: secret}
	path := filepath.Join(dir, "probe.json")
	data, err := json.Marshal(catalog.Config{"external-controller": shared.Address(port), "secret": secret, "proxies": []any{spec}})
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
	ctl := shared.TCPController(task.deploy)
	err = waitReady(ctx, "mihomo", task.primary, func(ctx context.Context) error {
		if err := ownsTCP(task.primary.cmd.Process, []int{port}); err != nil {
			return err
		}
		_, err := ctl.Groups(ctx)
		return err
	})
	if err != nil {
		return 0, err
	}
	return ctl.Delay(ctx, name, target, time.Duration(timeout)*time.Millisecond)
}

var exitTraceEndpoints = []string{
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

func parseCloudflareTrace(body string) (country, exitIP, colo string) {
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
		case "colo":
			// IATA code of the Cloudflare data centre that answered.
			if u := strings.ToUpper(v); len(u) == 3 && strings.Trim(u, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
				colo = u
			}
		}
	}
	return country, exitIP, colo
}

// ProbeExit launches an isolated short-lived engine containing only the
// requested node (and any dialer-proxy chain) and fetches Cloudflare trace
// through it to determine the true egress country, IP and Cloudflare colo
// without affecting
// the active session.
func (a *Adapter) ProbeExit(ctx context.Context, r compiler.Result, name string, timeoutMS int) (country, exitIP, colo string, err error) {
	if timeoutMS <= 0 {
		timeoutMS = 10000
	}
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return "", "", "", ctx.Err()
	}
	specs, sidecar, err := shared.ProbeChainOutbounds(ctx, r, name)
	if err != nil {
		return "", "", "", err
	}
	dir, err := os.MkdirTemp(filepath.Dir(a.home), "exit-probe-")
	if err != nil {
		return "", "", "", err
	}
	task := &run{}
	defer func() { err = errors.Join(err, stopRun(context.WithoutCancel(ctx), task), os.RemoveAll(dir)) }()
	if len(sidecar) > 0 {
		task.endpoints, err = shared.ReadSOCKSEndpoints(sidecar)
		if err != nil {
			return "", "", "", err
		}
		path := filepath.Join(dir, "xray.json")
		if err = localhost.WritePrivate(path, sidecar); err != nil {
			return "", "", "", err
		}
		binary, err := executable(a.xray)
		if err != nil {
			return "", "", "", err
		}
		task.side, err = launch(binary, dir, "run", "-c", path)
		if err != nil {
			return "", "", "", err
		}
		if err = waitReady(ctx, "Xray", task.side, func(ctx context.Context) error { return probeOwnedXray(ctx, task) }); err != nil {
			return "", "", "", err
		}
	}
	binary, err := executable(a.mihomo)
	if err != nil {
		return "", "", "", err
	}
	secret, err := shared.RandomToken(32)
	if err != nil {
		return "", "", "", err
	}
	ctlPort, ctlHeld, err := shared.ReservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		return "", "", "", err
	}
	mixedPort, mixedHeld, err := shared.ReservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		_ = ctlHeld[0].Close()
		return "", "", "", err
	}
	task.deploy = session.Deployment{ControllerAddr: shared.Address(ctlPort), ControllerSecret: secret}
	path := filepath.Join(dir, "probe.json")
	proxyList := make([]any, len(specs))
	for i, sp := range specs {
		proxyList[i] = sp
	}
	data, err := json.Marshal(catalog.Config{
		"mixed-port":          mixedPort,
		"bind-address":        shared.Loopback,
		"mode":                "rule",
		"external-controller": shared.Address(ctlPort),
		"secret":              secret,
		"proxies":             proxyList,
		"rules":               []string{"MATCH," + name},
	})
	if err == nil {
		err = localhost.WritePrivate(path, data)
	}
	if err = errors.Join(err, ctlHeld[0].Close(), mixedHeld[0].Close()); err != nil {
		return "", "", "", err
	}
	task.primary, err = launch(binary, dir, "-d", dir, "-f", path)
	if err != nil {
		return "", "", "", err
	}
	ctl := shared.TCPController(task.deploy)
	err = waitReady(ctx, "mihomo", task.primary, func(ctx context.Context) error {
		if err := ownsTCP(task.primary.cmd.Process, []int{ctlPort, mixedPort}); err != nil {
			return err
		}
		_, err := ctl.Groups(ctx)
		return err
	})
	if err != nil {
		return "", "", "", err
	}

	proxyURL, err := url.Parse(fmt.Sprintf("http://%s", shared.Address(mixedPort)))
	if err != nil {
		return "", "", "", err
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
		c, ip, colo := parseCloudflareTrace(string(buf))
		if c != "" || ip != "" {
			return c, ip, colo, nil
		}
		lastErr = errors.New("trace response lacked ip and loc")
	}
	if lastErr == nil {
		lastErr = errors.New("exit probe failed")
	}
	return "", "", "", lastErr
}
