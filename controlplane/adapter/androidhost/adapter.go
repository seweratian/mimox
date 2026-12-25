package androidhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// Controller is the stock controller of a running deployment, reached
// through the host's private Unix socket. The secret never leaves Go.
type Controller interface {
	VerifyInbounds(context.Context, session.Deployment) error
	Groups(context.Context) (map[string]session.ObservedGroup, error)
	Select(context.Context, string, string) error
	Unpin(context.Context, string) error
	Providers(ctx context.Context, kind string) (map[string]shared.ProviderStatus, error)
	UpdateProvider(ctx context.Context, kind, name string) error
	ProxyGroups(context.Context) ([]session.ProxyGroup, error)
	Rules(context.Context) ([]session.RuleInfo, error)
	DNSQuery(ctx context.Context, name, qtype string) (session.DNSResult, error)
	Delay(context.Context, string, string, time.Duration) (int, error)
	Connections(context.Context) (session.ConnectionsSnapshot, error)
	CloseConnection(context.Context, string) error
	CloseAllConnections(context.Context) error
	TrafficSample(context.Context) (session.TrafficSnapshot, error)
	Memory(context.Context) (session.Counter, error)
}

// releaseTimeout bounds a release that must run even after its caller gave up.
const releaseTimeout = 15 * time.Second

// maxSocketPath stays below sun_path (108 bytes on Android).
const maxSocketPath = 100

// Adapter implements session.EngineAdapter, session.CaptureAdapter and the
// API's RuntimeReader for the Android host. The VPN and the core share one
// lifecycle on Android, so releasing the capture stops the whole stack.
type Adapter struct {
	bridge                     HostBridge
	home, deployments, sockets string
	controller                 func(socket, secret string) Controller

	// mu guards the fields below and is never held across a bridge call.
	mu sync.Mutex
	// epoch mirrors the Kotlin VpnGate, the only source of grant epochs:
	// every grant and revocation there names a new one and reports it here.
	epoch   uint64
	revoked bool
	current *session.Deployment
	// revocation describes the last revocation and whether it was released.
	revocation string
	// reconcile actively converges the session coordinator on system events.
	reconcile func(context.Context) error
	// flights guards manual provider updates; it has its own lock.
	flights shared.Flights
}

// SetReconciler binds a callback (such as session.Coordinator.Reconcile) that
// OnRevoked invokes after releasing the host stack so a running session
// converges immediately without waiting for a client Inspect call.
func (a *Adapter) SetReconciler(fn func(context.Context) error) {
	a.mu.Lock()
	a.reconcile = fn
	a.mu.Unlock()
}

// New binds the adapter to the app's private data directory.
func New(dataDir string, bridge HostBridge) (*Adapter, error) {
	if bridge == nil {
		return nil, errors.New("android host bridge is required")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	a := &Adapter{
		bridge: bridge, home: filepath.Join(root, "engine"), deployments: filepath.Join(root, "deployments"),
		sockets:    filepath.Join(root, "run"),
		controller: func(socket, secret string) Controller { return shared.UnixController(socket, secret) },
	}
	if len(a.socketPath(strings.Repeat("0", 32))) > maxSocketPath {
		return nil, fmt.Errorf("data directory %q is too long for a controller socket", root)
	}
	for _, dir := range []string{a.home, a.deployments, a.sockets} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *Adapter) socketPath(id string) string { return filepath.Join(a.sockets, id[:16]+".sock") }

func (a *Adapter) request(d session.Deployment, epoch uint64) StartRequest {
	return StartRequest{DeploymentID: d.ID, HomeDir: d.WorkDir, ConfigPath: d.ConfigPath, XrayPath: d.XrayPath,
		ControllerSocket: d.ControllerAddr, Secret: d.ControllerSecret, GrantEpoch: epoch}
}

// Prepare renders the candidate into private artifacts and has the linked
// core validate them while the previous deployment keeps running.
func (a *Adapter) Prepare(ctx context.Context, candidate session.Candidate) (_ session.Deployment, err error) {
	// The linked core loads every provider before Start returns, within
	// the same budget a desktop engine gets.
	if _, err := shared.ReadyBudget(candidate.Identity); err != nil {
		return session.Deployment{}, err
	}
	hosted, err := shared.RenderHosted(ctx, candidate)
	if err != nil {
		return session.Deployment{}, err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return session.Deployment{}, err
	}
	id := hex.EncodeToString(raw[:])
	dir := filepath.Join(a.deployments, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		return session.Deployment{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	d := session.Deployment{
		ID: id, PlanID: candidate.PlanID, ConfigPath: filepath.Join(dir, "mihomo.yaml"), WorkDir: a.home,
		ControllerAddr: a.socketPath(id), ControllerSecret: hosted.Secret, ConfigSHA256: digest(hosted.Mihomo),
		HTTPPort: candidate.Inbounds.HTTP, SocksPort: candidate.Inbounds.SOCKS, LANAddress: candidate.Inbounds.Address,
		MixedPort: hosted.MixedPort, Bindings: hosted.Bindings, ProviderCache: hosted.ProviderCache,
	}
	if err := localhost.WritePrivate(d.ConfigPath, hosted.Mihomo); err != nil {
		return session.Deployment{}, err
	}
	if len(hosted.Xray) > 0 {
		d.XrayPath, d.XraySHA256 = filepath.Join(dir, "xray.json"), digest(hosted.Xray)
		if err := localhost.WritePrivate(d.XrayPath, hosted.Xray); err != nil {
			return session.Deployment{}, err
		}
	}
	if err := shared.SeedProviderCache(d.WorkDir, d.ProviderCache); err != nil {
		return session.Deployment{}, err
	}
	if err := a.bridge.Validate(ctx, a.request(d, 0)); err != nil {
		return session.Deployment{}, validateError(err)
	}
	return d, nil
}

// validateError turns the linked core's rejection into the same
// *session.EngineCheckError the desktop's mihomo -t gives, at stage
// "validate"; the host's raw message goes no further. A failure to reach
// the host stays as it is.
func validateError(err error) error {
	var host *HostError
	if !errors.As(err, &host) || host.Code != "ValidateFailed" {
		return fmt.Errorf("validate with the Android core: %w", err)
	}
	engine, output := "mihomo", host.Message
	if rest, ok := strings.CutPrefix(output, "xray: "); ok {
		engine, output = "Xray", rest
	}
	check := shared.EngineCheck(engine, controlplane.EngineVersions()[strings.ToLower(engine)], "validate", -1, output, nil)
	check.Err = &HostError{Code: host.Code, Message: check.SanitizedMessage}
	return check
}

// Check has the linked core check what candidate renders to, exactly as
// Prepare does, and keeps nothing.
func (a *Adapter) Check(ctx context.Context, candidate session.Candidate) error {
	d, err := a.Prepare(ctx, candidate)
	if err != nil {
		return err
	}
	return shared.DiscardPrepared(d)
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// verify refuses a deployment unless every artifact is one Prepare wrote:
// exact paths under this adapter's directories and unchanged contents.
func (a *Adapter) verify(d session.Deployment) error {
	if raw, err := hex.DecodeString(d.ID); err != nil || len(raw) != 16 || hex.EncodeToString(raw) != d.ID {
		return artifactError("deployment ID %q", d.ID)
	}
	dir := filepath.Join(a.deployments, d.ID)
	if d.WorkDir != a.home || d.ControllerAddr != a.socketPath(d.ID) || len(d.ControllerSecret) != 64 {
		return artifactError("deployment %s does not belong to this host", d.ID)
	}
	if err := verifyFile(d.ConfigPath, filepath.Join(dir, "mihomo.yaml"), d.ConfigSHA256); err != nil {
		return err
	}
	if d.XrayPath == "" && d.XraySHA256 == "" {
		return nil
	}
	return verifyFile(d.XrayPath, filepath.Join(dir, "xray.json"), d.XraySHA256)
}

func verifyFile(path, want, sum string) error {
	if path != want {
		return artifactError("%s is outside its deployment", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return artifactError("%v", err)
	}
	if digest(data) != sum {
		return artifactError("%s changed after preparation", filepath.Base(path))
	}
	return nil
}

// Activate starts the host stack for d, then replays its selections. A start
// that returns after a revocation is released at once and fails.
func (a *Adapter) Activate(ctx context.Context, d session.Deployment) (session.ActivateResult, error) {
	if err := a.verify(d); err != nil {
		return session.ActivateResult{}, err
	}
	a.mu.Lock()
	if a.revoked {
		a.mu.Unlock()
		return session.ActivateResult{}, ErrRevoked
	}
	epoch := a.epoch
	a.mu.Unlock()

	if err := shared.CheckLAN(ctx, d); err != nil {
		return session.ActivateResult{}, err
	}
	startErr := a.bridge.Start(ctx, a.request(d, epoch))

	a.mu.Lock()
	late := a.epoch != epoch || a.revoked
	if !late && startErr == nil {
		active := d
		a.current = &active
	}
	a.mu.Unlock()
	if late {
		stopErr := a.release(ctx)
		a.recordRelease("a start that completed after the revocation", stopErr)
		return session.ActivateResult{}, errors.Join(ErrRevoked, startErr, stopErr)
	}
	if startErr != nil {
		return session.ActivateResult{}, errors.Join(startErr, a.release(ctx))
	}
	c := a.controller(d.ControllerAddr, d.ControllerSecret)
	if err := errors.Join(c.VerifyInbounds(ctx, d), shared.VerifyLAN(ctx, d)); err != nil {
		return session.ActivateResult{}, errors.Join(err, a.release(ctx))
	}
	res, err := shared.Replay(ctx, c, d)
	if err == nil {
		// Start returned once every provider loaded: the generation is ready.
		err = shared.CommitProviderCache(d.WorkDir, d.ProviderCache)
	}
	if err != nil {
		return res, errors.Join(err, a.release(ctx))
	}
	return res, nil
}

// release stops the host stack even if ctx is done, and succeeds only when
// the readback proves all three resources stopped and the host's stop
// itself raised nothing. Once the three are off the deployment is gone
// either way; a stop error (a network callback the system kept, say) is
// still returned, so the session stays Degraded with it until a stop
// goes through.
func (a *Adapter) release(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	stopErr := a.bridge.Stop(ctx)
	st, err := a.bridge.Observe(ctx)
	if err != nil {
		return errors.Join(stopErr, fmt.Errorf("read back the Android host: %w", err))
	}
	if remaining := st.running(); len(remaining) > 0 {
		return errors.Join(stopErr, fmt.Errorf("Android host still holds %s", strings.Join(remaining, ", ")))
	}
	a.mu.Lock()
	a.current = nil
	a.mu.Unlock()
	return stopErr
}

// running lists the resources not proven stopped.
func (s HostState) running() []string {
	var out []string
	for _, r := range []struct{ name, state string }{
		{"vpnInterface", s.VPNInterface}, {"foregroundService", s.ForegroundService}, {"coreResource", s.Core},
	} {
		if r.state != session.ResourceOff {
			out = append(out, r.name)
		}
	}
	return out
}

func (a *Adapter) recordRelease(what string, err error) {
	message := "VPN permission was revoked; " + what + " was released"
	if err != nil {
		message = "VPN permission was revoked; releasing " + what + " failed: " + err.Error()
	}
	a.mu.Lock()
	a.revocation = message
	a.mu.Unlock()
}

// SetEpoch adopts the host's current grant epoch when the control plane
// starts, before any start request is issued.
func (a *Adapter) SetEpoch(epoch uint64) {
	a.mu.Lock()
	a.epoch = epoch
	a.mu.Unlock()
}

// advance moves to the host's epoch, refusing one older than the last seen:
// a late callback must not undo a newer grant or revocation.
func (a *Adapter) advance(epoch uint64) error {
	if epoch < a.epoch {
		return fmt.Errorf("%w: %d is older than %d", ErrStaleEpoch, epoch, a.epoch)
	}
	a.epoch = epoch
	return nil
}

// OnRevoked is the system's revocation event under the host's new epoch. It
// bypasses the session's command order: later starts are refused at once and
// the stack is released. If a reconciler is bound, it actively converges the
// session immediately. It returns the release result, which is also kept for
// Observe.
func (a *Adapter) OnRevoked(ctx context.Context, epoch uint64) error {
	a.mu.Lock()
	if err := a.advance(epoch); err != nil {
		a.mu.Unlock()
		return err
	}
	a.revoked = true
	reconcile := a.reconcile
	a.mu.Unlock()
	err := a.release(ctx)
	a.recordRelease("the running VPN", err)
	if reconcile != nil {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		_ = reconcile(rctx)
	}
	return err
}

// OnGranted records new VPN consent under the host's new epoch. Starts
// issued before it stay invalid.
func (a *Adapter) OnGranted(epoch uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.advance(epoch); err != nil {
		return err
	}
	a.revoked = false
	a.revocation = ""
	return nil
}

func (a *Adapter) active() *session.Deployment {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.current
}

// Observe reports the core this adapter started, read back from the host.
func (a *Adapter) Observe(ctx context.Context) (session.Observation, error) {
	st, err := a.bridge.Observe(ctx)
	if err != nil {
		return session.Observation{}, err
	}
	// Anything not proven off counts as running so that a release must prove it.
	obs := session.Observation{Running: st.Core != session.ResourceOff, DeploymentID: st.DeploymentID}
	if obs.Running && st.Core != session.ResourceOn {
		// Unknown once Xray exits under a running mihomo: not a working session.
		return obs, fmt.Errorf("the Android core reads back %q: an engine exited or did not settle", st.Core)
	}
	d := a.active()
	if !obs.Running || d == nil || st.DeploymentID != d.ID {
		return obs, nil
	}
	obs.Groups, err = a.controller(d.ControllerAddr, d.ControllerSecret).Groups(ctx)
	return obs, err
}

// Select changes a group through the private controller without restarting.
func (a *Adapter) Select(ctx context.Context, group, member string) error {
	d := a.active()
	if d == nil {
		return errors.New("no Android deployment is running")
	}
	return a.controller(d.ControllerAddr, d.ControllerSecret).Select(ctx, group, member)
}

// ProviderMembers lists the proxy names each proxy provider of the running
// deployment holds.
func (a *Adapter) ProviderMembers(ctx context.Context) (map[string][]string, error) {
	d := a.active()
	if d == nil {
		return nil, errors.New("no Android deployment is running")
	}
	return shared.ProviderMembers(ctx, a.controller(d.ControllerAddr, d.ControllerSecret))
}

// Unpin returns a URLTest or Fallback group to automatic selection.
func (a *Adapter) Unpin(ctx context.Context, group string) error {
	d := a.active()
	if d == nil {
		return errors.New("no Android deployment is running")
	}
	return a.controller(d.ControllerAddr, d.ControllerSecret).Unpin(ctx, group)
}

// ReconcileProviders replays the choices of d that waited for a provider.
func (a *Adapter) ReconcileProviders(ctx context.Context, d session.Deployment) (session.ActivateResult, error) {
	if active := a.active(); active == nil || active.ID != d.ID {
		return session.ActivateResult{}, errors.New("the deployment is not running")
	}
	return shared.ReconcileProviders(ctx, a.controller(d.ControllerAddr, d.ControllerSecret), &a.flights, d)
}

// CleanupStartup reconciles an interrupted journal with the single Android
// host. The VPN and linked core belong to the service, not to a saved PID.
// Xray is a child process, so also verify its recorded SOCKS listeners are
// gone even when a newly created service has no child handle.
func (a *Adapter) CleanupStartup(ctx context.Context, recorded []session.Deployment) error {
	st, err := a.bridge.Observe(ctx)
	if err != nil {
		return err
	}
	if len(st.running()) != 0 {
		if err := a.release(ctx); err != nil {
			return err
		}
	}
	for _, d := range recorded {
		for key, value := range d.Bindings {
			if !strings.HasPrefix(key, "xray.") || !strings.HasSuffix(key, ".port") {
				continue
			}
			port, err := strconv.Atoi(fmt.Sprint(value))
			if err != nil || port < 1 || port > 65535 {
				return errors.New("invalid recorded Xray listener")
			}
			listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				return fmt.Errorf("previous Xray listener unavailable: %w", err)
			}
			if err := listener.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Stop releases the whole host stack and proves it stopped.
func (a *Adapter) Stop(ctx context.Context) error { return a.release(ctx) }

func (a *Adapter) runtime(id string) (*session.Deployment, error) {
	d := a.active()
	if d == nil || d.ID != id {
		return nil, session.ErrDeploymentChanged
	}
	return d, nil
}

// Rules implements the API's RuntimeDiagnostics.
func (a *Adapter) Rules(ctx context.Context, id string) ([]session.RuleInfo, error) {
	d, err := a.runtime(id)
	if err != nil {
		return nil, err
	}
	rules, err := a.controller(d.ControllerAddr, d.ControllerSecret).Rules(ctx)
	if a.active() != d {
		return nil, session.ErrDeploymentChanged
	}
	return rules, err
}

// RuleProviders implements the API's RuntimeDiagnostics.
func (a *Adapter) RuleProviders(ctx context.Context, id string) ([]session.RuleProvider, error) {
	d, err := a.runtime(id)
	if err != nil {
		return nil, err
	}
	providers, err := shared.RuleProviders(ctx, a.controller(d.ControllerAddr, d.ControllerSecret))
	if a.active() != d {
		return nil, session.ErrDeploymentChanged
	}
	return providers, err
}

// ProviderSource implements the API's RuntimeDiagnostics.
func (a *Adapter) ProviderSource(id, name string) (catalog.Config, []byte, error) {
	d, err := a.runtime(id)
	if err != nil {
		return nil, nil, err
	}
	return shared.ProviderSource(*d, name)
}

// UpdateRuleProvider implements the API's RuntimeDiagnostics.
func (a *Adapter) UpdateRuleProvider(ctx context.Context, id, name string) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	err = shared.UpdateRuleProvider(ctx, a.controller(d.ControllerAddr, d.ControllerSecret), &a.flights, id, name)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// DNSQuery implements the API's RuntimeDiagnostics.
func (a *Adapter) DNSQuery(ctx context.Context, id, name, qtype string) (session.DNSResult, error) {
	d, err := a.runtime(id)
	if err != nil {
		return session.DNSResult{}, err
	}
	res, err := a.controller(d.ControllerAddr, d.ControllerSecret).DNSQuery(ctx, name, qtype)
	if a.active() != d {
		return session.DNSResult{}, session.ErrDeploymentChanged
	}
	return res, err
}

// ProxyGroups implements the API's RuntimeReader.
func (a *Adapter) ProxyGroups(ctx context.Context, id string) ([]session.ProxyGroup, error) {
	d, err := a.runtime(id)
	if err != nil {
		return nil, err
	}
	groups, err := a.controller(d.ControllerAddr, d.ControllerSecret).ProxyGroups(ctx)
	if a.active() != d {
		return nil, session.ErrDeploymentChanged
	}
	if err != nil {
		return nil, err
	}
	return session.OrderProxyGroups(groups, d.GroupOrder), nil
}

// Delay implements the API's RuntimeReader.
func (a *Adapter) Delay(ctx context.Context, id, name, target string, timeout time.Duration) (int, error) {
	d, err := a.runtime(id)
	if err != nil {
		return 0, err
	}
	delay, err := a.controller(d.ControllerAddr, d.ControllerSecret).Delay(ctx, name, target, timeout)
	if a.active() != d {
		return 0, session.ErrDeploymentChanged
	}
	return delay, err
}

// Connections implements the API's RuntimeInspector.
func (a *Adapter) Connections(ctx context.Context, id string) (session.ConnectionsSnapshot, error) {
	d, err := a.runtime(id)
	if err != nil {
		return session.ConnectionsSnapshot{}, err
	}
	snap, err := a.controller(d.ControllerAddr, d.ControllerSecret).Connections(ctx)
	if a.active() != d {
		return session.ConnectionsSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = id
	return snap, err
}

// CloseConnection implements the API's RuntimeInspector.
func (a *Adapter) CloseConnection(ctx context.Context, id, connID string) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	err = a.controller(d.ControllerAddr, d.ControllerSecret).CloseConnection(ctx, connID)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// CloseAllConnections implements the API's RuntimeInspector.
func (a *Adapter) CloseAllConnections(ctx context.Context, id string) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	err = a.controller(d.ControllerAddr, d.ControllerSecret).CloseAllConnections(ctx)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// Traffic implements the API's RuntimeInspector.
func (a *Adapter) Traffic(ctx context.Context, id string) (session.TrafficSnapshot, error) {
	d, err := a.runtime(id)
	if err != nil {
		return session.TrafficSnapshot{}, err
	}
	snap, err := a.controller(d.ControllerAddr, d.ControllerSecret).TrafficSample(ctx)
	if a.active() != d {
		return session.TrafficSnapshot{}, session.ErrDeploymentChanged
	}
	snap.DeploymentID = id
	return snap, err
}

// Memory implements the API's RuntimeInspector. mihomo runs in the control
// plane's own process, so the figure covers both.
func (a *Adapter) Memory(ctx context.Context, id string) (session.MemorySnapshot, error) {
	d, err := a.runtime(id)
	if err != nil {
		return session.MemorySnapshot{}, err
	}
	inUse, err := a.controller(d.ControllerAddr, d.ControllerSecret).Memory(ctx)
	if a.active() != d {
		return session.MemorySnapshot{}, session.ErrDeploymentChanged
	}
	return session.MemorySnapshot{DeploymentID: id, InUse: inUse}, err
}

// SetMode implements the API's ModeSetter.
func (a *Adapter) SetMode(ctx context.Context, id, mode string) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	// The embedded controller disables PATCH /configs. Use the lifecycle-fenced host instead.
	err = a.bridge.SetMode(ctx, id, mode)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// UnpinProxy clears a fixed choice on an automatic proxy group in deployment id.
func (a *Adapter) UnpinProxy(ctx context.Context, id, group string) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	unpinner, ok := a.controller(d.ControllerAddr, d.ControllerSecret).(interface {
		Unpin(context.Context, string) error
	})
	if !ok {
		return errors.New("unpin unavailable")
	}
	err = unpinner.Unpin(ctx, group)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// StreamLogs uses the deployment's private socket. It holds no lifecycle lock.
func (a *Adapter) StreamLogs(ctx context.Context, id string, emit func(string, string)) error {
	d, err := a.runtime(id)
	if err != nil {
		return err
	}
	reader, ok := a.controller(d.ControllerAddr, d.ControllerSecret).(interface {
		StreamLogs(context.Context, func(string, string)) error
	})
	if !ok {
		return errors.New("logs unavailable")
	}
	err = reader.StreamLogs(ctx, emit)
	if a.active() != d {
		return session.ErrDeploymentChanged
	}
	return err
}

// GeoDirectory returns the private home passed to the stock engine.
func (a *Adapter) GeoDirectory() string { return a.home }

// InstalledVersions reports that Android links mihomo and bundles libxray.so
// inside the APK rather than verifying external desktop executables.
func (a *Adapter) InstalledVersions() map[string]string {
	return map[string]string{"mihomo": "embedded", "xray": "embedded"}
}
