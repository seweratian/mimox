package shared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// maxReadyBudget is the longest wait for the engine's first provider
// loads; a plan that needs more is refused before it starts.
const maxReadyBudget = 180 * time.Second

// ReadyBudget is how long a deployment's core data plane may take to come
// up: 12s, then 20s per wave of HTTP proxy providers and of HTTP rule
// providers, 5s, and 1s per five other providers. This is a network wait,
// not a bound on any file size.
//
// Waves follow mihomo v1.19.35's hub/executor concurrentCount, chosen by
// the engine's GOARCH: unlimited on 386, amd64, arm64 and arm64be, one at
// a time on mips and mipsle, five on any other. The engine runs on the
// control plane's own architecture, and MimoX ships engines for amd64,
// arm64 and 32-bit arm (Android armeabi-v7a) only (upstream-manifest.json,
// tools/build_android.ps1), so arm is the one limited target. A MIPS
// or other target adds its count here with its engine.
func ReadyBudget(id session.DeploymentIdentity) (time.Duration, error) {
	limit := 0
	if runtime.GOARCH == "arm" {
		limit = 5
	}
	var httpProxy, httpRule, other int
	for _, p := range id.Providers {
		switch {
		case p.VehicleType == "http" && p.Kind == "proxy":
			httpProxy++
		case p.VehicleType == "http":
			httpRule++
		default:
			other++
		}
	}
	waves := func(n int) time.Duration {
		switch {
		case n == 0:
			return 0
		case limit == 0:
			return 1
		}
		return time.Duration((n + limit - 1) / limit)
	}
	budget := 12*time.Second + (waves(httpProxy)+waves(httpRule))*20*time.Second + 5*time.Second + time.Duration((other+4)/5)*time.Second
	if budget > maxReadyBudget {
		return 0, fmt.Errorf("ProviderBudgetExceeded: loading these providers may take %s, over the %s limit", budget, maxReadyBudget)
	}
	return budget, nil
}

// ReadyListener is the private DIRECT listener ProbeReady asks through.
func ReadyListener(name string, port int) catalog.Config {
	return catalog.Config{"name": name, "type": "socks", "listen": Loopback, "port": port, "udp": false, "proxy": "DIRECT"}
}

// ProbeReady proves the core data plane runs: a CONNECT through the
// deployment's private DIRECT probe reaches a local target only once the
// engine left its loading state and finished every provider's first load.
// The SOCKS reply alone proves nothing, so the target must see the dial.
func ProbeReady(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	target, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer target.Close()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", Address(port))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := errors.Join(conn.SetDeadline(deadline), target.SetDeadline(deadline)); err != nil {
		return err
	}
	tp := target.Addr().(*net.TCPAddr).Port
	if _, err := conn.Write([]byte{5, 1, 0, 5, 1, 0, 1, 127, 0, 0, 1, byte(tp >> 8), byte(tp)}); err != nil {
		return err
	}
	var reply [12]byte // method choice, then a reply with an IPv4 address
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != 0 || reply[3] != 0 {
		return errors.New("the ready probe refused the connection")
	}
	accepted, err := target.Accept()
	if err != nil {
		return fmt.Errorf("the engine is not serving yet: %w", err)
	}
	return accepted.Close()
}

// isolateProviderCache points every HTTP provider download at the
// deployment's cache generation (see SeedProviderCache). File providers
// keep the path the user gave.
func isolateProviderCache(config catalog.Config, cache string) {
	for kind, key := range map[string]string{"proxy": "proxy-providers", "rule": "rule-providers"} {
		providers, _ := config[key].(catalog.Config)
		for name, raw := range providers {
			spec, ok := raw.(catalog.Config)
			if !ok || !strings.EqualFold(fmt.Sprint(spec["type"]), "http") {
				continue
			}
			ext := path.Ext(fmt.Sprint(spec["path"]))
			if u, err := url.Parse(fmt.Sprint(spec["url"])); ext == "" && err == nil {
				ext = path.Ext(u.Path)
			}
			sum := sha256.Sum256([]byte(name))
			spec["path"] = "./" + path.Join(cache, kind, hex.EncodeToString(sum[:8])+ext)
		}
	}
}
