// Package daemon is what every MimoX daemon does the same way, whatever its
// platform's adapters are: it opens the data directory, runs the session
// over it, serves the API and keeps subscriptions fresh.
package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/scheduler"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// Home is a data directory this process holds the lock of.
type Home struct {
	*localhost.Owner
	Store    *catalog.Store
	Settings *api.Settings
}

// Open locks and opens dataDir. A restore a crash interrupted is finished
// first. desktop is a host whose TUN mimox-svc runs.
func Open(ctx context.Context, dataDir string, desktop bool) (_ *Home, err error) {
	owner, err := localhost.Acquire(dataDir)
	if err != nil {
		return nil, err
	}
	h := &Home{Owner: owner}
	defer func() {
		if err != nil {
			err = errors.Join(err, h.Close())
		}
	}()
	if h.Store, err = catalog.OpenStore(ctx, filepath.Join(owner.Dir(), "catalog.db"), owner.Dir()); err != nil {
		return nil, err
	}
	openSettings := api.OpenSettings
	if desktop {
		openSettings = api.OpenDesktopSettings
	}
	if h.Settings, err = openSettings(owner.Dir()); err != nil {
		return nil, err
	}
	if err = api.RecoverRestore(ctx, h.Store, h.Settings); err != nil {
		return nil, err
	}
	return h, nil
}

// Close closes the catalog and gives up the lock.
func (h *Home) Close() error {
	var err error
	if h.Store != nil {
		err = h.Store.Close()
	}
	return errors.Join(err, h.Owner.Close())
}

// OpenSession recovers the session the directory records. privileged may be
// nil.
func (h *Home) OpenSession(ctx context.Context, engine session.EngineAdapter, capture session.CaptureAdapter, privileged session.PrivilegedAdapter) (*session.Coordinator, error) {
	return session.Open(ctx, statefile.New(filepath.Join(h.Dir(), "session", "state.json")), engine, h.Store.Epoch,
		func(ctx context.Context, id int64) (session.Candidate, error) {
			return h.Settings.Plan(ctx, h.Store, id)
		},
		api.NewSelectionPersister(h.Store), capture, privileged,
		func(ctx context.Context, mode string) (session.PrivilegedIntent, error) {
			return h.Settings.PlanPrivileged(ctx, h.Store, mode)
		})
}

// CloseSession releases everything the session holds.
func CloseSession(c *session.Coordinator) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return c.Shutdown(ctx)
}

// RefreshSubscriptions refreshes those that are due until ctx ends.
func (h *Home) RefreshSubscriptions(ctx context.Context, product *api.Server, onError func(error)) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	scheduler.New(h.Store, product.Refresh, onError).Run(ctx, ticker.C)
}

// CountTraffic adds up what the sessions transfer by day until ctx ends.
func (h *Home) CountTraffic(ctx context.Context, product *api.Server, onError func(error)) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	product.CountTraffic(ctx, filepath.Join(h.Dir(), "traffic.json"), ticker.C, onError)
}

// NewServer serves handler; the end of ctx cancels its requests.
func NewServer(ctx context.Context, handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       45 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// StopServer waits for the running requests while ctx lasts.
func StopServer(ctx context.Context, server *http.Server) error {
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(err, server.Close())
	}
	return nil
}
