package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// RuntimeReader is the narrow, private controller capability used by v1.
type RuntimeReader interface {
	ProxyGroups(context.Context, string) ([]session.ProxyGroup, error)
	ProviderMembers(context.Context) (map[string][]string, error)
	Delay(context.Context, string, string, string, time.Duration) (int, error)
}

// RuntimeInspector extends RuntimeReader with live connection management and
// throughput sampling across desktop, OpenWrt, and Android adapters.
type RuntimeInspector interface {
	RuntimeReader
	Connections(context.Context, string) (session.ConnectionsSnapshot, error)
	CloseConnection(context.Context, string, string) error
	CloseAllConnections(context.Context, string) error
	Traffic(context.Context, string) (session.TrafficSnapshot, error)
	Memory(context.Context, string) (session.MemorySnapshot, error)
}

// PrivilegedConnectionsReader returns per-application flows captured by a
// platform privileged helper (such as Windows mimox-svc) so the user's
// connections view shows real program paths even when the user core only sees
// the helper's loopback upstream socket.
type PrivilegedConnectionsReader interface {
	Connections(context.Context) ([]session.ConnectionInfo, error)
}

// SetPrivilegedConnections attaches an optional helper connection reader.
// Call before serving.
func (s *Server) SetPrivilegedConnections(reader PrivilegedConnectionsReader) {
	s.privConns = reader
}

type DelayRequest = wire.DelayRequest

func (s *Server) runtimeActive(w http.ResponseWriter, r *http.Request) (session.Snapshot, bool) {
	if !s.sessionAvailable(w) {
		return session.Snapshot{}, false
	}
	if s.runtime == nil {
		fail(w, http.StatusServiceUnavailable, "RuntimeUnsupported", "controller queries are unavailable")
		return session.Snapshot{}, false
	}
	snap, err := s.coordinator.Inspect(r.Context())
	if err != nil {
		transportError(w, err)
		return session.Snapshot{}, false
	}
	if !runtimeLive(snap) {
		respond(w, http.StatusConflict, struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		}{"SessionInactive", "an active session is required", snap.Status})
		return session.Snapshot{}, false
	}
	return snap, true
}

// runtimeLive reports whether snap has a settled deployment whose core runs.
func runtimeLive(snap session.Snapshot) bool {
	return snap.Active != nil && snap.Operation == nil &&
		(snap.Status == session.Active || snap.Status == session.Degraded && snap.Resources.Core.Observed == session.ResourceOn)
}

func (s *Server) runtimeResult(w http.ResponseWriter, old session.Snapshot, err error) bool {
	if !s.coordinator.HasActiveDeployment(old.Active.ID, old.Generation) || errors.Is(err, session.ErrDeploymentChanged) {
		fail(w, http.StatusConflict, "RuntimeChanged", "deployment changed during the query")
		return false
	}
	switch {
	case err == nil:
		return true
	case errors.Is(err, session.ErrProxyNotFound):
		fail(w, http.StatusNotFound, "ProxyNotFound", "named proxy is not present")
	case errors.Is(err, session.ErrConnectionNotFound):
		fail(w, http.StatusNotFound, "ConnectionNotFound", "connection is not present")
	case errors.Is(err, session.ErrProviderNotFound):
		fail(w, http.StatusNotFound, "ProviderNotFound", "provider is not present")
	case errors.Is(err, catalog.ErrProviderNode):
		fail(w, http.StatusUnprocessableEntity, "ProviderNodeRefused", err.Error())
	case errors.Is(err, session.ErrUpdateInFlight):
		fail(w, http.StatusConflict, "ProviderUpdateRunning", "the provider update is still running")
	case errors.Is(err, context.DeadlineExceeded):
		fail(w, http.StatusGatewayTimeout, "ProbeTimeout", "runtime probe timed out")
	case errors.Is(err, context.Canceled):
		transportError(w, err)
	default:
		// Native error text can contain upstream targets and local endpoints.
		fail(w, http.StatusBadGateway, "RuntimeQueryFailed", "could not complete the runtime query")
	}
	return false
}

func (s *Server) proxies(w http.ResponseWriter, r *http.Request) {
	active, ok := s.runtimeActive(w, r)
	if !ok {
		return
	}
	groups, err := s.runtime.ProxyGroups(r.Context(), active.Active.ID)
	var loaded map[string][]string
	if err == nil {
		loaded, err = s.runtime.ProviderMembers(r.Context())
	}
	if !s.runtimeResult(w, active, err) {
		return
	}
	if groups == nil {
		groups = []session.ProxyGroup{}
	}
	primary, err := s.livePrimary(r.Context(), active.Active, groups)
	if err != nil {
		transportError(w, err)
		return
	}
	providers := map[string]string{}
	for provider, members := range loaded {
		for _, member := range members {
			if other, ok := providers[member]; !ok || provider < other {
				providers[member] = provider
			}
		}
	}
	respond(w, http.StatusOK, struct {
		DeploymentID string               `json:"deploymentId"`
		Primary      string               `json:"primary"`
		Groups       []session.ProxyGroup `json:"groups"`
		// Providers names the proxy provider of each node that came from one.
		Providers map[string]string `json:"providers"`
	}{active.Active.ID, primary, groups, providers})
}

// livePrimary is the group the home page controls: GLOBAL in global mode,
// else the one bound to the profile now, else the automatic one of the plan.
// Only a running Selector counts; a lost group is not replaced.
func (s *Server) livePrimary(ctx context.Context, active *session.DeploymentView, groups []session.ProxyGroup) (string, error) {
	name := active.AutoGroup
	if s.settings.snapshot().managed.Mode == "global" {
		name = "GLOBAL"
	} else if active.HonorsBinding {
		bound, err := s.store.PrimaryGroup(ctx, int64(active.ProfileID))
		if err != nil {
			return "", err
		}
		if bound != nil {
			name = *bound
		}
	}
	if slices.ContainsFunc(groups, func(g session.ProxyGroup) bool { return g.Name == name && g.Type == "Selector" }) {
		return name, nil
	}
	return "", nil
}

func validProbeURL(raw string) bool {
	target, err := url.ParseRequestURI(raw)
	return len(raw) <= 4096 && err == nil && target.Hostname() != "" && (target.Scheme == "http" || target.Scheme == "https") && target.User == nil && !strings.Contains(raw, "#")
}

type offlineProber interface {
	OfflineDelay(context.Context, compiler.Result, string, string, int) (int, error)
}

func (s *Server) delay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DelayRequest
		ProfileID *ID `json:"profileId,omitempty"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	prefs := s.settings.snapshot().managed
	if req.URL == "" {
		req.URL = prefs.DelayTestURL
	}
	if req.TimeoutMS == 0 {
		req.TimeoutMS = prefs.DelayTimeoutMS
	}

	if len(req.Name) > 1024 || strings.TrimSpace(req.Name) == "" || strings.ContainsFunc(req.Name, unicode.IsControl) ||
		req.Name == "." || req.Name == ".." || !validProbeURL(req.URL) ||
		req.TimeoutMS < 1 || req.TimeoutMS > 15000 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "provide a proxy name, an HTTP(S) URL without credentials and timeoutMs from 1 to 15000")
		return
	}
	defer s.probes.Add(-1)
	if s.probes.Add(1) > int32(prefs.DelayConcurrency) {
		fail(w, 429, "ProbeBusy", "delay concurrency limit reached")
		return
	}
	if req.ProfileID != nil {
		probe, ok := s.runtime.(offlineProber)
		if role := callerRole(r.Context()); role != "" && role != remote.Admin {
			fail(w, 403, "Forbidden", "offline tests require profile preview access")
			return
		}
		if !ok || *req.ProfileID <= 0 {
			fail(w, 400, "InvalidRequest", "offline tests require a supported profile")
			return
		}
		if !s.sessionAvailable(w) {
			return
		}
		snap, err := s.coordinator.Inspect(r.Context())
		if err != nil {
			transportError(w, err)
			return
		}
		if snap.Status != session.Idle {
			fail(w, 409, "RuntimeChanged", "session is not idle")
			return
		}
		result, _, ok := s.compileProfile(w, r, *req.ProfileID)
		if !ok {
			return
		}
		ms, err := probe.OfflineDelay(r.Context(), result, req.Name, req.URL, req.TimeoutMS)
		if err != nil {
			fail(w, 502, "ProbeFailed", "offline probe unavailable")
			return
		}
		respond(w, 200, map[string]any{"name": req.Name, "delayMs": ms})
		return
	}
	active, ok := s.runtimeActive(w, r)
	if !ok {
		return
	}
	ms, err := s.runtime.Delay(r.Context(), active.Active.ID, req.Name, req.URL, time.Duration(req.TimeoutMS)*time.Millisecond)
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, struct {
		DeploymentID string `json:"deploymentId"`
		Name         string `json:"name"`
		DelayMS      int    `json:"delayMs"`
	}{active.Active.ID, req.Name, ms})
}

func (s *Server) runtimeInspector(w http.ResponseWriter, r *http.Request) (session.Snapshot, RuntimeInspector, bool) {
	active, ok := s.runtimeActive(w, r)
	if !ok {
		return session.Snapshot{}, nil, false
	}
	inspector, ok := s.runtime.(RuntimeInspector)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "RuntimeUnsupported", "connection and traffic queries are unavailable")
		return session.Snapshot{}, nil, false
	}
	return active, inspector, true
}

func validConnectionID(id string) bool {
	if len(id) == 0 || len(id) > 256 || strings.TrimSpace(id) != id {
		return false
	}
	if id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, "/\\") && !strings.ContainsFunc(id, unicode.IsControl)
}

func (s *Server) connections(w http.ResponseWriter, r *http.Request) {
	active, inspector, ok := s.runtimeInspector(w, r)
	if !ok {
		return
	}
	snap, err := inspector.Connections(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	snap.DeploymentID = active.Active.ID
	if snap.Connections == nil {
		snap.Connections = []session.ConnectionInfo{}
	}
	if s.privConns != nil && active.Resources.Privileged != nil && active.Resources.Privileged.Observed == session.ResourceOn {
		svcCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		svcConns, svcErr := s.privConns.Connections(svcCtx)
		cancel()
		if svcErr == nil && len(svcConns) > 0 {
			snap.Connections = mergePrivilegedConnections(snap.Connections, svcConns)
		}
	}
	respond(w, http.StatusOK, snap)
}

func (s *Server) closeConnections(w http.ResponseWriter, r *http.Request) {
	active, inspector, ok := s.runtimeInspector(w, r)
	if !ok {
		return
	}
	err := inspector.CloseAllConnections(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

func (s *Server) closeConnectionByID(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(lastSegment(r))
	if err != nil || !validConnectionID(id) {
		fail(w, http.StatusBadRequest, "InvalidRequest", "invalid connection ID")
		return
	}
	active, inspector, ok := s.runtimeInspector(w, r)
	if !ok {
		return
	}
	err = inspector.CloseConnection(r.Context(), active.Active.ID, id)
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	active, inspector, ok := s.runtimeInspector(w, r)
	if !ok {
		return
	}
	snap, err := inspector.Traffic(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	snap.DeploymentID = active.Active.ID
	respond(w, http.StatusOK, snap)
}

func (s *Server) memory(w http.ResponseWriter, r *http.Request) {
	active, inspector, ok := s.runtimeInspector(w, r)
	if !ok {
		return
	}
	snap, err := inspector.Memory(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, snap)
}

func connMatchKey(c session.ConnectionInfo) string {
	target := strings.ToLower(strings.TrimSpace(c.Host))
	if target == "" {
		target = strings.ToLower(strings.TrimSpace(c.DestinationIP))
	}
	return strings.ToLower(c.Network) + "|" + target + "|" + c.DestinationPort
}

func isHelperProcess(path string) bool {
	base := strings.ToLower(path)
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	return base == "" || strings.TrimSuffix(base, ".exe") == "mimox-svc"
}

// mergePrivilegedConnections annotates user-core flows whose process path was
// masked by mimox-svc with the real application path reported by mimox-svc,
// and appends direct/rejected flows handled directly inside mimox-svc.
func mergePrivilegedConnections(coreConns, svcConns []session.ConnectionInfo) []session.ConnectionInfo {
	byKey := make(map[string][]int, len(svcConns))
	for i, sc := range svcConns {
		if sc.ProcessPath == "" {
			continue
		}
		k := connMatchKey(sc)
		byKey[k] = append(byKey[k], i)
	}
	used := make([]bool, len(svcConns))
	out := make([]session.ConnectionInfo, len(coreConns), len(coreConns)+len(svcConns))
	copy(out, coreConns)
	for i := range out {
		if !isHelperProcess(out[i].ProcessPath) {
			continue
		}
		k := connMatchKey(out[i])
		if list := byKey[k]; len(list) > 0 {
			idx := list[0]
			byKey[k] = list[1:]
			used[idx] = true
			out[i].ProcessPath = svcConns[idx].ProcessPath
			out[i].ProcessProxy = svcConns[idx].ProcessProxy
			if out[i].Rule == "" { // a forced policy group: the process rule chose it
				out[i].Rule, out[i].RulePayload = svcConns[idx].Rule, svcConns[idx].RulePayload
			}
		}
	}
	for i, sc := range svcConns {
		if used[i] {
			continue
		}
		// Only append non-proxied helper flows (DIRECT / REJECT) so active
		// core flows are not duplicated.
		if len(sc.Chains) > 0 && strings.EqualFold(sc.Chains[0], "core") {
			continue
		}
		out = append(out, sc)
	}
	return out
}
