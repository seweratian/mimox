package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// xrayRetryAfter is how long a node that Xray could not reach either is
// left alone.
const xrayRetryAfter = 30 * time.Minute

// xrayTrial is one node as it was when tried: an edited node is tried anew.
type xrayTrial struct {
	node int64
	spec string
}

// mayTryXray reports whether MimoX may move n to Xray on its own: the
// engine is automatic, mihomo runs it now, and Xray can run it too.
func mayTryXray(n catalog.Node) bool {
	if n.Engine != "auto" || !slices.Equal(policy.UsableEngines(n, policy.EngineOptions{}), []string{"mihomo", "xray"}) {
		return false
	}
	xray, issue := policy.DecideEngine(n, policy.EngineOptions{})
	return xray == nil && issue == nil
}

// tryXray serves POST /v1/nodes/try-xray: a client found that a node does
// not answer through mihomo. The node is tested alone through Xray, beside
// whatever runs, and stays on Xray from the next start when that works. A
// node whose engine the user chose is never touched.
func (s *Server) tryXray(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileRequest
		NodeID ID `json:"nodeId"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ProfileID <= 0 || req.NodeID <= 0 {
		invalidEdit(w, "profileId and nodeId are required")
		return
	}
	probe, ok := s.runtime.(offlineProber)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "RuntimeUnsupported", "isolated tests are unavailable on this host")
		return
	}
	ctx, id := r.Context(), int64(req.NodeID)
	answer := func(delay int) {
		respond(w, http.StatusOK, struct {
			Switched bool `json:"switched"`
			DelayMS  int  `json:"delayMs"`
		}{delay > 0, delay})
	}
	n, err := s.store.Node(ctx, id)
	if err != nil {
		editError(w, err)
		return
	}
	trial := xrayTrial{id, nodeSpecKey(n.Node)}
	if at, tried := s.xrayTried.Load(trial); !mayTryXray(n.Node) || tried && time.Since(at.(time.Time)) < xrayRetryAfter {
		answer(0)
		return
	}
	prefs := s.settings.snapshot().managed
	defer s.probes.Add(-1)
	if s.probes.Add(1) > int32(prefs.DelayConcurrency) {
		fail(w, http.StatusTooManyRequests, "ProbeBusy", "delay concurrency limit reached")
		return
	}
	plan, _, ok := s.compileProfileWith(w, r, req.ProfileID, func(snap *catalog.Snapshot) {
		for i := range snap.Nodes {
			if snap.Nodes[i].ID == id {
				snap.Nodes[i].Engine = "auto:xray"
			}
		}
	})
	if !ok {
		return
	}
	// An override may have replaced the node's proxy: then it is not Xray's.
	if !slices.Contains(plan.XrayRunIDs, id) {
		answer(0)
		return
	}
	ms, err := probe.OfflineDelay(ctx, plan, plan.NameByNodeID[id], prefs.DelayTestURL, prefs.DelayTimeoutMS)
	if ctx.Err() != nil {
		transportError(w, ctx.Err())
		return
	}
	if err != nil || ms <= 0 {
		s.xrayTried.Store(trial, time.Now())
		answer(0)
		return
	}
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	now, err := s.store.Node(ctx, id)
	if err != nil {
		editError(w, err)
		return
	}
	if !mayTryXray(now.Node) || nodeSpecKey(now.Node) != trial.spec {
		answer(0) // edited meanwhile: the test says nothing about it
		return
	}
	engine := "auto:xray"
	if err := s.store.PatchNode(ctx, id, catalog.NodePatch{Engine: &engine}); err != nil {
		editError(w, err)
		return
	}
	answer(ms)
}
