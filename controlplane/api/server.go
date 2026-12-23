// Package api exposes the versioned local MimoX product interface.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/apps"
	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	// Version identifies the currently supported product protocol.
	Version         = "v1"
	maxJSON         = 1 << 20
	MaxSourceBytes  = wire.MaxSourceBytes
	MaxArchiveBytes = wire.MaxArchiveBytes
)

// The request and error types live in wire so thin clients avoid this package.
type (
	ID    = wire.ID
	Error = wire.Error
)

// Server serves the local API on a listener owned by the daemon.
type Server struct {
	store             *catalog.Store
	coordinator       *session.Coordinator
	settings          *Settings
	token             [32]byte
	requireToken      bool
	gate              chan struct{}
	dnsQueries        atomic.Int32 // running DNS queries
	routes            map[string]route
	runtime           RuntimeReader
	privConns         PrivilegedConnectionsReader
	probes            atomic.Int32
	xrayTried         sync.Map // xrayTrial -> time.Time
	logs              logBuffer
	transferBusy      atomic.Bool
	transferTransport http.RoundTripper
	geoBusy           atomic.Bool
	geo               geoCache
	geoSeeder         func(string) error
	nodeLocs          nodeLocationCache
	dnsBusy           atomic.Int32
	geoFetch          func(context.Context, string, int64) ([]byte, error)
	scanPrograms      func(context.Context, apps.ScanOptions) (apps.Result, error)
	// onGateWait, set only by tests, runs when acquire finds the gate
	// taken, just before it waits for it.
	onGateWait func()
	// recovery, once set, says why this process serves only hello and
	// shutdown: a restore left work only RecoverRestore, at the next
	// start, can finish (see quarantine).
	recovery atomic.Pointer[string]
}

// New builds a local v1 server. A non-empty token is mandatory on every
// request when supplied. An empty token is intended for a private Unix socket.
func New(store *catalog.Store, coordinator *session.Coordinator, settings *Settings, token string, runtime ...RuntimeReader) *Server {
	s := &Server{scanPrograms: apps.Scan, store: store, coordinator: coordinator, settings: settings, token: sha256.Sum256([]byte(token)),
		requireToken: token != "", gate: make(chan struct{}, 1)}
	if len(runtime) > 0 {
		s.runtime = runtime[0]
	}
	s.routes = s.routeTable()
	if coordinator != nil {
		coordinator.SetOnDeploy(s.persistLastProfile)
	}
	return s
}

// ServeHTTP enforces a local credential and dispatches the versioned request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if s.requireToken {
		value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token := sha256.Sum256([]byte(value))
		if !ok || subtle.ConstantTimeCompare(token[:], s.token[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, http.StatusUnauthorized, "Unauthorized", "local authentication required")
			return
		}
	}
	s.dispatch(w, r)
}

// dispatch serves an authenticated request.
func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	if reason := s.recovery.Load(); reason != nil && r.URL.Path != "/v1/hello" && r.URL.Path != shutdownPath {
		recoveryRequired(w, *reason)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if value := r.Header.Get(wire.CatalogEpochHeader); value != "" {
		epoch, err := strconv.ParseInt(value, 10, 64)
		if err != nil || epoch < 0 {
			fail(w, http.StatusBadRequest, "InvalidRequest", wire.CatalogEpochHeader+" must be a nonnegative decimal")
			return
		}
		ctx = context.WithValue(ctx, catalogEpochKey{}, epoch)
	}
	r = r.WithContext(ctx)
	route, ok := s.find(r)
	if !ok {
		if methods := s.methodsOf(r); len(methods) > 0 {
			w.Header().Set("Allow", strings.Join(methods, ", "))
			fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "HTTP method is not supported by this route")
			return
		}
		fail(w, http.StatusNotFound, "NotFound", "unknown API route or version")
		return
	}
	if (r.Method == http.MethodPost || r.Method == http.MethodPut) && r.Header.Get("Content-Type") != "" {
		mimeType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mimeType != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "InvalidRequest", "request must be JSON")
			return
		}
	}
	route.serve(w, r)
}

// catalogEpochKey holds what a request stated in wire.CatalogEpochHeader.
type catalogEpochKey struct{}

// errStaleCatalog is both what the store and what the API call it.
var errStaleCatalog = errors.Join(catalog.ErrStaleEpoch,
	&session.ProtocolError{Code: "StaleEpoch", Message: "the profiles were replaced by a restore; reload them first"})

func (s *Server) checkCatalogEpoch(ctx context.Context) error {
	expected, ok := ctx.Value(catalogEpochKey{}).(int64)
	if !ok {
		return nil
	}
	epoch, err := s.store.Epoch(ctx)
	if err == nil && epoch != expected {
		return errStaleCatalog
	}
	return err
}

// acquire takes the gate. A request that waited for it while a restore
// quarantined the server, or replaced the catalog the request is about, is
// refused once it gets it.
func (s *Server) acquire(ctx context.Context) error {
	if err := s.takeGate(ctx); err != nil {
		return err
	}
	if reason := s.recovery.Load(); reason != nil {
		s.release()
		return &recoveryError{*reason}
	}
	if err := s.checkCatalogEpoch(ctx); err != nil {
		s.release()
		return err
	}
	return nil
}

func (s *Server) takeGate(ctx context.Context) error {
	if s.onGateWait != nil {
		select {
		case s.gate <- struct{}{}:
			return nil
		default:
			s.onGateWait()
		}
	}
	select {
	case s.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Server) release() { <-s.gate }

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	var capabilities session.Capabilities
	if s.coordinator != nil {
		capabilities = s.coordinator.CapabilitiesWithContext(r.Context())
	}
	role := callerRole(r.Context())
	respond(w, http.StatusOK, struct {
		Version         string               `json:"version"`
		Operations      []string             `json:"operations"`
		MaxSourceBytes  int                  `json:"maxSourceBytes"`
		MaxArchiveBytes int                  `json:"maxArchiveBytes"`
		Capabilities    session.Capabilities `json:"capabilities"`
		Remote          bool                 `json:"remote,omitempty"`
		Role            remote.Role          `json:"role,omitempty"`
		// RecoveryRequired names why every other operation is refused
		// until the daemon restarts.
		RecoveryRequired string `json:"recoveryRequired,omitempty"`
	}{Version, s.operations(capabilities, role), MaxSourceBytes, MaxArchiveBytes, capabilities, role != "", role, s.recoveryReason()})
}

const shutdownPath = "/v1/daemon/shutdown"

// AllowShutdown serves POST /v1/daemon/shutdown for a daemon that owns its
// process: the request is acknowledged with 202, then stop runs and the
// daemon releases everything as it does on SIGTERM. Windows has no SIGTERM
// for a console-less child, so this is how the desktop app asks it to exit.
// Call before serving.
func (s *Server) AllowShutdown(stop func()) {
	s.routes["POST "+shutdownPath] = route{shutdownOperation, "", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusAccepted, wire.ShutdownResponse{Accepted: true})
		stop()
	}}
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any, max int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		var size *http.MaxBytesError
		if errors.As(err, &size) {
			fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "request exceeds size limit")
		} else {
			fail(w, http.StatusBadRequest, "InvalidRequest", "invalid JSON request")
		}
		return false
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		var size *http.MaxBytesError
		if errors.As(err, &size) {
			fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "request exceeds size limit")
		} else {
			fail(w, http.StatusBadRequest, "InvalidRequest", "request must contain one JSON object")
		}
		return false
	}
	return true
}

func respond(w http.ResponseWriter, status int, v any) {
	bytes, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		bytes = []byte(`{"code":"Internal","message":"could not encode response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A redirected or disconnected client can retrieve durable session results.
	_, _ = w.Write(append(bytes, '\n'))
}

func fail(w http.ResponseWriter, status int, code, message string) {
	respond(w, status, Error{Code: code, Message: message})
}

func transportError(w http.ResponseWriter, err error) {
	var recovery *recoveryError
	if errors.As(err, &recovery) {
		recoveryRequired(w, recovery.reason)
		return
	}
	var protocol *session.ProtocolError
	if errors.As(err, &protocol) {
		status := http.StatusConflict
		switch protocol.Code {
		case "NotFound":
			status = http.StatusNotFound
		case "InvalidRequest":
			status = http.StatusBadRequest
		case "Draining":
			status = http.StatusServiceUnavailable
		}
		fail(w, status, protocol.Code, protocol.Message)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		fail(w, http.StatusRequestTimeout, "RequestTimeout", "request ended before the result was available")
		return
	}
	fail(w, http.StatusInternalServerError, "Internal", "operation did not complete")
}
