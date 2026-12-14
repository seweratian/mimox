package stockengine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/seweratian/mimox/controlplane/session"
)

type proxyStatus struct {
	Type  string   `json:"type"`
	Now   string   `json:"now"`
	Fixed string   `json:"fixed"`
	All   []string `json:"all"`
}

func (p proxyStatus) selection() string {
	if p.Type == "Selector" {
		return p.Now
	}
	// A URLTest or Fallback exposes both an explicit fixed choice and
	// the current probe winner. Only the former can be replayed.
	return p.Fixed
}

var localHTTP = &http.Client{
	Timeout: time.Second,
	Transport: &http.Transport{
		DialContext:       (&net.Dialer{Timeout: time.Second}).DialContext,
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type controllerStatusError int

func (e controllerStatusError) Error() string {
	return fmt.Sprintf("mihomo controller returned HTTP %d", int(e))
}

// Controller is an authenticated client of one stock mihomo controller.
type Controller struct {
	client       *http.Client
	base, secret string
}

func tcpController(deploy session.Deployment) Controller {
	return Controller{client: localHTTP, base: "http://" + deploy.ControllerAddr, secret: deploy.ControllerSecret}
}

// UnixController reaches a controller listening on a private Unix socket.
func UnixController(socket, secret string) Controller {
	dialer := &net.Dialer{Timeout: time.Second}
	client := *localHTTP
	client.Transport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	return Controller{client: &client, base: "http://mihomo", secret: secret}
}

func (c Controller) request(ctx context.Context, method, route string, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+route, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return controllerStatusError(res.StatusCode)
	}
	if result == nil {
		return nil
	}
	const max = 16 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return err
	}
	if len(data) > max {
		return errors.New("mihomo controller response exceeds limit")
	}
	if err := json.Unmarshal(data, result); err != nil {
		return fmt.Errorf("invalid mihomo controller response: %w", err)
	}
	return nil
}

func (c Controller) proxies(ctx context.Context) (map[string]proxyStatus, error) {
	var result struct {
		Proxies map[string]proxyStatus `json:"proxies"`
	}
	err := c.request(ctx, http.MethodGet, "/proxies", nil, &result)
	if err != nil {
		return nil, err
	}
	if len(result.Proxies) == 0 {
		return nil, errors.New("mihomo reported no proxies")
	}
	return result.Proxies, nil
}

func observeMihomo(ctx context.Context, deploy session.Deployment) (map[string]string, error) {
	c := tcpController(deploy)
	var version struct {
		Version string `json:"version"`
	}
	if err := c.request(ctx, http.MethodGet, "/version", nil, &version); err != nil {
		return nil, fmt.Errorf("probe authenticated mihomo version: %w", err)
	}
	if version.Version == "" {
		return nil, errors.New("mihomo returned an empty version")
	}
	if err := c.VerifyInbounds(ctx, deploy); err != nil {
		return nil, err
	}
	return c.Selections(ctx)
}

// VerifyInbounds compares the controller's active ports with the intended
// deployment. Named LAN listeners are separate from the global LAN switch.
func (c Controller) VerifyInbounds(ctx context.Context, deploy session.Deployment) error {
	var cfg struct {
		HTTPPort  int  `json:"port"`
		SocksPort int  `json:"socks-port"`
		MixedPort int  `json:"mixed-port"`
		AllowLAN  bool `json:"allow-lan"`
	}
	// The stock controller's /configs gets its mixed-port from actual
	// listeners. Pair it with a connection and a live owned child handle.
	if err := c.request(ctx, http.MethodGet, "/configs", nil, &cfg); err != nil {
		return fmt.Errorf("read back mihomo listeners: %w", err)
	}
	if cfg.MixedPort != deploy.MixedPort || cfg.HTTPPort != deploy.HTTPPort || cfg.SocksPort != deploy.SocksPort || cfg.AllowLAN {
		return errors.New("mihomo listener ports differ from the deployment")
	}
	hosts := []string{loopback}
	if deploy.LANAddress != "" {
		hosts = append(hosts, deploy.LANAddress)
	}
	for _, host := range hosts {
		for _, port := range proxyPorts(deploy) {
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", net.JoinHostPort(host, fmt.Sprint(port)))
			if err != nil {
				return fmt.Errorf("probe proxy listener %d: %w", port, err)
			}
			if err := conn.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Selections reads back each group's replayable choice.
func (c Controller) Selections(ctx context.Context) (map[string]string, error) {
	proxies, err := c.proxies(ctx)
	if err != nil {
		return nil, fmt.Errorf("read back mihomo proxies: %w", err)
	}
	choices := make(map[string]string)
	for name, proxy := range proxies {
		if selectName := proxy.selection(); selectName != "" {
			choices[name] = selectName
		}
	}
	return choices, nil
}

// Select changes one group and confirms the choice by reading it back.
func (c Controller) Select(ctx context.Context, group, member string) error {
	if strings.TrimSpace(group) == "" || strings.TrimSpace(member) == "" {
		return errors.New("group and member are required")
	}
	body, err := json.Marshal(map[string]string{"name": member})
	if err != nil {
		return err
	}
	if err := c.request(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), body, nil); err != nil {
		return fmt.Errorf("set mihomo selection: %w", err)
	}
	proxies, err := c.proxies(ctx)
	if err != nil {
		return fmt.Errorf("read back mihomo selection: %w", err)
	}
	if proxies[group].selection() != member {
		return errors.New("mihomo selection did not match the requested member")
	}
	return nil
}

// Unpin clears a fixed selection on an automatic proxy group (URLTest /
// Fallback) via mihomo's DELETE /proxies/{group} and confirms it is no longer
// pinned.
func (c Controller) Unpin(ctx context.Context, group string) error {
	if strings.TrimSpace(group) == "" {
		return errors.New("group is required")
	}
	err := c.request(ctx, http.MethodDelete, "/proxies/"+url.PathEscape(group), nil, nil)
	var status controllerStatusError
	if errors.As(err, &status) && status == http.StatusNotFound {
		return session.ErrProxyNotFound
	}
	if err != nil {
		return fmt.Errorf("unpin mihomo group: %w", err)
	}
	proxies, err := c.proxies(ctx)
	if err != nil {
		return fmt.Errorf("read back mihomo proxies: %w", err)
	}
	if proxies[group].Fixed != "" {
		return errors.New("mihomo group remained fixed after unpin")
	}
	return nil
}

// validMode reports whether mode is a mihomo tunnel mode MimoX manages.
func validMode(mode string) bool {
	return mode == "rule" || mode == "global" || mode == "direct"
}

// SetMode switches the running tunnel mode and confirms it by reading
// /configs back, so no reload or reconnect is needed.
func (c Controller) SetMode(ctx context.Context, mode string) error {
	if !validMode(mode) {
		return errors.New("unsupported tunnel mode")
	}
	body, err := json.Marshal(map[string]string{"mode": mode})
	if err != nil {
		return err
	}
	if err := c.request(ctx, http.MethodPatch, "/configs", body, nil); err != nil {
		return fmt.Errorf("set mihomo mode: %w", err)
	}
	var cfg struct {
		Mode string `json:"mode"`
	}
	if err := c.request(ctx, http.MethodGet, "/configs", nil, &cfg); err != nil {
		return fmt.Errorf("read back mihomo mode: %w", err)
	}
	if !strings.EqualFold(cfg.Mode, mode) {
		return errors.New("mihomo mode did not match the requested mode")
	}
	return nil
}

func clampCounter(v int64) session.Counter {
	if v < 0 {
		return 0
	}
	return session.Counter(v)
}

// ValidConnectionID reports whether id is a safe single path segment for
// mihomo's DELETE /connections/{id}.
func ValidConnectionID(id string) bool {
	if len(id) == 0 || len(id) > 256 || strings.TrimSpace(id) != id {
		return false
	}
	if id == "." || id == ".." {
		return false
	}
	if strings.ContainsAny(id, "/\\") || strings.ContainsFunc(id, unicode.IsControl) {
		return false
	}
	return true
}

// Connections fetches active connections and cumulative transfer totals from
// the controller's /connections endpoint.
func (c Controller) Connections(ctx context.Context) (session.ConnectionsSnapshot, error) {
	var raw struct {
		UploadTotal   int64 `json:"uploadTotal"`
		DownloadTotal int64 `json:"downloadTotal"`
		Connections   []struct {
			ID       string `json:"id"`
			Metadata struct {
				Network         string `json:"network"`
				Type            string `json:"type"`
				Host            string `json:"host"`
				DestinationIP   string `json:"destinationIP"`
				DestinationPort string `json:"destinationPort"`
				SourceIP        string `json:"sourceIP"`
				SourcePort      string `json:"sourcePort"`
				ProcessPath     string `json:"processPath"`
			} `json:"metadata"`
			Upload      int64    `json:"upload"`
			Download    int64    `json:"download"`
			Start       string   `json:"start"`
			Chains      []string `json:"chains"`
			Rule        string   `json:"rule"`
			RulePayload string   `json:"rulePayload"`
		} `json:"connections"`
	}
	if err := c.request(ctx, http.MethodGet, "/connections", nil, &raw); err != nil {
		return session.ConnectionsSnapshot{}, err
	}
	items := make([]session.ConnectionInfo, 0, len(raw.Connections))
	for _, conn := range raw.Connections {
		chains := conn.Chains
		if chains == nil {
			chains = []string{}
		}
		items = append(items, session.ConnectionInfo{
			ID:              conn.ID,
			Network:         conn.Metadata.Network,
			Type:            conn.Metadata.Type,
			Host:            conn.Metadata.Host,
			DestinationIP:   conn.Metadata.DestinationIP,
			DestinationPort: conn.Metadata.DestinationPort,
			SourceIP:        conn.Metadata.SourceIP,
			SourcePort:      conn.Metadata.SourcePort,
			ProcessPath:     conn.Metadata.ProcessPath,
			Chains:          chains,
			Rule:            conn.Rule,
			RulePayload:     conn.RulePayload,
			Upload:          clampCounter(conn.Upload),
			Download:        clampCounter(conn.Download),
			Start:           conn.Start,
		})
	}
	return session.ConnectionsSnapshot{
		UploadTotal:   clampCounter(raw.UploadTotal),
		DownloadTotal: clampCounter(raw.DownloadTotal),
		Connections:   items,
	}, nil
}

// CloseConnection closes one active connection by ID.
func (c Controller) CloseConnection(ctx context.Context, id string) error {
	if !ValidConnectionID(id) {
		return errors.New("invalid connection ID")
	}
	err := c.request(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil, nil)
	var status controllerStatusError
	if errors.As(err, &status) && status == http.StatusNotFound {
		return session.ErrConnectionNotFound
	}
	return err
}

// CloseAllConnections closes every active connection in the controller.
func (c Controller) CloseAllConnections(ctx context.Context) error {
	return c.request(ctx, http.MethodDelete, "/connections", nil, nil)
}

const trafficSampleTimeout = 1500 * time.Millisecond

// TrafficSample reads the first NDJSON frame from /traffic and closes the
// stream immediately. If the stream is idle past the sample timeout, it
// returns a zero sample instead of blocking or failing.
func (c Controller) TrafficSample(ctx context.Context) (session.TrafficSnapshot, error) {
	sampleCtx, cancel := context.WithTimeout(ctx, trafficSampleTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(sampleCtx, http.MethodGet, c.base+"/traffic", nil)
	if err != nil {
		return session.TrafficSnapshot{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	client := *c.client
	client.Timeout = 0
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() == nil && errors.Is(sampleCtx.Err(), context.DeadlineExceeded) {
			return session.TrafficSnapshot{}, nil
		}
		return session.TrafficSnapshot{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return session.TrafficSnapshot{}, controllerStatusError(res.StatusCode)
	}
	const maxTrafficBytes = 64 << 10
	reader := bufio.NewReader(io.LimitReader(res.Body, maxTrafficBytes))
	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var frame struct {
				Up   int64 `json:"up"`
				Down int64 `json:"down"`
			}
			if err := json.Unmarshal(trimmed, &frame); err != nil {
				return session.TrafficSnapshot{}, fmt.Errorf("invalid mihomo traffic frame: %w", err)
			}
			return session.TrafficSnapshot{
				Up:   clampCounter(frame.Up),
				Down: clampCounter(frame.Down),
			}, nil
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return session.TrafficSnapshot{}, nil
			}
			if ctx.Err() == nil && errors.Is(sampleCtx.Err(), context.DeadlineExceeded) {
				return session.TrafficSnapshot{}, nil
			}
			return session.TrafficSnapshot{}, readErr
		}
	}
}

type socksEndpoint struct {
	port           int
	user, password string
}

type xrayConfig struct {
	Inbounds []struct {
		Port     int    `json:"port"`
		Listen   string `json:"listen"`
		Protocol string `json:"protocol"`
		Settings struct {
			Auth     string `json:"auth"`
			Accounts []struct {
				User string `json:"user"`
				Pass string `json:"pass"`
			} `json:"accounts"`
		} `json:"settings"`
	} `json:"inbounds"`
}

func readSocksEndpoints(data []byte) ([]socksEndpoint, error) {
	var xray xrayConfig
	if err := json.Unmarshal(data, &xray); err != nil {
		return nil, fmt.Errorf("read generated Xray configuration: %w", err)
	}
	if len(xray.Inbounds) == 0 {
		return nil, errors.New("Xray configuration has no SOCKS inbounds")
	}
	endpoints := make([]socksEndpoint, 0, len(xray.Inbounds))
	seen := make(map[int]bool, len(xray.Inbounds))
	for _, in := range xray.Inbounds {
		if in.Listen != loopback || in.Port < 1 || in.Port > 65535 || seen[in.Port] ||
			in.Protocol != "socks" || in.Settings.Auth != "password" || len(in.Settings.Accounts) != 1 {
			return nil, errors.New("Xray inbound must be a distinct private authenticated SOCKS endpoint")
		}
		u := in.Settings.Accounts[0]
		if len(u.User) == 0 || len(u.User) > 255 || len(u.Pass) == 0 || len(u.Pass) > 255 {
			return nil, errors.New("Xray generated an invalid SOCKS account")
		}
		endpoints = append(endpoints, socksEndpoint{port: in.Port, user: u.User, password: u.Pass})
		seen[in.Port] = true
	}
	return endpoints, nil
}

func probeSOCKS(ctx context.Context, endpoint socksEndpoint) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address(endpoint.port))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	var response [2]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return err
	}
	if response != [2]byte{5, 2} {
		return errors.New("Xray SOCKS endpoint did not offer password authentication")
	}
	auth := []byte{1, byte(len(endpoint.user))}
	auth = append(auth, endpoint.user...)
	auth = append(auth, byte(len(endpoint.password)))
	auth = append(auth, endpoint.password...)
	if _, err := conn.Write(auth); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return err
	}
	if response != [2]byte{1, 0} {
		return errors.New("Xray SOCKS endpoint rejected this deployment's account")
	}
	return nil
}
