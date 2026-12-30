package openwrt

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

var observeSockets func(net.Conn) map[int][]string

// HelperServer is mimox-gateway: the only privileged process of the router
// gateway. It answers peers whose user is allowed, one request per
// connection, one request at a time, and keeps the receipt in StateDir.
type HelperServer struct {
	stateDir string
	runner   CommandRunner
	allowed  func(uid uint32) bool
	// peer reports the connecting process's user; SO_PEERCRED on Linux.
	peer func(net.Conn) (uint32, error)
	mu   sync.Mutex
	wg   sync.WaitGroup
}

// NewHelperServer serves root and allowUID only.
func NewHelperServer(stateDir string, runner CommandRunner, allowUID uint32) (*HelperServer, error) {
	if _, err := open(stateDir, runner); err != nil {
		return nil, err
	}
	return &HelperServer{stateDir: stateDir, runner: runner, peer: peerUID,
		allowed: func(uid uint32) bool { return uid == 0 || uid == allowUID }}, nil
}

// Serve answers connections until ctx ends or the listener fails, then
// waits for the requests in progress.
func (s *HelperServer) Serve(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	defer s.wg.Wait()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var temporary interface{ Temporary() bool }
			if errors.As(err, &temporary) && temporary.Temporary() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			s.handle(ctx, conn)
		}()
	}
}

// Release removes the table this helper's receipt proves is MimoX's.
func (s *HelperServer) Release(ctx context.Context) (session.ResourceFact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ReleaseOwned(ctx, s.stateDir, s.runner)
}

func (s *HelperServer) handle(ctx context.Context, conn net.Conn) {
	// An unknown or other user is dropped before a byte is read.
	uid, err := s.peer(conn)
	if err != nil || !s.allowed(uid) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperTimeout)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(helperTimeout))
	var req helperRequest
	if err := readMessage(conn, &req); err != nil {
		_ = writeMessage(conn, helperResponse{Version: HelperProtocol, Kind: "invalid", Error: err.Error()})
		return
	}
	if req.Sockets {
		if _, err := req.Spec.Normalize(); err != nil || req.Op != opObserve || req.Version != advancedProtocol || req.Spec.protocol() != advancedProtocol || req.Deployed || req.Requested || req.Action != "" || observeSockets == nil {
			return
		}
		_ = writeMessage(conn, helperResponse{Version: advancedProtocol, Sockets: observeSockets(conn)})
		return
	}
	_ = writeMessage(conn, s.answer(ctx, req))
}

func (s *HelperServer) answer(ctx context.Context, req helperRequest) helperResponse {
	invalid := func(message string) helperResponse {
		return helperResponse{Version: HelperProtocol, Kind: "invalid", Error: message}
	}
	if req.Version != req.Spec.protocol() {
		return invalid("unsupported gateway helper protocol version")
	}
	switch req.Op {
	case opCapabilities, opObserve, opApply, opRelease, opRepair:
	default:
		return invalid("unknown gateway helper operation")
	}
	// New normalizes the spec again: the helper trusts nothing it is sent.
	adapter, err := New(s.stateDir, req.Spec, s.runner)
	if err != nil {
		return invalid(err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var fact session.ResourceFact
	switch req.Op {
	case opCapabilities:
		return helperResponse{Version: req.Version, Supported: adapter.Capabilities().CaptureSupported}
	case opObserve:
		var deployment *session.Deployment
		if req.Deployed {
			deployment = &session.Deployment{}
		}
		fact, err = adapter.Observe(ctx, deployment, req.Requested)
	case opApply:
		fact, err = adapter.Apply(ctx, session.Deployment{})
	case opRelease:
		fact, err = adapter.Release(ctx)
	case opRepair:
		fact, err = adapter.Repair(ctx, req.Action)
	}
	resp := helperResponse{Version: req.Version, Fact: fact}
	if err != nil {
		resp.Error, resp.Kind = err.Error(), "failed"
		switch {
		case errors.Is(err, ErrConflict):
			resp.Kind = "conflict"
		case errors.Is(err, ErrUnsupported):
			resp.Kind = "unsupported"
		}
	}
	return resp
}
