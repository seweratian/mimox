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
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// OfflineDelay starts only a private controller and the requested outbound and its fronts.
// No user listeners, capture, rules, provider downloads or live session state.
func (a *Adapter) OfflineDelay(ctx context.Context, r compiler.Result, name, target string, timeout int) (ms int, err error) {
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	specs, sidecar, err := shared.ProbeChainOutbounds(ctx, r, name)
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
	data, err := json.Marshal(catalog.Config{"external-controller": shared.Address(port), "secret": secret, "proxies": specs})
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

// The first one also answers with the city of the exit IP; the others are
// for when it does not answer.
var exitEndpoints = []string{
	"https://speed.cloudflare.com/__down?bytes=0",
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

// parseExit reads what Cloudflare says about the exit: from the headers of
// the speed test, else from a /cdn-cgi/trace body. The API checks the values.
func parseExit(h http.Header, body string) (loc session.ExitLocation) {
	head := func(name string) string {
		if v := h.Get("cf-meta-" + name); v != "" {
			return v
		}
		return h.Get(name)
	}
	// A city arrives percent-encoded ("Z%C3%BCrich"), or as Latin-1 bytes.
	text := func(v string) string {
		if plain, err := url.PathUnescape(v); err == nil {
			v = plain
		}
		if utf8.ValidString(v) {
			return v
		}
		runes := make([]rune, len(v))
		for i := range len(v) {
			runes[i] = rune(v[i])
		}
		return string(runes)
	}
	if loc.IP = h.Get("cf-meta-ip"); loc.IP != "" {
		loc.Country, loc.Colo, loc.City = head("country"), head("colo"), text(head("city"))
		lat, latErr := strconv.ParseFloat(head("latitude"), 64)
		lon, lonErr := strconv.ParseFloat(head("longitude"), 64)
		if latErr == nil && lonErr == nil {
			loc.Lat, loc.Lon = lat, lon
		}
		return loc
	}
	for _, line := range strings.Split(body, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ip":
			loc.IP = v
		case "loc":
			loc.Country = v
		case "colo":
			loc.Colo = v
		}
	}
	return loc
}

// ProbeExit launches an isolated short-lived engine containing only the
// requested node (and any dialer-proxy chain) and asks Cloudflare through it
// where its traffic leaves, without affecting the active session.
func (a *Adapter) ProbeExit(ctx context.Context, r compiler.Result, name string, timeoutMS int) (loc session.ExitLocation, err error) {
	if timeoutMS <= 0 {
		timeoutMS = 10000
	}
	select {
	case a.probeSlots <- struct{}{}:
		defer func() { <-a.probeSlots }()
	case <-ctx.Done():
		return loc, ctx.Err()
	}
	specs, sidecar, err := shared.ProbeChainOutbounds(ctx, r, name)
	if err != nil {
		return loc, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(a.home), "exit-probe-")
	if err != nil {
		return loc, err
	}
	task := &run{}
	defer func() { err = errors.Join(err, stopRun(context.WithoutCancel(ctx), task), os.RemoveAll(dir)) }()
	if len(sidecar) > 0 {
		task.endpoints, err = shared.ReadSOCKSEndpoints(sidecar)
		if err != nil {
			return loc, err
		}
		path := filepath.Join(dir, "xray.json")
		if err = localhost.WritePrivate(path, sidecar); err != nil {
			return loc, err
		}
		binary, err := executable(a.xray)
		if err != nil {
			return loc, err
		}
		task.side, err = launch(binary, dir, "run", "-c", path)
		if err != nil {
			return loc, err
		}
		if err = waitReady(ctx, "Xray", task.side, func(ctx context.Context) error { return probeOwnedXray(ctx, task) }); err != nil {
			return loc, err
		}
	}
	binary, err := executable(a.mihomo)
	if err != nil {
		return loc, err
	}
	secret, err := shared.RandomToken(32)
	if err != nil {
		return loc, err
	}
	ctlPort, ctlHeld, err := shared.ReservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		return loc, err
	}
	mixedPort, mixedHeld, err := shared.ReservePort(ctx, &net.ListenConfig{}, false)
	if err != nil {
		_ = ctlHeld[0].Close()
		return loc, err
	}
	task.deploy = session.Deployment{ControllerAddr: shared.Address(ctlPort), ControllerSecret: secret}
	path := filepath.Join(dir, "probe.json")
	data, err := json.Marshal(catalog.Config{
		"mixed-port":          mixedPort,
		"bind-address":        shared.Loopback,
		"mode":                "rule",
		"external-controller": shared.Address(ctlPort),
		"secret":              secret,
		"proxies":             specs,
		"rules":               []string{"MATCH," + name},
	})
	if err == nil {
		err = localhost.WritePrivate(path, data)
	}
	if err = errors.Join(err, ctlHeld[0].Close(), mixedHeld[0].Close()); err != nil {
		return loc, err
	}
	task.primary, err = launch(binary, dir, "-d", dir, "-f", path)
	if err != nil {
		return loc, err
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
		return loc, err
	}

	proxyURL, err := url.Parse(fmt.Sprintf("http://%s", shared.Address(mixedPort)))
	if err != nil {
		return loc, err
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

	ctx, stop := context.WithTimeout(ctx, 2*timeout)
	defer stop()
	var lastErr error
	for _, endpoint := range exitEndpoints {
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
		if found := parseExit(resp.Header, string(buf)); found.IP != "" || found.Country != "" {
			return found, nil
		}
		lastErr = errors.New("the answer named no exit")
	}
	if lastErr == nil {
		lastErr = errors.New("exit probe failed")
	}
	return loc, lastErr
}
