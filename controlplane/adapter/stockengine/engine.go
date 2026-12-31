// Package stockengine supervises stock mihomo and Xray through their published
// command-line interfaces, private configuration files and loopback protocols.
package stockengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

const readyTime = 12 * time.Second

// Adapter owns each current pair of stock engine children, if any.
type Adapter struct {
	mihomo, xray      string
	versions          binaryVersions
	probeSlots        chan struct{}
	home, deployments string

	// life serializes side effects, and state protects only publication of the
	// immutable run handle. Observe releases state before reading processes.
	life    sync.Mutex
	state   sync.RWMutex
	current *run

	options Options
	// flights guards manual provider updates across reconciles.
	flights shared.Flights
}

// Options are what a platform adds to the engines.
type Options struct {
	probeStatus func(string) any
	render      func(context.Context, session.Candidate, *shared.Gateway, bool) (*shared.Rendered, error)
	// Gateway opens the router's inbounds; nil keeps every listener loopback.
	Gateway *shared.Gateway
	// PrivilegedUpstream opens an authenticated loopback SOCKS5 inbound for
	// mimox-svc without adding authentication to mixed-port.
	PrivilegedUpstream bool
	// SeedGeo repairs missing or damaged GeoSite.dat / geoip.metadb in a
	// directory, so that mihomo never stalls downloading them.
	SeedGeo func(dir string) error
}

type run struct {
	deploy        session.Deployment
	primary, side *child
	endpoints     []shared.SOCKSEndpoint
	gatewayPort   int
	engineSockets func(int) []string
}

var _ session.EngineAdapter = (*Adapter)(nil)

// New creates an adapter rooted in the service's private data directory.
func New(dataDir, mihomoBin, xrayBin string, options Options) (*Adapter, error) {
	if dataDir == "" {
		return nil, errors.New("engine data directory is required")
	}
	if options.Gateway != nil {
		if err := options.Gateway.Validate(); err != nil {
			return nil, err
		}
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	if mihomoBin == "" {
		mihomoBin = "mihomo"
	}
	if xrayBin == "" {
		xrayBin = "xray"
	}
	return &Adapter{
		options: options,
		mihomo:  mihomoBin, xray: xrayBin, probeSlots: make(chan struct{}, 2),
		home: filepath.Join(root, "mihomo"), deployments: filepath.Join(root, "session", "deployments"),
	}, nil
}

func executable(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

// Prepare writes a private candidate and tests both configurations while the
// previous deployment can continue to serve requests.
func (a *Adapter) Prepare(ctx context.Context, candidate session.Candidate) (_ session.Deployment, err error) {
	if _, err := shared.ReadyBudget(candidate.Identity); err != nil {
		return session.Deployment{}, err
	}
	mihomo, err := executable(a.mihomo)
	if err != nil {
		return session.Deployment{}, session.Because(session.ReasonEngineMissing, fmt.Errorf("stock mihomo unavailable: %w", err))
	}
	// Reject a missing capability while the previous deployment still serves.
	if preflightGateway != nil && a.options.Gateway != nil {
		if err := preflightGateway(ctx, mihomo, a.options.Gateway); err != nil {
			return session.Deployment{}, err
		}
	}
	render := a.options.render
	if render == nil {
		render = shared.Render
	}
	res, err := render(ctx, candidate, a.options.Gateway, a.options.PrivilegedUpstream)
	if err != nil {
		return session.Deployment{}, err
	}
	defer func() { err = errors.Join(err, res.Close()) }()

	if err := os.MkdirAll(a.home, 0700); err != nil {
		return session.Deployment{}, err
	}
	if err := os.MkdirAll(a.deployments, 0700); err != nil {
		return session.Deployment{}, err
	}
	id, err := shared.RandomToken(16)
	if err != nil {
		return session.Deployment{}, err
	}
	path := filepath.Join(a.deployments, id)
	if err := os.Mkdir(path, 0700); err != nil {
		return session.Deployment{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(path))
		}
	}()
	d := session.Deployment{
		ID: id, PlanID: candidate.PlanID, ConfigPath: filepath.Join(path, "mihomo.yaml"),
		HTTPPort: candidate.Inbounds.HTTP, SocksPort: candidate.Inbounds.SOCKS, LANAddress: candidate.Inbounds.Address,
		WorkDir: a.home, MixedPort: res.Mixed, ControllerAddr: res.Controller, ControllerSecret: res.Secret,
		PrivilegedSocksPort: res.PrivPort, PrivilegedSocksUser: res.PrivUser, PrivilegedSocksPass: res.PrivPass, GroupPorts: res.GroupPorts,
		ReadyProbePort: res.Probe, ProviderCache: res.ProviderCache, Bindings: res.Bindings, ConfigSHA256: artifactDigest(res.Mihomo),
	}
	if err := localhost.WritePrivate(d.ConfigPath, res.Mihomo); err != nil {
		return session.Deployment{}, err
	}
	if len(res.Xray) > 0 {
		xray, err := executable(a.xray)
		if err != nil {
			return session.Deployment{}, session.Because(session.ReasonEngineMissing, fmt.Errorf("stock Xray unavailable: %w", err))
		}
		d.XrayPath = filepath.Join(path, "xray.json")
		d.XraySHA256 = artifactDigest(res.Xray)
		if err := localhost.WritePrivate(d.XrayPath, res.Xray); err != nil {
			return session.Deployment{}, err
		}
		if err := check(ctx, "Xray", a.InstalledVersions()["xray"], xray, d.WorkDir, nil, "run", "-test", "-c", d.XrayPath); err != nil {
			return session.Deployment{}, err
		}
	}
	if a.options.SeedGeo != nil {
		_ = a.options.SeedGeo(a.home)
	}
	if err := shared.SeedProviderCache(d.WorkDir, d.ProviderCache); err != nil {
		return session.Deployment{}, err
	}
	if err := check(ctx, "mihomo", a.InstalledVersions()["mihomo"], mihomo, d.WorkDir, res.MihomoCheck, "-t", "-d", d.WorkDir, "-f", "-"); err != nil {
		if a.options.SeedGeo != nil {
			_ = a.options.SeedGeo(a.home)
		}
		return session.Deployment{}, err
	}
	if err := res.Close(); err != nil {
		return session.Deployment{}, err
	}
	return d, nil
}

// Check has mihomo (and Xray) check what candidate renders to, exactly as
// Prepare does, and keeps nothing: it is how a profile is proven to run
// before it is offered, without touching the running session.
func (a *Adapter) Check(ctx context.Context, candidate session.Candidate) error {
	d, err := a.Prepare(ctx, candidate)
	if err != nil {
		return err
	}
	return shared.DiscardPrepared(d)
}

func artifactDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readArtifact(path, digest string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if artifactDigest(data) != digest {
		return nil, errors.New("previously prepared engine configuration changed")
	}
	return data, nil
}

func (a *Adapter) endpoints(d session.Deployment) ([]shared.SOCKSEndpoint, error) {
	_, idErr := hex.DecodeString(d.ID)
	_, secretErr := hex.DecodeString(d.ControllerSecret)
	host, port, addrErr := net.SplitHostPort(d.ControllerAddr)
	controllerPort, portErr := strconv.Atoi(port)
	if len(d.ID) != 32 || idErr != nil || len(d.ControllerSecret) != 64 || secretErr != nil ||
		d.WorkDir != a.home || host != shared.Loopback || addrErr != nil || portErr != nil ||
		d.MixedPort < 1 || d.MixedPort > 65535 || controllerPort < 1 || controllerPort > 65535 ||
		controllerPort == d.MixedPort {
		return nil, errors.New("invalid owned deployment")
	}
	if d.PrivilegedSocksPort != 0 {
		if d.PrivilegedSocksPort < 1 || d.PrivilegedSocksPort > 65535 ||
			d.PrivilegedSocksPort == d.MixedPort || d.PrivilegedSocksPort == controllerPort ||
			!validPrivilegedAccount(d.PrivilegedSocksUser) || !validPrivilegedAccount(d.PrivilegedSocksPass) {
			return nil, errors.New("invalid privileged upstream listener binding")
		}
		used := []int{d.MixedPort, controllerPort, d.PrivilegedSocksPort}
		for _, port := range d.GroupPorts {
			if port < 1 || port > 65535 || slices.Contains(used, port) {
				return nil, errors.New("invalid policy group listener binding")
			}
			used = append(used, port)
		}
	} else if d.PrivilegedSocksUser != "" || d.PrivilegedSocksPass != "" {
		return nil, errors.New("privileged upstream credentials without port")
	}
	root := filepath.Join(a.deployments, d.ID)
	if d.ConfigPath != filepath.Join(root, "mihomo.yaml") {
		return nil, errors.New("mihomo artifact is outside this deployment")
	}
	if _, err := readArtifact(d.ConfigPath, d.ConfigSHA256); err != nil {
		return nil, fmt.Errorf("verify mihomo artifact: %w", err)
	}
	if d.XrayPath == "" {
		return nil, nil
	}
	if d.XrayPath != filepath.Join(root, "xray.json") {
		return nil, errors.New("Xray artifact is outside this deployment")
	}
	data, err := readArtifact(d.XrayPath, d.XraySHA256)
	if err != nil {
		return nil, fmt.Errorf("verify Xray artifact: %w", err)
	}
	endpoints, err := shared.ReadSOCKSEndpoints(data)
	if err != nil {
		return nil, err
	}
	for _, endpoint := range endpoints {
		if endpoint.Port == d.MixedPort || endpoint.Port == controllerPort ||
			slices.Contains(privilegedPorts(d), endpoint.Port) {
			return nil, errors.New("deployment listener bindings collide")
		}
	}
	return endpoints, nil
}

// privilegedPorts are the listeners kept for the capture service.
func privilegedPorts(d session.Deployment) []int {
	if d.PrivilegedSocksPort == 0 {
		return nil
	}
	return slices.AppendSeq([]int{d.PrivilegedSocksPort}, maps.Values(d.GroupPorts))
}

func validPrivilegedAccount(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (a *Adapter) active() *run {
	a.state.RLock()
	defer a.state.RUnlock()
	return a.current
}

func (a *Adapter) publish(r *run) {
	a.state.Lock()
	defer a.state.Unlock()
	a.current = r
}

// Activate starts the verified configuration from its recorded snapshot.
// Xray is authenticated before mihomo starts. A failed partial start is reaped.
func (a *Adapter) Activate(ctx context.Context, d session.Deployment) (res session.ActivateResult, err error) {
	a.life.Lock()
	defer a.life.Unlock()
	if a.active() != nil {
		return res, errors.New("stop the owned deployment before activating another")
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	endpoints, err := a.endpoints(d)
	if err != nil {
		return res, err
	}
	if err := shared.CheckLAN(ctx, d); err != nil {
		return res, err
	}
	if err := portsFree(ctx, d, endpoints, a.gatewayPort()); err != nil {
		return res, err
	}
	mihomo, err := executable(a.mihomo)
	if err != nil {
		return res, session.Because(session.ReasonEngineMissing, fmt.Errorf("stock mihomo unavailable: %w", err))
	}
	r := &run{deploy: d, endpoints: endpoints, gatewayPort: a.gatewayPort()}
	if a.options.Gateway != nil {
		r.engineSockets = a.options.Gateway.EngineSockets
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, stopRun(context.WithoutCancel(ctx), r))
			if r.primary.running() || r.side.running() {
				a.publish(r)
			}
		}
	}()
	if d.XrayPath != "" {
		xray, err := executable(a.xray)
		if err != nil {
			return res, session.Because(session.ReasonEngineMissing, fmt.Errorf("stock Xray unavailable: %w", err))
		}
		r.side, err = launch(xray, d.WorkDir, "run", "-c", d.XrayPath)
		if err != nil {
			return res, fmt.Errorf("start Xray: %w", err)
		}
		if err := waitReady(ctx, "Xray", r.side, func(ctx context.Context) error {
			return probeOwnedXray(ctx, r)
		}); err != nil {
			return res, err
		}
	}
	// Only the active advanced gateway needs a capability. Keep version
	// checks, config validation, and offline probes on the original binary.
	if r.engineSockets != nil && gatewayLauncher != "" {
		mihomo = gatewayLauncher
	}
	r.primary, err = launch(mihomo, d.WorkDir, "-d", d.WorkDir, "-f", d.ConfigPath)
	if err != nil {
		return res, fmt.Errorf("start mihomo: %w", err)
	}
	budget, err := shared.ReadyBudget(d.Identity)
	if err != nil {
		return res, err
	}
	if err := waitReadyWithin(ctx, budget, "mihomo", r.primary, func(ctx context.Context) error {
		if _, err := probeOwnedMihomo(ctx, r); err != nil {
			return err
		}
		return shared.ProbeReady(ctx, d.ReadyProbePort)
	}); err != nil {
		return res, err
	}
	if verifyGatewayInbound != nil && a.options.Gateway != nil {
		if err := verifyGatewayInbound(ctx, d, a.options.Gateway); err != nil {
			return res, err
		}
	}
	if checkRuleResources != nil {
		if err := checkRuleResources(ctx, d); err != nil {
			return res, err
		}
	}
	if res, err = shared.Replay(ctx, shared.TCPController(d), d); err != nil {
		return res, err
	}
	if _, err := observeRun(ctx, r); err != nil {
		return res, err
	}
	if shared.LANPresent(ctx, d) {
		if err := ownsAddress(r.primary.cmd.Process, d.LANAddress, shared.ProxyPorts(d)); err != nil {
			return res, fmt.Errorf("verify LAN listeners: %w", err)
		}
	}
	if err := shared.VerifyLAN(ctx, d); err != nil {
		return res, err
	}
	if err := shared.CommitProviderCache(d.WorkDir, d.ProviderCache); err != nil {
		return res, err
	}
	a.publish(r)
	return res, nil
}

func launch(bin, dir string, args ...string) (*child, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = engineEnvironment()
	return startChild(cmd)
}

func waitReady(parent context.Context, engine string, proc *child, probe func(context.Context) error) error {
	return waitReadyWithin(parent, readyTime, engine, proc, probe)
}

func waitReadyWithin(parent context.Context, limit time.Duration, engine string, proc *child, probe func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var detail error
	for proc.running() {
		if err := ctx.Err(); err != nil {
			return session.Because(session.ReasonEngineNotReady, errors.Join(fmt.Errorf("%s readiness: %w", engine, err), detail))
		}
		detail = probe(ctx)
		if detail == nil && proc.running() {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-proc.done:
		}
	}
	return session.Because(session.ReasonEngineNotReady, errors.Join(fmt.Errorf("%s exited before readiness", engine), proc.waitErr, detail))
}

func probeOwnedXray(ctx context.Context, r *run) error {
	if len(r.endpoints) == 0 {
		return nil
	}
	ports := make([]int, 0, len(r.endpoints))
	for _, endpoint := range r.endpoints {
		ports = append(ports, endpoint.Port)
	}
	if err := ownsTCP(r.side.cmd.Process, ports); err != nil {
		return fmt.Errorf("verify Xray listener ownership: %w", err)
	}
	for _, endpoint := range r.endpoints {
		if err := shared.ProbeSOCKS(ctx, endpoint); err != nil {
			return fmt.Errorf("authenticate Xray SOCKS inbound: %w", err)
		}
	}
	return nil
}

var gatewayLauncher string
var verifyGatewayChild func(*os.Process, []int, int, func(int) []string) error

var extraOwnedPorts func(session.Deployment) []int
var checkRuleResources func(context.Context, session.Deployment) error

// preflightGateway checks the installed engine before anything is prepared.
// verifyGatewayInbound reads the inbound back before the takeover.
var preflightGateway func(ctx context.Context, mihomo string, g *shared.Gateway) error
var verifyGatewayInbound func(context.Context, session.Deployment, *shared.Gateway) error

func verifyMihomoListeners(r *run) error {
	_, raw, err := net.SplitHostPort(r.deploy.ControllerAddr)
	if err != nil {
		return err
	}
	controller, err := strconv.Atoi(raw)
	if err != nil {
		return err
	}
	ports := append(shared.ProxyPorts(r.deploy), controller)
	ports = append(ports, privilegedPorts(r.deploy)...)
	if extraOwnedPorts != nil {
		ports = append(ports, extraOwnedPorts(r.deploy)...)
	}
	if r.deploy.ReadyProbePort != 0 {
		ports = append(ports, r.deploy.ReadyProbePort)
	}
	if r.engineSockets != nil && verifyGatewayChild != nil {
		return verifyGatewayChild(r.primary.cmd.Process, ports, r.gatewayPort, r.engineSockets)
	}
	if err := ownsTCP(r.primary.cmd.Process, ports); err != nil {
		return fmt.Errorf("verify mihomo listener ownership: %w", err)
	}
	if r.gatewayPort != 0 {
		if err := ownsGatewayTCP(r.primary.cmd.Process, r.gatewayPort); err != nil {
			return fmt.Errorf("verify mihomo gateway listener ownership: %w", err)
		}
	}
	return nil
}

func (a *Adapter) gatewayPort() int {
	if a.options.Gateway == nil {
		return 0
	}
	return a.options.Gateway.RedirPort
}

func probeOwnedMihomo(ctx context.Context, r *run) (map[string]session.ObservedGroup, error) {
	if err := verifyMihomoListeners(r); err != nil {
		return nil, err
	}
	if r.deploy.PrivilegedSocksPort != 0 {
		ep := shared.SOCKSEndpoint{
			Port:     r.deploy.PrivilegedSocksPort,
			User:     r.deploy.PrivilegedSocksUser,
			Password: r.deploy.PrivilegedSocksPass,
		}
		if err := shared.ProbeSOCKS(ctx, ep); err != nil {
			return nil, fmt.Errorf("authenticate privileged SOCKS inbound: %w", err)
		}
	}
	return observeMihomo(ctx, r.deploy)
}

func requirePorts(found map[int]bool, ports []int) error {
	for _, port := range ports {
		if !found[port] {
			return fmt.Errorf("owned child has no TCP listener on port %d", port)
		}
	}
	return nil
}

func observeRun(ctx context.Context, r *run) (session.Observation, error) {
	if r == nil || !r.primary.running() && !r.side.running() {
		return session.Observation{}, nil
	}
	observation := session.Observation{Running: true, DeploymentID: r.deploy.ID}
	if !r.primary.running() || (r.deploy.XrayPath != "" && !r.side.running()) {
		return observation, errors.New("an owned engine exited")
	}
	if err := probeOwnedXray(ctx, r); err != nil {
		return observation, err
	}
	groups, err := probeOwnedMihomo(ctx, r)
	if err != nil {
		return observation, err
	}
	if !r.primary.running() || (r.deploy.XrayPath != "" && !r.side.running()) {
		return observation, errors.New("an owned engine exited during readback")
	}
	observation.Groups = groups
	return observation, nil
}

// Observe reads back the running owned deployment through its private control endpoints.
func (a *Adapter) Observe(ctx context.Context) (session.Observation, error) {
	return observeRun(ctx, a.active())
}

// Select changes one group and confirms its actual choice through the controller.
func (a *Adapter) Select(ctx context.Context, group, member string) error {
	a.life.Lock()
	defer a.life.Unlock()
	r := a.active()
	if r == nil || !r.primary.running() {
		return errors.New("no owned mihomo is running")
	}
	if _, err := probeOwnedMihomo(ctx, r); err != nil {
		return err
	}
	return shared.TCPController(r.deploy).Select(ctx, group, member)
}

// ProviderMembers lists the proxy names each proxy provider of the running
// deployment holds.
func (a *Adapter) ProviderMembers(ctx context.Context) (map[string][]string, error) {
	r := a.active()
	if r == nil {
		return nil, errors.New("no owned mihomo is running")
	}
	return shared.ProviderMembers(ctx, shared.TCPController(r.deploy))
}

// Unpin returns a URLTest or Fallback group to automatic selection.
func (a *Adapter) Unpin(ctx context.Context, group string) error {
	a.life.Lock()
	defer a.life.Unlock()
	r := a.active()
	if r == nil || !r.primary.running() {
		return errors.New("no owned mihomo is running")
	}
	return shared.TCPController(r.deploy).Unpin(ctx, group)
}

// ReconcileProviders updates the providers the choices of d wait for and
// replays them. It does not hold the lifecycle lock through a provider
// wait, so a stop never queues behind it.
func (a *Adapter) ReconcileProviders(ctx context.Context, d session.Deployment) (session.ActivateResult, error) {
	r := a.active()
	if r == nil || !r.primary.running() || r.deploy.ID != d.ID {
		return session.ActivateResult{}, errors.New("the deployment is not running")
	}
	return shared.ReconcileProviders(ctx, shared.TCPController(r.deploy), &a.flights, d)
}

func stopRun(ctx context.Context, r *run) error {
	if r == nil {
		return nil
	}
	return errors.Join(r.primary.stop(ctx), r.side.stop(ctx))
}

// Stop terminates and reaps the owned children, in reverse dependency order.
func (a *Adapter) Stop(ctx context.Context) error {
	a.life.Lock()
	defer a.life.Unlock()
	r := a.active()
	err := stopRun(ctx, r)
	if r == nil || !r.primary.running() && !r.side.running() {
		a.publish(nil)
	}
	return err
}

// GeoDirectory returns the private home passed to the stock engine.
func (a *Adapter) GeoDirectory() string { return a.home }

// RestoreGeo repairs the databases there from the bundled ones.
func (a *Adapter) RestoreGeo() error {
	if a.options.SeedGeo == nil {
		return errors.New("no bundled geographic databases")
	}
	return a.options.SeedGeo(a.home)
}
