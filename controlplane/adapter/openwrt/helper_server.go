package openwrt

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/seweratian/mimox/controlplane/adapter/openwrt/flow"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

var nativeListeners func(net.Conn) (map[uint32]int, func())
var observeSockets func(net.Conn) map[int][]string

// HelperServer is mimox-gateway: the only privileged process of the router
// gateway. It answers peers whose user is allowed, one request per
// connection, one request at a time, and keeps the receipt in StateDir.
type HelperServer struct {
	table            tableSnapshot
	policyWatch      policyWatch
	link             flow.Link
	flowID, flowSpec string
	pinMask          [128]bool
	indices          []int
	stateDir         string
	runner           CommandRunner
	allowed          func(uid uint32) bool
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
	defer func() { s.mu.Lock(); defer s.mu.Unlock(); s.policyWatch.reset(); s.table.invalidate() }()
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
	s.clearFlow()
	s.policyWatch.reset()
	s.table.invalidate()
	s.table = tableSnapshot{}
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
		if _, err := req.Spec.Normalize(); err != nil || req.Op != opObserve || req.Schedule != nil || req.Deployment != "" || req.Version != req.Spec.protocol() || req.Version < advancedProtocol || req.Deployed || req.Requested || req.Action != "" || observeSockets == nil {
			return
		}
		_ = writeMessage(conn, helperResponse{Version: req.Version, Sockets: observeSockets(conn)})
		return
	}
	_ = writeMessage(conn, s.answer(ctx, req, conn))
}

func (s *HelperServer) clearFlow() {
	if s.link != nil {
		s.link.Close()
		s.link = nil
	}
	s.indices = nil
	s.flowID = ""
	s.flowSpec = ""
}

func (s *HelperServer) answer(ctx context.Context, req helperRequest, peer ...net.Conn) helperResponse {
	invalid := func(message string) helperResponse {
		return helperResponse{Version: req.Spec.protocol(), Kind: "invalid", Error: message}
	}
	if req.Version != req.Spec.protocol() {
		return invalid("unsupported gateway helper protocol version")
	}
	if req.Deployment != "" {
		if _, err := hex.DecodeString(req.Deployment); !req.Spec.Flow || len(req.Deployment) != 32 || err != nil {
			return invalid("invalid deployment")
		}
	}
	if req.Schedule != nil && (!req.Spec.Flow || req.Op != opApply || req.Deployment == "" || !req.Schedule.Valid() || req.Action != "" || req.Deployed || req.Requested || req.Sockets) {
		return invalid("invalid flow lease")
	}
	switch req.Op {
	case opCapabilities, opObserve, opApply, opRelease, opRepair:
	default:
		return invalid("unknown gateway helper operation")
	}
	// Always normalize untrusted input. Render only when loading rules.
	adapter, err := prepare(s.stateDir, req.Spec, s.runner, req.Schedule == nil && req.Op != opCapabilities && req.Op != opObserve)
	if err != nil {
		return invalid(err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The coordinator also asks for capabilities after each observation.
	// This neither reads nor mutates the table. Keep the generation guard
	// intact for publication. Mutating commands still get a fresh read.
	if req.Schedule != nil || req.Op == opObserve {
		adapter.snapshot = &s.table
		if req.Op == opObserve {
			adapter.policyWatch = &s.policyWatch
		}
	} else if req.Op != opCapabilities {
		s.policyWatch.reset()
		s.table.invalidate()
		s.table = tableSnapshot{}
	}
	if req.Schedule != nil {
		if req.Deployment != s.flowID || adapter.comment != s.flowSpec {
			return invalid("stale flow lease")
		}
		fact, err := adapter.Observe(ctx, nil, false)
		if err != nil || fact.Owner != session.OwnerMimoX || fact.Observed != session.ResourceOn {
			s.clearFlow()
			return invalid("gateway ownership lost")
		}
		indices, e := s.interfaces(ctx, req.Spec.Interfaces)
		if e != nil || !slices.Equal(indices, s.indices) {
			if s.link != nil {
				s.link.Close()
				s.link = nil
			}
			s.indices = nil
		}
		if e != nil {
			return helperResponse{Version: req.Version, Kind: "unsupported", Error: "logical interface not ready"}
		}
		if s.link == nil {
			sp := req.Spec
			var listeners map[uint32]int
			if sp.Native && nativeListeners != nil && len(peer) == 1 {
				sockets, closeAll := nativeListeners(peer[0])
				defer closeAll()
				listeners = sockets
			}
			s.link, err = flow.BindScope(indices, sp.Processes, flow.Scope{
				Listeners: listeners, Pins: pinAddresses(sp), Native: sp.Native, LAN: sp.LanSubnets, Bypass: sp.BypassClients,
				Exclude:   slices.Concat(bypassV4, bypassV6, sp.ExcludeSubnets),
				BypassMAC: sp.BypassMAC, OnlyMAC: sp.OnlyMAC, BypassTCP: sp.BypassTCP, OnlyTCP: sp.OnlyTCP, BypassUDP: sp.BypassUDP, OnlyUDP: sp.OnlyUDP})
			if err == nil {
				s.indices = indices
			}
		}
		if err == nil {
			schedule := *req.Schedule
			// Unprivileged publications cannot authorize denied or ambiguous pins.
			for i, ok := range s.pinMask {
				if !ok {
					schedule.Pins[i] = 0
				}
			}
			err = s.link.Update(schedule)
		}
		if err != nil {
			if s.link != nil {
				s.link.Close()
				s.link = nil
			}
			return helperResponse{Version: req.Version, Kind: "unsupported", Error: err.Error()}
		}
		mode := ""
		if req.Version >= 4 {
			mode = "tcx"
		}
		if s.link.Native() {
			mode = "native"
		}
		return helperResponse{Version: req.Version, Fact: fact, Forward: mode}
	}
	if req.Op == opRelease || req.Op == opRepair || req.Op == opApply {
		s.clearFlow()
	}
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
	if req.Spec.Flow && (req.Op == opApply || req.Op == opObserve) {
		if err == nil && fact.Observed == session.ResourceOn && fact.Owner == session.OwnerMimoX && req.Deployment != "" && (req.Op == opApply || req.Requested) {
			if s.flowID != req.Deployment || s.flowSpec != adapter.comment {
				s.clearFlow()
				s.pinMask = permittedPins(req.Spec)
			}
			s.flowID = req.Deployment
			s.flowSpec = adapter.comment
		} else {
			s.clearFlow()
		}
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

// Resolve names afresh at every lease. The caller cannot choose a device
// index or a command. Bind the whole requested set or release it.
func (s *HelperServer) interfaces(ctx context.Context, names []string) ([]int, error) {
	if len(names) == 0 {
		names = []string{"lan"}
	}

	var dump struct {
		Interface []struct {
			Interface, Device string
			L3                string `json:"l3_device"`
			Up                bool
		}
	}
	if slices.ContainsFunc(names, func(n string) bool { return !strings.HasPrefix(n, "@") }) {
		data, err := s.runner.Run(ctx, "ubus", []string{"call", "network.interface", "dump"}, nil)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &dump); err != nil {
			return nil, err
		}
	}
	var ids []int
	for _, name := range names {
		dev, raw := strings.CutPrefix(name, "@")
		if !raw {
			dev = ""
			for _, n := range dump.Interface {
				if n.Interface == name && n.Up {
					dev = n.L3
					if dev == "" {
						dev = n.Device
					}
					break
				}
			}
		}
		d, e := net.InterfaceByName(dev)
		if e != nil || d.Flags&net.FlagLoopback != 0 || d.Flags&net.FlagUp == 0 || d.Name == "mx-tun" {
			return nil, errors.New("interface not ready")
		}
		if !slices.Contains(ids, d.Index) {
			ids = append(ids, d.Index)
		}
	}
	return ids, nil
}
