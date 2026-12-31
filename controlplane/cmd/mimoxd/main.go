// Command mimoxd runs the private MimoX control plane in the foreground.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/adapter/winsvc"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/daemon"
	"github.com/seweratian/mimox/controlplane/session"
)

var routerTasks func(*daemon.Home, *stockengine.Options) func(context.Context, *session.Coordinator, *stockengine.Adapter)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mimoxd:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	return runWithAdapters(ctx, args, stderr, nil, nil)
}

// hangups is notifyHangup; tests replace it to send a reconcile request.
var hangups = notifyHangup

type options struct {
	flags                         *flag.FlagSet
	dataDir, mihomo, xray, listen string
	captureMode                   string
	gateway                       *gatewayFlags
	privilegedPipe                string
	disablePrivileged             bool
	remoteListen                  string
	remoteAllowPublic             bool
	reconnect                     bool
}

func parseOptions(args []string, stderr io.Writer) (*options, error) {
	flags := flag.NewFlagSet("mimoxd", flag.ContinueOnError)
	flags.SetOutput(stderr)
	o := &options{flags: flags}
	flags.StringVar(&o.dataDir, "data-dir", "", "private data directory (default: user config directory)")
	flags.StringVar(&o.mihomo, "mihomo-bin", "mihomo", "stock mihomo executable")
	flags.StringVar(&o.xray, "xray-bin", "xray", "stock Xray executable used as needed")
	flags.StringVar(&o.listen, "listen", "", "private endpoint (unix:/absolute/path or 127.0.0.1:0)")
	flags.StringVar(&o.captureMode, "capture-mode", "auto", "system capture: auto, none or "+gatewayMode)
	flags.StringVar(&o.privilegedPipe, "privileged-pipe", "", "mimox-svc named pipe or socket path override")
	flags.BoolVar(&o.disablePrivileged, "disable-privileged", false, "disable mimox-svc privileged capture (TUN)")
	flags.StringVar(&o.remoteListen, "remote-listen", "", "optional HTTPS remote control listener ip:port (default off)")
	flags.BoolVar(&o.remoteAllowPublic, "remote-allow-public", false, "allow --remote-listen on a wildcard or public address")
	flags.BoolVar(&o.reconnect, "auto-reconnect", false, "start again the session left running before the daemon stopped (routers)")
	o.gateway = addGatewayFlags(flags)
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, errors.New("unexpected daemon arguments")
	}
	var err error
	if o.dataDir == "" {
		o.dataDir, err = localhost.DefaultDataDir()
	}
	return o, err
}

// openRemote opens the HTTPS listener for remote control; none by default.
func openRemote(dir string, o *options) (net.Listener, remote.Status, error) {
	if o.remoteListen == "" {
		if o.remoteAllowPublic {
			return nil, remote.Status{}, errors.New("--remote-allow-public needs --remote-listen")
		}
		return nil, remote.Status{}, nil
	}
	address, err := remote.CheckListen(o.remoteListen, o.remoteAllowPublic)
	if err != nil {
		return nil, remote.Status{}, err
	}
	cert, fingerprint, err := remote.LoadOrCreateCert(dir, address.Addr(), time.Now())
	if err != nil {
		return nil, remote.Status{}, fmt.Errorf("remote certificate: %w", err)
	}
	listener, err := net.Listen("tcp", address.String())
	if err != nil {
		return nil, remote.Status{}, fmt.Errorf("remote listen: %w", err)
	}
	status := remote.Status{Enabled: true, Listen: listener.Addr().String(), CertSHA256: fingerprint}
	return tls.NewListener(listener, remote.TLSConfig(cert)), status, nil
}

func runWithAdapters(ctx context.Context, args []string, stderr io.Writer, injected session.CaptureAdapter, injectedPrivileged session.PrivilegedAdapter) (err error) {
	o, err := parseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	home, err := daemon.Open(ctx, o.dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, home.Close()) }()

	// The remote listener opens before the capture adapter, so a gateway
	// keeps its actual port direct.
	remoteDir := filepath.Join(home.Dir(), "remote")
	tokens, err := remote.OpenTokens(remoteDir)
	if err != nil {
		return err
	}
	remoteListener, remoteStatus, err := openRemote(remoteDir, o)
	if err != nil {
		return err
	}
	if remoteListener != nil {
		defer remoteListener.Close()
		o.gateway.remotePort = remoteListener.Addr().(*net.TCPAddr).Port
	}

	engineOptions := stockengine.Options{SeedGeo: seedGeo}
	captureAdapter := injected
	if captureAdapter == nil {
		captureAdapter, engineOptions.Gateway, err = newCapture(o.captureMode, home.Dir(), o.flags, o.gateway)
		if err != nil {
			return err
		}
	}
	privilegedAdapter := injectedPrivileged
	if privilegedAdapter == nil && winsvc.DefaultPipeName != "" && !o.disablePrivileged && o.captureMode == "auto" && injected == nil {
		privilegedAdapter, err = winsvc.New(home.Dir(), o.privilegedPipe)
		if err != nil {
			return err
		}
	}
	engineOptions.PrivilegedUpstream = privilegedAdapter != nil && !o.disablePrivileged
	var startRouter func(context.Context, *session.Coordinator, *stockengine.Adapter)
	if routerTasks != nil {
		startRouter = routerTasks(home, &engineOptions)
	}
	engine, err := stockengine.New(home.Dir(), o.mihomo, o.xray, engineOptions)
	if err != nil {
		return err
	}
	if err := engine.RestoreGeo(); err != nil {
		return fmt.Errorf("install bundled geodata: %w", err)
	}
	// procd launches both instances together. Startup cleanup already uses
	// the helper, before automatic reconnect or any management request.
	if o.captureMode == gatewayMode && o.gateway.helper != "" && injected == nil {
		waitForHelper(ctx, captureAdapter, 15*time.Second)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	coordinator, err := home.OpenSession(ctx, engine, captureAdapter, privilegedAdapter)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, daemon.CloseSession(coordinator)) }()

	listener, token, err := home.Listen(o.listen)
	if err != nil {
		return err
	}
	product := api.New(home.Store, coordinator, home.Settings, token, engine)
	if reader, ok := privilegedAdapter.(api.PrivilegedConnectionsReader); ok {
		product.SetPrivilegedConnections(reader)
	}
	// A shutdown request ends the daemon exactly as SIGTERM does.
	ctx, requestShutdown := context.WithCancel(ctx)
	defer requestShutdown()
	product.AllowShutdown(requestShutdown)
	product.EnableRemoteAdmin(tokens, remoteStatus)

	// Everything below ends with requestCtx and is waited for before the
	// session closes.
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	var tasks sync.WaitGroup
	defer tasks.Wait()
	defer cancelRequests()
	if startRouter != nil {
		tasks.Go(func() { startRouter(requestCtx, coordinator, engine) })
	}

	servers := []*http.Server{daemon.NewServer(requestCtx, product)}
	listeners := []net.Listener{listener}
	fmt.Fprintln(stderr, "mimoxd listening on", listener.Addr())
	if remoteListener != nil {
		servers = append(servers, daemon.NewServer(requestCtx, product.RemoteHandler(tokens, remote.NewLimiter())))
		listeners = append(listeners, remoteListener)
		fmt.Fprintln(stderr, "mimoxd remote control on", remoteStatus.Listen, "certificate sha256", remoteStatus.CertSHA256)
	}
	served := make(chan error, len(servers))
	for i, server := range servers {
		go func() {
			err := server.Serve(listeners[i])
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			served <- err
		}()
	}
	tasks.Go(func() {
		home.RefreshSubscriptions(requestCtx, product, func(error) {
			fmt.Fprintln(stderr, "mimoxd: automatic subscription refresh did not complete")
		})
	})
	tasks.Go(func() {
		home.CountTraffic(requestCtx, product, func(err error) { fmt.Fprintln(stderr, "mimoxd: daily traffic:", err) })
	})
	hangup, stopHangup := hangups()
	defer stopHangup()
	tasks.Go(func() { reconcile(requestCtx, coordinator, hangup, o.captureMode == gatewayMode && injected == nil) })
	if o.reconnect {
		// After the endpoints serve, so a slow or failing start never
		// blocks the CLI, LuCI or remote control.
		tasks.Go(func() {
			autoReconnect(requestCtx, coordinator, home.Store, stderr)
		})
	}

	select {
	case err = <-served:
	case <-ctx.Done():
	}
	// Cancel blocked downloads and stop accepting new work before releasing
	// the coordinator and its engine processes.
	cancelRequests()
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, server := range servers {
		err = errors.Join(err, daemon.StopServer(drain, server))
	}
	return err
}

// reconcile has Inspect re-observe the capture and reload a gateway table
// that a firewall restart dropped, even when no client is polling: at once on
// SIGHUP (OpenWrt hotplug), and every 30 seconds for a gateway.
func reconcile(ctx context.Context, coordinator *session.Coordinator, hangup <-chan os.Signal, gateway bool) {
	var tick <-chan time.Time
	if gateway {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-hangup:
		}
		_, _ = coordinator.Inspect(ctx) // faults are published in the snapshot
	}
}
