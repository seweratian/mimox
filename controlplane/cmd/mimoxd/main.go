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
	"runtime"
	"syscall"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/adapter/scheduler"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/adapter/stockengine"
	"github.com/seweratian/mimox/controlplane/adapter/winsvc"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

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

func runWithCapture(ctx context.Context, args []string, stderr io.Writer, injected session.CaptureAdapter) error {
	return runWithAdapters(ctx, args, stderr, injected, nil)
}

func runWithAdapters(ctx context.Context, args []string, stderr io.Writer, injected session.CaptureAdapter, injectedPrivileged session.PrivilegedAdapter) (err error) {
	flags := flag.NewFlagSet("mimoxd", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "private data directory (default: user config directory)")
	mihomoBin := flags.String("mihomo-bin", "mihomo", "stock mihomo executable")
	xrayBin := flags.String("xray-bin", "xray", "stock Xray executable used as needed")
	listen := flags.String("listen", "", "private endpoint (unix:/absolute/path or 127.0.0.1:0)")
	captureMode := flags.String("capture-mode", "auto", "system capture: auto, none or "+gatewayMode)
	privilegedPipe := flags.String("privileged-pipe", "", "Windows mimox-svc named pipe path override")
	disablePrivileged := flags.Bool("disable-privileged", false, "disable Windows mimox-svc privileged capture")
	remoteListen := flags.String("remote-listen", "", "optional HTTPS remote control listener ip:port (default off)")
	remoteAllowPublic := flags.Bool("remote-allow-public", false, "allow --remote-listen on a wildcard or public address")
	reconnect := flags.Bool("auto-reconnect", false, "start again the session left running before the daemon stopped (routers)")
	gateway := addGatewayFlags(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected daemon arguments")
	}
	if *dataDir == "" {
		*dataDir, err = localhost.DefaultDataDir()
		if err != nil {
			return err
		}
	}
	owner, err := localhost.Acquire(*dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	dir := owner.Dir()

	store, err := catalog.OpenStore(ctx, filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()

	settings, err := api.OpenSettings(dir)
	if err != nil {
		return err
	}
	// A restore a crash interrupted is finished before anything listens.
	if err := api.RecoverRestore(ctx, store, settings); err != nil {
		return err
	}

	// The remote listener opens before the capture adapter, so a gateway
	// keeps its actual port direct.
	tokens, err := remote.OpenTokens(filepath.Join(dir, "remote"))
	if err != nil {
		return err
	}
	var remoteStatus remote.Status
	var remoteListener net.Listener
	if *remoteListen != "" {
		address, err := remote.CheckListen(*remoteListen, *remoteAllowPublic)
		if err != nil {
			return err
		}
		cert, fingerprint, err := remote.LoadOrCreateCert(filepath.Join(dir, "remote"), address.Addr(), time.Now())
		if err != nil {
			return fmt.Errorf("remote certificate: %w", err)
		}
		listener, err := net.Listen("tcp", address.String())
		if err != nil {
			return fmt.Errorf("remote listen: %w", err)
		}
		defer listener.Close()
		remoteListener = tls.NewListener(listener, remote.TLSConfig(cert))
		remoteStatus = remote.Status{Enabled: true, Listen: listener.Addr().String(), CertSHA256: fingerprint}
		gateway.remotePort = listener.Addr().(*net.TCPAddr).Port
	} else if *remoteAllowPublic {
		return errors.New("--remote-allow-public needs --remote-listen")
	}

	engine, err := stockengine.New(dir, *mihomoBin, *xrayBin)
	if err != nil {
		return err
	}
	if err := seedGeo(engine.GeoDirectory()); err != nil {
		return fmt.Errorf("install bundled geodata: %w", err)
	}
	engine.SetGeoSeeder(seedGeo)
	captureAdapter := injected
	if captureAdapter == nil {
		captureAdapter, err = newCapture(*captureMode, dir, flags, gateway, engine)
		if err != nil {
			return err
		}
	}
	privilegedAdapter := injectedPrivileged
	if privilegedAdapter == nil && runtime.GOOS == "windows" && !*disablePrivileged && *captureMode == "auto" && injected == nil {
		engine.EnablePrivilegedUpstream(true)
		privilegedAdapter, err = winsvc.New(dir, *privilegedPipe)
		if err != nil {
			return err
		}
	} else if injectedPrivileged != nil && !*disablePrivileged {
		engine.EnablePrivilegedUpstream(true)
	}
	coordinator, err := session.OpenWithPrivileged(ctx, statefile.New(filepath.Join(dir, "session", "state.json")), engine, store.Epoch,
		func(ctx context.Context, id int64) (session.Candidate, error) {
			return settings.Plan(ctx, store, id)
		}, api.NewSelectionPersister(store), captureAdapter, privilegedAdapter)
	if err != nil {
		return err
	}
	defer func() {
		quit, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = errors.Join(err, coordinator.Shutdown(quit))
	}()

	listener, token, err := owner.Listen(*listen)
	if err != nil {
		return err
	}
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	product := api.New(store, coordinator, settings, token, engine)
	product.SetGeoSeeder(seedGeo)
	if reader, ok := privilegedAdapter.(api.PrivilegedConnectionsReader); ok {
		product.SetPrivilegedConnections(reader)
	}
	// A shutdown request ends the daemon exactly as SIGTERM does.
	ctx, requestShutdown := context.WithCancel(ctx)
	defer requestShutdown()
	product.AllowShutdown(requestShutdown)
	product.EnableRemoteAdmin(tokens, remoteStatus)
	fmt.Fprintln(stderr, "mimoxd listening on", listener.Addr())
	ticker := time.NewTicker(time.Minute)
	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		scheduler.New(store, product.Refresh, func(error) {
			fmt.Fprintln(stderr, "mimoxd: automatic subscription refresh did not complete")
		}).Run(requestCtx, ticker.C)
	}()
	defer func() {
		ticker.Stop()
		cancelRequests()
		<-schedulerDone
	}()
	// Inspect re-observes the capture and reloads a gateway table that a
	// firewall restart dropped, even when no client is polling: at once on
	// SIGHUP (OpenWrt hotplug) and every 30 seconds in gateway mode.
	hangup, stopHangup := hangups()
	defer stopHangup()
	var tick <-chan time.Time
	if *captureMode == gatewayMode && injected == nil {
		reconcile := time.NewTicker(30 * time.Second)
		defer reconcile.Stop()
		tick = reconcile.C
	}
	reconcileDone := make(chan struct{})
	go func() {
		defer close(reconcileDone)
		for {
			select {
			case <-requestCtx.Done():
				return
			case <-tick:
			case <-hangup:
			}
			_, _ = coordinator.Inspect(requestCtx) // faults are published in the snapshot
		}
	}()
	defer func() {
		cancelRequests()
		<-reconcileDone
	}()
	server := &http.Server{
		Handler:           product,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       45 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	servers := []*http.Server{server}
	listeners := []net.Listener{listener}
	if remoteListener != nil {
		servers = append(servers, &http.Server{
			Handler:           product.RemoteHandler(tokens, remote.NewLimiter()),
			BaseContext:       server.BaseContext,
			ReadHeaderTimeout: server.ReadHeaderTimeout,
			ReadTimeout:       server.ReadTimeout,
			IdleTimeout:       server.IdleTimeout,
			MaxHeaderBytes:    server.MaxHeaderBytes,
		})
		listeners = append(listeners, remoteListener)
		fmt.Fprintln(stderr, "mimoxd remote control on", remoteStatus.Listen, "certificate sha256", remoteStatus.CertSHA256)
	}
	serveDone := make(chan error, len(servers))
	for i, srv := range servers {
		go func() {
			err := srv.Serve(listeners[i])
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			serveDone <- err
		}()
	}
	if *reconnect {
		// After the endpoints serve, so a slow or failing start never
		// blocks the CLI, LuCI or remote control.
		reconnectDone := make(chan struct{})
		go func() {
			defer close(reconnectDone)
			if gateway.helper != "" && captureAdapter != nil {
				// At boot procd starts the root helper alongside mimoxd.
				waitForHelper(requestCtx, captureAdapter, 15*time.Second)
			}
			autoReconnect(requestCtx, coordinator, store, stderr)
		}()
		defer func() {
			cancelRequests()
			<-reconnectDone
		}()
	}
	select {
	case err = <-serveDone:
	case <-ctx.Done():
	}
	// Cancel blocked downloads and stop accepting new work before releasing
	// the coordinator and its engine processes.
	cancelRequests()
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, srv := range servers {
		if stopErr := srv.Shutdown(drain); stopErr != nil {
			err = errors.Join(err, stopErr, srv.Close())
		}
	}
	return err
}
