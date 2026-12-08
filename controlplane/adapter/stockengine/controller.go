package stockengine

import (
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

func controllerRequest(ctx context.Context, deploy session.Deployment, method, route string, body []byte, result any) error {
	return controllerRequestWith(ctx, localHTTP, deploy, method, route, body, result)
}

func controllerRequestWith(ctx context.Context, client *http.Client, deploy session.Deployment, method, route string, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+deploy.ControllerAddr+route, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+deploy.ControllerSecret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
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

func proxyStatusMap(ctx context.Context, deploy session.Deployment) (map[string]proxyStatus, error) {
	var result struct {
		Proxies map[string]proxyStatus `json:"proxies"`
	}
	err := controllerRequest(ctx, deploy, http.MethodGet, "/proxies", nil, &result)
	if err != nil {
		return nil, err
	}
	if len(result.Proxies) == 0 {
		return nil, errors.New("mihomo reported no proxies")
	}
	return result.Proxies, nil
}

func observeMihomo(ctx context.Context, deploy session.Deployment) (map[string]string, error) {
	var version struct {
		Version string `json:"version"`
	}
	if err := controllerRequest(ctx, deploy, http.MethodGet, "/version", nil, &version); err != nil {
		return nil, fmt.Errorf("probe authenticated mihomo version: %w", err)
	}
	if version.Version == "" {
		return nil, errors.New("mihomo returned an empty version")
	}
	var cfg struct {
		MixedPort int  `json:"mixed-port"`
		AllowLAN  bool `json:"allow-lan"`
	}
	// The stock controller's /configs gets its mixed-port from actual
	// listeners. Pair it with a connection and a live owned child handle.
	if err := controllerRequest(ctx, deploy, http.MethodGet, "/configs", nil, &cfg); err != nil {
		return nil, fmt.Errorf("read back mihomo mixed listener: %w", err)
	}
	if cfg.MixedPort != deploy.MixedPort || cfg.AllowLAN {
		return nil, errors.New("mihomo did not own the requested loopback mixed port")
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", address(deploy.MixedPort))
	if err != nil {
		return nil, fmt.Errorf("probe mihomo mixed listener: %w", err)
	}
	if err := conn.Close(); err != nil {
		return nil, err
	}
	proxies, err := proxyStatusMap(ctx, deploy)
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

func selectProxy(ctx context.Context, deploy session.Deployment, group, member string) error {
	if strings.TrimSpace(group) == "" || strings.TrimSpace(member) == "" {
		return errors.New("group and member are required")
	}
	body, err := json.Marshal(map[string]string{"name": member})
	if err != nil {
		return err
	}
	if err := controllerRequest(ctx, deploy, http.MethodPut, "/proxies/"+url.PathEscape(group), body, nil); err != nil {
		return fmt.Errorf("set mihomo selection: %w", err)
	}
	proxies, err := proxyStatusMap(ctx, deploy)
	if err != nil {
		return fmt.Errorf("read back mihomo selection: %w", err)
	}
	if proxies[group].selection() != member {
		return errors.New("mihomo selection did not match the requested member")
	}
	return nil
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
