// Command mimox-android builds libmimox_controlplane.so: the V3 control
// plane as a library in the Android app's :core process.
//
// This file is plain Go so that the assembly is tested on every host. The C
// ABI and JNI glue (main_android.go, jni_bridge.c) build only for android
// with cgo; elsewhere main reports that the command is a library.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/androidhost"
	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/scheduler"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// controlPlane is one running instance. Unlike mimoxd it is driven by the
// host's start and stop calls rather than by process signals.
type controlPlane struct {
	adapter *androidhost.Adapter
	coord   *session.Coordinator
	stop    func(context.Context) error
}

// startControlPlane serves the product API on the private socket of dataDir
// (unix:<dataDir>/mimoxd.sock on Android, with daemon.json beside it).
// epoch is the host gate's current grant epoch, the one starts are issued under.
func startControlPlane(dataDir string, bridge androidhost.HostBridge, epoch uint64) (_ *controlPlane, err error) {
	ctx := context.Background()
	var closers []func() error
	defer func() {
		if err != nil {
			for i := len(closers) - 1; i >= 0; i-- {
				err = errors.Join(err, closers[i]())
			}
		}
	}()
	owner, err := localhost.Acquire(dataDir)
	if err != nil {
		return nil, err
	}
	closers = append(closers, owner.Close)
	dir := owner.Dir()
	store, err := catalog.OpenStore(ctx, filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		return nil, err
	}
	closers = append(closers, store.Close)
	settings, err := api.OpenSettings(dir)
	if err != nil {
		return nil, err
	}
	// A restore a crash interrupted is finished before anything listens.
	if err := api.RecoverRestore(ctx, store, settings); err != nil {
		return nil, err
	}
	adapter, err := androidhost.New(dir, bridge)
	if err != nil {
		return nil, err
	}
	adapter.SetEpoch(epoch)
	coordinator, err := session.Open(ctx, statefile.New(filepath.Join(dir, "session", "state.json")), adapter, store.Epoch,
		func(ctx context.Context, id int64) (session.Candidate, error) { return settings.Plan(ctx, store, id) }, api.NewSelectionPersister(store),
		adapter.Capture())
	if err != nil {
		return nil, err
	}
	adapter.SetReconciler(coordinator.Reconcile)
	closers = append(closers, func() error {
		quit, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return coordinator.Shutdown(quit)
	})
	listener, token, err := owner.Listen("")
	if err != nil {
		return nil, err
	}

	requestCtx, cancelRequests := context.WithCancel(context.Background())
	product := api.New(store, coordinator, settings, token, adapter)
	server := &http.Server{
		Handler:           product,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       45 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	var tasks sync.WaitGroup
	tasks.Go(func() { _ = server.Serve(listener) }) // ends with Shutdown below
	ticker := time.NewTicker(time.Minute)
	tasks.Go(func() {
		scheduler.New(store, product.Refresh, func(error) {}).Run(requestCtx, ticker.C)
	})
	return &controlPlane{adapter: adapter, coord: coordinator, stop: func(ctx context.Context) error {
		// Stop serving and refreshing, then release the VPN through the
		// coordinator before closing the catalog and the data directory lock.
		cancelRequests()
		ticker.Stop()
		stopErr := server.Shutdown(ctx)
		if stopErr != nil {
			stopErr = errors.Join(stopErr, server.Close())
		}
		tasks.Wait()
		for i := len(closers) - 1; i >= 0; i-- {
			stopErr = errors.Join(stopErr, closers[i]())
		}
		return stopErr
	}}, nil
}

// The single instance the C ABI drives.
var (
	instanceMu sync.Mutex
	instance   *controlPlane
)

func startInstance(dataDir string, bridge androidhost.HostBridge, epoch uint64) error {
	instanceMu.Lock()
	defer instanceMu.Unlock()
	if instance != nil {
		return errors.New("the control plane is already running")
	}
	cp, err := startControlPlane(dataDir, bridge, epoch)
	if err != nil {
		return err
	}
	instance = cp
	return nil
}

func stopInstance() error {
	instanceMu.Lock()
	defer instanceMu.Unlock()
	if instance == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := instance.stop(ctx)
	instance = nil
	return err
}

// running returns the adapter and coordinator for system events, without holding
// the lock across the event: a revocation or stop must not wait for another call.
func running() (*androidhost.Adapter, *session.Coordinator, error) {
	instanceMu.Lock()
	defer instanceMu.Unlock()
	if instance == nil {
		return nil, nil, errors.New("the control plane is not running")
	}
	return instance.adapter, instance.coord, nil
}

// notifyRevoked and notifyVpnState carry the host gate's new epoch.
func notifyRevoked(epoch uint64) error {
	a, _, err := running()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return a.OnRevoked(ctx, epoch)
}

func notifyVpnState(state string, epoch uint64) error {
	a, _, err := running()
	if err != nil {
		return err
	}
	switch state {
	case androidhost.GrantGranted:
		return a.OnGranted(epoch)
	case androidhost.GrantRevoked:
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return a.OnRevoked(ctx, epoch)
	}
	return errors.New("unknown VPN state " + state)
}

// requestStop submits a standard "stop" command to the session coordinator so
// a Quick Settings tile tap settles the session cleanly to Idle (idempotent).
func requestStop() error {
	_, coord, err := running()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return requestStopCoordinator(ctx, coord)
}

func requestStopCoordinator(ctx context.Context, coord *session.Coordinator) error {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	const clientID = "android-host"
	requestID := "tile-stop-" + hex.EncodeToString(raw[:])

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	wait := func() error {
		select {
		case <-ticker.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var receipt session.Receipt
	for {
		snap, err := coord.Inspect(ctx)
		if err != nil {
			return err
		}
		if snap.Status == session.Idle && snap.Operation == nil {
			return nil
		}
		receipt, err = coord.Submit(ctx, session.Request{
			ClientID:           clientID,
			RequestID:          requestID,
			CatalogEpoch:       snap.CatalogEpoch,
			ExpectedGeneration: snap.Generation,
			Command:            "stop",
		})
		if err == nil {
			break
		}
		var proto *session.ProtocolError
		if !errors.As(err, &proto) || (proto.Code != "Busy" && proto.Code != "StaleGeneration" && proto.Code != "StaleEpoch") {
			return err
		}
		if err := wait(); err != nil {
			return err
		}
	}
	for receipt.Status == session.Accepted {
		if err := wait(); err != nil {
			return err
		}
		updated, err := coord.Result(ctx, clientID, requestID, receipt.CatalogEpoch)
		if err != nil {
			return err
		}
		receipt = updated
	}
	if receipt.Status != session.Succeeded {
		if receipt.Failure != nil {
			return fmt.Errorf("%s: %s", receipt.Failure.Code, receipt.Failure.Message)
		}
		if receipt.RecoveryFailure != nil {
			return fmt.Errorf("%s: %s", receipt.RecoveryFailure.Code, receipt.RecoveryFailure.Message)
		}
		return errors.New("session stop did not succeed")
	}
	return nil
}
