package shared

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
	"slices"
	"strconv"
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

// Per-operation controller timeouts. The client itself has none: a
// provider update must outlive any short deadline, so each call sets its own.
const (
	opTimeout = 2 * time.Second
	// fallbackSelectTimeout covers a Fallback's 5s health check on select.
	fallbackSelectTimeout = 8 * time.Second
)

var localHTTP = &http.Client{
	Transport: &http.Transport{
		DialContext:       (&net.Dialer{Timeout: time.Second}).DialContext,
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// StatusError is an HTTP status the controller actually answered with. Any
// other error means no answer arrived and proves nothing about the server.
type StatusError int

// ErrSelectionNotApplied is a select mihomo answered with success while
// the group, read back, does not show the member. A Fallback does this to
// a pin on a member that fails its health check: Fallback.Set accepts any
// member it has and the next read drops the pin (mihomo v1.19.35
// adapter/outboundgroup/fallback.go Set and findAliveProxy).
var ErrSelectionNotApplied = errors.New("mihomo selection did not match the requested member")

func (e StatusError) Error() string {
	return fmt.Sprintf("mihomo controller returned HTTP %d", int(e))
}

// Controller is an authenticated client of one stock mihomo controller.
type Controller struct {
	client       *http.Client
	base, secret string
}

func TCPController(deploy session.Deployment) Controller {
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
	return c.call(ctx, opTimeout, method, route, body, result)
}

// call sends one request within timeout; 0 sets no deadline of its own.
func (c Controller) call(ctx context.Context, timeout time.Duration, method, route string, body []byte, result any) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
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
		return StatusError(res.StatusCode)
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

// Version returns the running engine's version, proving the secret works.
func (c Controller) Version(ctx context.Context) (string, error) {
	var version struct {
		Version string `json:"version"`
	}
	if err := c.request(ctx, http.MethodGet, "/version", nil, &version); err != nil {
		return "", err
	}
	if version.Version == "" {
		return "", errors.New("mihomo returned an empty version")
	}
	return version.Version, nil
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

// VerifyInbounds compares the controller's active ports with the intended
// deployment. Named LAN listeners are separate from the global LAN switch;
// VerifyLAN checks them.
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
	return dialPorts(ctx, Loopback, ProxyPorts(deploy))
}

func dialPorts(ctx context.Context, host string, ports []int) error {
	for _, port := range ports {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", net.JoinHostPort(host, fmt.Sprint(port)))
		if err != nil {
			return fmt.Errorf("probe proxy listener %s:%d: %w", host, port, err)
		}
		if err := conn.Close(); err != nil {
			return err
		}
	}
	return nil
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
	proxies, err := c.proxies(ctx)
	if err != nil {
		return fmt.Errorf("read mihomo group: %w", err)
	}
	timeout := opTimeout
	if proxies[group].Type == "Fallback" {
		timeout = fallbackSelectTimeout
	}
	if err := c.call(ctx, timeout, http.MethodPut, "/proxies/"+url.PathEscape(group), body, nil); err != nil {
		return fmt.Errorf("set mihomo selection: %w", err)
	}
	proxies, err = c.proxies(ctx)
	if err != nil {
		return fmt.Errorf("read back mihomo selection: %w", err)
	}
	if proxies[group].selection() != member {
		return ErrSelectionNotApplied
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
	var status StatusError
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
				InboundName     string `json:"inboundName"`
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
			LAN:             strings.HasPrefix(conn.Metadata.InboundName, session.LANInbound),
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
	var status StatusError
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
	res, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() == nil && errors.Is(sampleCtx.Err(), context.DeadlineExceeded) {
			return session.TrafficSnapshot{}, nil
		}
		return session.TrafficSnapshot{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return session.TrafficSnapshot{}, StatusError(res.StatusCode)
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

const memoryTimeout = 4 * time.Second

// Memory reads the second frame of /memory, one a second: mihomo always
// sends zero first.
func (c Controller) Memory(ctx context.Context) (session.Counter, error) {
	ctx, cancel := context.WithTimeout(ctx, memoryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/memory", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	res, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, StatusError(res.StatusCode)
	}
	var frame struct {
		InUse int64 `json:"inuse"`
	}
	frames := json.NewDecoder(io.LimitReader(res.Body, 64<<10))
	for range 2 {
		if err := frames.Decode(&frame); err != nil {
			return 0, fmt.Errorf("read mihomo memory: %w", err)
		}
	}
	return clampCounter(frame.InUse), nil
}

// ProxyGroups lists the controller's groups sorted by name.
func (c Controller) ProxyGroups(ctx context.Context) ([]session.ProxyGroup, error) {
	all, err := c.proxies(ctx)
	if err != nil {
		return nil, err
	}
	out := []session.ProxyGroup{}
	for name, p := range all {
		if p.All == nil {
			continue
		}
		out = append(out, session.ProxyGroup{Name: name, Type: p.Type, Current: p.Now, Options: p.All, Fixed: p.Fixed})
	}
	slices.SortFunc(out, func(a, b session.ProxyGroup) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Delay probes name through the controller within timeout.
func (c Controller) Delay(ctx context.Context, name, target string, timeout time.Duration) (int, error) {
	if timeout < time.Millisecond || timeout > 15*time.Second {
		return 0, errors.New("unsupported delay duration")
	}
	values := url.Values{"url": {target}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}
	route := "/proxies/" + url.PathEscape(name) + "/delay?" + values.Encode()
	var response struct {
		Delay int `json:"delay"`
	}
	err := c.call(ctx, timeout+time.Second, http.MethodGet, route, nil, &response)
	var status StatusError
	if errors.As(err, &status) {
		switch status {
		case http.StatusNotFound:
			return 0, session.ErrProxyNotFound
		case http.StatusGatewayTimeout:
			return 0, context.DeadlineExceeded
		}
	}
	if err != nil {
		return 0, err
	}
	if response.Delay < 1 || response.Delay > 65535 {
		return 0, errors.New("invalid latency returned by controller")
	}
	return response.Delay, nil
}

// StreamLogs opens one cancelable NDJSON stream, independent of lifecycle RPCs.
func (c Controller) StreamLogs(ctx context.Context, emit func(string, string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/logs?level=info", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	// The log subscriber owns the deadline, including quiet periods.
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("log stream rejected")
	}
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() {
		var line struct{ Type, Payload string }
		if json.Unmarshal(scanner.Bytes(), &line) != nil {
			return errors.New("invalid log event")
		}
		switch line.Type {
		case "info", "warning", "error", "debug":
			if c.secret != "" {
				line.Payload = strings.ReplaceAll(line.Payload, c.secret, "***")
			}
			if addr := strings.TrimPrefix(c.base, "http://"); addr != "" && addr != "mihomo" {
				line.Payload = strings.ReplaceAll(line.Payload, addr, "***")
			}
			emit(line.Type, line.Payload)
		}
	}
	return scanner.Err()
}
