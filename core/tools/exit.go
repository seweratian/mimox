package tools

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/metacubex/mihomo/constant"
)

// The first one also answers with the city of the exit IP; the others are
// for when it does not answer.
var exitURLs = []string{
	"https://speed.cloudflare.com/__down?bytes=0",
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

// parseExit reads what Cloudflare says about the exit: from the headers of
// the speed test, else from a /cdn-cgi/trace body. The control plane checks
// the values. (controlplane/adapter/stockengine/probe.go is the same for a
// separate mihomo.)
func parseExit(h http.Header, body string) (r Response) {
	head := func(name string) string {
		if v := h.Get("cf-meta-" + name); v != "" {
			return v
		}
		return h.Get(name)
	}
	// Header bytes that are no UTF-8 are Latin-1 ("São Paulo").
	text := func(v string) string {
		if utf8.ValidString(v) {
			return v
		}
		runes := make([]rune, len(v))
		for i := range len(v) {
			runes[i] = rune(v[i])
		}
		return string(runes)
	}
	if r.ExitIP = h.Get("cf-meta-ip"); r.ExitIP != "" {
		r.Country, r.Colo, r.City = head("country"), head("colo"), text(head("city"))
		lat, latErr := strconv.ParseFloat(head("latitude"), 64)
		lon, lonErr := strconv.ParseFloat(head("longitude"), 64)
		// JSON has no NaN or infinity.
		if latErr == nil && lonErr == nil && math.Abs(lat) <= 90 && math.Abs(lon) <= 180 {
			r.Lat, r.Lon = lat, lon
		}
		return r
	}
	for _, line := range strings.Split(body, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ip":
			r.ExitIP = v
		case "loc":
			r.Country = v
		case "colo":
			r.Colo = v
		}
	}
	return r
}

// ExitLocation asks Cloudflare through proxy target, behind its fronts,
// where its traffic leaves.
func ExitLocation(proxies []map[string]any, target string, timeout time.Duration) (r Response, err error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	p, closeAll, err := build(proxies, target)
	if err != nil {
		return r, err
	}
	defer closeAll()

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

	all, stop := context.WithTimeout(context.Background(), 2*timeout)
	defer stop()
	var lastErr error
	for _, u := range exitURLs {
		ctx, cancel := context.WithTimeout(all, timeout)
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
		if r := parseExit(resp.Header, string(buf)); r.ExitIP != "" || r.Country != "" {
			return r, nil
		}
		lastErr = errors.New("the answer named no exit")
	}
	if lastErr == nil {
		lastErr = errors.New("exit probe failed")
	}
	return r, lastErr
}
