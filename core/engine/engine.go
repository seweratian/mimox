// Package engine embeds mihomo as a library and exposes the small lifecycle API
// MimoX needs on every platform: Start / Reload / Stop / Validate /
// SetMode / CloseConnections.
//
// The engine enforces the "managed layer" for the parts it
// owns: whatever the YAML says, the controller endpoints and the TUN file
// descriptor always come from Options, never from the config itself.
package engine

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

// Options are owned by the app, never by the user's config.
type Options struct {
	// HomeDir is mihomo's working directory (providers, geodata, cache).
	HomeDir string
	// TunFd is a TUN file descriptor handed over by the platform (Android
	// VpnService). 0 means "do not inject a TUN"; whatever tun section the
	// config carries is then disabled unless AllowConfigTun is set. The engine
	// owns it once Start succeeds; after an error it is still the caller's.
	TunFd int
	// AllowConfigTun keeps the config's own tun section (desktop service mode).
	AllowConfigTun bool
	// ControllerUnix is a unix socket path. mihomo does NOT check the secret
	// on this endpoint, so it must live in a directory only the app can read.
	ControllerUnix string
	// ControllerAddr is a loopback TCP address such as 127.0.0.1:0.
	ControllerAddr string
	// Secret protects ControllerAddr.
	Secret string
}

// The VPN address MimoX gives the Android interface. mihomo's tun
// listener must agree with it so DNS hijack and fake-ip routing line up.
var (
	androidTunPrefix  = netip.MustParsePrefix("172.19.0.1/30")
	androidTun6Prefix = netip.MustParsePrefix("fdfe:dcba:9876::1/126")
)

var (
	mu        sync.Mutex
	running   bool
	current   Options
	activeWGs []*dualStackWG
)

// ErrNotRunning is returned by Reload when Start has not succeeded.
var ErrNotRunning = errors.New("engine is not running")

// ErrAlreadyRunning is returned by Start while the engine runs: a running
// engine takes a new config through Reload, or is stopped first.
var ErrAlreadyRunning = errors.New("engine is already running")

// ErrTun is returned by Start and Reload when mihomo could not create the
// TUN the config asks for. The engine has then stopped: without its TUN it
// takes over no traffic.
var ErrTun = errors.New("the TUN could not be created")

// Start parses configYAML, applies the managed layer and starts mihomo. It
// is a cold start only: while running it returns ErrAlreadyRunning before
// changing anything.
func Start(opts Options, configYAML []byte) error {
	mu.Lock()
	defer mu.Unlock()

	if running {
		return ErrAlreadyRunning
	}
	if opts.HomeDir == "" {
		return errors.New("home dir is required")
	}
	if err := os.MkdirAll(opts.HomeDir, 0o700); err != nil {
		return fmt.Errorf("create home dir: %w", err)
	}
	C.SetHomeDir(opts.HomeDir)
	C.SetConfig(filepath.Join(opts.HomeDir, "config.yaml"))

	cfg, err := parse(configYAML)
	if err != nil {
		return err
	}
	// Mihomo closes the descriptor in some failed starts and not in others, so
	// it gets a duplicate, and the caller's stays open until the start is settled.
	given := opts.TunFd
	if given > 0 {
		if opts.TunFd, err = dupTun(given); err != nil {
			return fmt.Errorf("duplicate the TUN descriptor: %w", err)
		}
	}
	activeWGs = installWireGuardDualStack(cfg, configYAML)
	applyManaged(cfg, opts)
	// Totals are of one run, as in a mihomo process of its own.
	statistic.DefaultManager.ResetStatistic()
	current, running = opts, true
	err = applyWithTun(cfg, func() { hub.ApplyConfig(cfg) })
	if given > 0 {
		settleTun(given, opts.TunFd, err == nil)
	}
	return err
}

// Reload re-applies a new config with the options of the last Start. A
// config that does not parse leaves the engine as it was; one whose TUN
// cannot be created stops it (ErrTun). A TUN handed over
// as [Options.TunFd] does not survive it: Android restarts the core.
func Reload(configYAML []byte) error {
	mu.Lock()
	defer mu.Unlock()

	if !running {
		return ErrNotRunning
	}
	cfg, err := parse(configYAML)
	if err != nil {
		return err
	}
	activeWGs = installWireGuardDualStack(cfg, configYAML)
	applyManaged(cfg, current)
	// Keep the managed controller servers running instead of tearing down and
	// recreating them asynchronously on every reload.
	return applyWithTun(cfg, func() { executor.ApplyConfig(cfg, true) })
}

// applyWithTun runs apply and makes sure the TUN of cfg came up. Mihomo only
// logs a TUN it could not create, so the reason is read from its log.
func applyWithTun(cfg *config.Config, apply func()) error {
	logs := log.Subscribe()
	defer log.UnSubscribe(logs)
	reason := make(chan string, 1)
	go func() {
		for event := range logs {
			if text, ok := strings.CutPrefix(event.Payload, "Start TUN listening error: "); ok {
				reason <- text
			}
		}
	}()
	replace(apply)
	if !cfg.General.Tun.Enable || listener.GetTunConf().Enable {
		return nil
	}
	stop()
	select {
	case text := <-reason:
		return fmt.Errorf("%w: %s", ErrTun, text)
	case <-time.After(time.Second):
		return ErrTun
	}
}

// replace runs apply, which swaps mihomo's running config, then closes the
// providers it replaced. Mihomo closes those only when they are collected;
// until then their fetchers keep downloading into their caches and calling
// onUpdate after a later deployment took over.
func replace(apply func()) {
	proxies, rules := tunnel.Providers(), tunnel.RuleProviders()
	apply()
	for _, p := range proxies {
		closeProvider(p)
	}
	for _, p := range rules {
		closeProvider(p)
	}
}

func closeProvider(p any) {
	if c, ok := p.(io.Closer); ok {
		_ = c.Close()
	}
}

// Stop shuts down every listener (TUN included) and the controller.
func Stop() {
	mu.Lock()
	defer mu.Unlock()

	if running {
		stop()
	}
}

func stop() {
	// An empty config with no controller tears the REST servers down too.
	empty, err := config.Parse([]byte("mode: direct\n"))
	if err == nil {
		empty.General.Tun.Enable = false
		replace(func() { hub.ApplyConfig(empty) })
	}
	executor.Shutdown()
	activeWGs = nil
	running = false
}

// SetMode changes only the live tunnel. Embedded mihomo deliberately
// disables PATCH /configs. Keep lifecycle changes serialized with this call.
func SetMode(name string) error {
	mu.Lock()
	defer mu.Unlock()
	if !running {
		return ErrNotRunning
	}
	mode, ok := tunnel.ModeMapping[name]
	if !ok {
		return errors.New("invalid tunnel mode")
	}
	tunnel.SetMode(mode)
	if tunnel.Mode() != mode {
		return errors.New("mode readback failed")
	}
	return nil
}

// Validate parses the config the same way Start would, without applying it.
// It is the in-process equivalent of `mihomo -t`.
func Validate(homeDir string, configYAML []byte) error {
	mu.Lock()
	defer mu.Unlock()

	if homeDir != "" {
		prev := C.Path.HomeDir()
		C.SetHomeDir(homeDir)
		if running {
			defer C.SetHomeDir(prev)
		}
	}
	_, err := parse(configYAML)
	return err
}

// CloseConnections closes all active tracked connections and resets cached
// WireGuard dual-stack endpoints so the next connection re-probes A/AAAA on
// the new network (e.g. on Android Wi-Fi <-> cellular switch).
func CloseConnections() {
	ResetWireGuardEndpoints()
	statistic.DefaultManager.Range(func(t statistic.Tracker) bool {
		_ = t.Close()
		return true
	})
}

// ResetWireGuardEndpoints clears cached outer WireGuard endpoints across all
// active dual-stack WireGuard adapters so they re-resolve and re-probe.
func ResetWireGuardEndpoints() {
	mu.Lock()
	wgs := append([]*dualStackWG(nil), activeWGs...)
	mu.Unlock()
	for _, w := range wgs {
		w.ResetEndpoints()
	}
}

func parse(configYAML []byte) (*config.Config, error) {
	if len(configYAML) == 0 {
		return nil, errors.New("config is empty")
	}
	cfg, err := executor.ParseWithBytes(configYAML)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// androidTunMTU must match MTU in TunConfig.kt.
const androidTunMTU = 1500

// applyManaged overwrites everything the app owns.
func applyManaged(cfg *config.Config, opts Options) {
	if cfg.Controller == nil {
		cfg.Controller = &config.Controller{}
	}
	ctl := cfg.Controller
	ctl.ExternalController = opts.ControllerAddr
	ctl.ExternalControllerTLS = ""
	ctl.ExternalControllerUnix = opts.ControllerUnix
	ctl.ExternalControllerPipe = ""
	ctl.ExternalUI = ""
	ctl.ExternalUIURL = ""
	ctl.ExternalUIName = ""
	ctl.ExternalDohServer = ""
	ctl.Secret = opts.Secret
	ctl.Cors.AllowOrigins = nil
	ctl.Cors.AllowPrivateNetwork = false
	// Strip subscription/override tunnels (no unmanaged listeners).
	cfg.Tunnels = nil

	tun := &cfg.General.Tun
	switch {
	case opts.TunFd > 0:
		tun.Enable = true
		tun.FileDescriptor = opts.TunFd
		// Android: routes and per-app rules belong to VpnService.Builder.
		tun.AutoRoute = false
		tun.AutoRedirect = false
		tun.AutoDetectInterface = false
		tun.StrictRoute = false
		tun.Inet4Address = []netip.Prefix{androidTunPrefix}
		// The interface has this MTU whatever the settings say, which may
		// come from a desktop's backup.
		tun.MTU = androidTunMTU
		// Match the Android VpnService builder: only attach IPv6 when ipv6 is enabled.
		if cfg.General.IPv6 {
			tun.Inet6Address = []netip.Prefix{androidTun6Prefix}
		} else {
			tun.Inet6Address = nil
		}
		if len(tun.DNSHijack) == 0 {
			tun.DNSHijack = []string{"any:53", "tcp://any:53"}
		}
		// Android VpnService fd always uses gVisor stack: system and
		// mixed stacks require a routable OS interface mihomo owns.
		tun.Stack = C.TunGvisor
	case opts.AllowConfigTun:
		// Keep the config's own tun section.
		cfg.Rules = slices.Insert(cfg.Rules, 0, C.Rule(&mappedProcess{}))
	default:
		tun.Enable = false
	}
}
