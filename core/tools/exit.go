package tools

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/constant"
)

var exitTraceURLs = []string{
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

// ParseCloudflareTrace extracts a validated 2-letter uppercase ISO country code
// (excluding unknown/Tor placeholders XX and T1), the exit IP and the colo (the
// IATA code of the Cloudflare data centre that answered, near the exit) from a
// Cloudflare /cdn-cgi/trace response body.
func ParseCloudflareTrace(body string) (country, exitIP, colo string) {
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
			if u := strings.ToUpper(v); len(u) == 3 && strings.Trim(u, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
				colo = u
			}
		}
	}
	return country, exitIP, colo
}

// ExitLocation dials through a standalone proxy spec to observe the true
// egress IP, landing country and Cloudflare colo (penetrating relays, CDNs,
// and transit hops).
func ExitLocation(proxies []map[string]any, targetName string, timeout time.Duration) (country, exitIP, colo string, err error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	var raw map[string]any
	for _, m := range proxies {
		name, _ := m["name"].(string)
		if targetName == "" || name == targetName {
			raw = m
			break
		}
	}
	if raw == nil {
		return "", "", "", errors.New("proxy spec not found")
	}
	p, err := adapter.ParseProxy(wholeNumbersToInt(raw).(map[string]any))
	if err != nil {
		return "", "", "", err
	}
	defer p.Close()

	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("invalid port %q", portStr)
			}
			meta := &constant.Metadata{
				Host:    host,
				DstPort: uint16(port),
				Type:    constant.HTTP,
			}
			if ip, err := netip.ParseAddr(host); err == nil {
				meta.Host = ""
				meta.DstIP = ip.Unmap()
			}
			return p.DialContext(ctx, meta)
		},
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
	for _, u := range exitTraceURLs {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "MimoX-Probe/1.0")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		buf, readErr := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body.Close()
		cancel()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("trace status %d", resp.StatusCode)
			continue
		}
		country, exitIP, colo := ParseCloudflareTrace(string(buf))
		if country != "" || exitIP != "" {
			return country, exitIP, colo, nil
		}
		lastErr = errors.New("trace response lacked ip and loc")
	}
	if lastErr == nil {
		lastErr = errors.New("exit probe failed")
	}
	return "", "", "", lastErr
}
