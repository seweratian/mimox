package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

// xrayOf is the converter imports and edits use for a native spec.
func xrayOf(spec catalog.Config) catalog.Config {
	out, _ := policy.XrayFor(spec)
	return out
}

func readNodeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	var req struct {
		NodeID ID `json:"nodeId"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return 0, false
	}
	if req.NodeID <= 0 {
		invalidEdit(w, "nodeId must be a positive decimal string")
		return 0, false
	}
	return int64(req.NodeID), true
}

// decodeSpec reads a JSON object into a config with stored number types.
func decodeSpec(raw json.RawMessage) (catalog.Config, error) {
	var cfg catalog.Config
	if err := decodeProductJSON(raw, &cfg); err != nil {
		return nil, err
	}
	return cfg, catalog.NormalizeNumbers(cfg)
}

type nodeEditorView struct {
	IPFamily       string         `json:"ipFamily,omitempty"`
	ID             ID             `json:"id"`
	OwnerProfileID ID             `json:"ownerProfileId"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	Source         string         `json:"source"`
	Engine         string         `json:"engine"`
	Remark         *string        `json:"remark"`
	Favorite       bool           `json:"favorite"`
	Hidden         bool           `json:"hidden"`
	Stale          bool           `json:"stale"`
	NeedsReview    bool           `json:"needsReview"`
	InLibrary      bool           `json:"inLibrary"`
	MihomoSpec     catalog.Config `json:"mihomoSpec"`
	XrayOutbound   catalog.Config `json:"xrayOutbound"`
	UserPatch      catalog.Config `json:"userPatch"`
	UsableEngines  []string       `json:"usableEngines"`
}

// nodeDetail serves POST /v1/nodes/detail: the stored node with its
// secrets, for the node editor.
func (s *Server) nodeDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := readNodeID(w, r)
	if !ok {
		return
	}
	n, err := s.store.Node(r.Context(), id)
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, nodeEditorView{
		IPFamily: ipFamily(nodeHost(n.Node)),
		ID:       ID(n.ID), OwnerProfileID: ID(n.OwnerProfile), Name: n.UpstreamName, Type: n.Type, Source: n.Source,
		Engine: n.Engine, Remark: n.Remark, Favorite: n.Favorite, Hidden: n.Hidden, Stale: n.Stale,
		NeedsReview: n.NeedsReview, InLibrary: n.InLibrary, MihomoSpec: n.MihomoSpec, XrayOutbound: n.XrayOutbound,
		UserPatch: n.UserPatch, UsableEngines: policy.UsableEngines(n.Node),
	})
}

// createOwnNode serves POST /v1/library/node: a node the user filled in,
// checked against the protocol matrix and stored only when an engine can
// run it. A chain DNS setting in the spec is checked and stored as the
// node's user patch, taken out before anything decides the engine.
func (s *Server) createOwnNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MihomoSpec   json.RawMessage `json:"mihomoSpec"`
		XrayOutbound json.RawMessage `json:"xrayOutbound"`
		Engine       *string         `json:"engine"`
		Pick         bool            `json:"pick"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	spec, err := decodeSpec(req.MihomoSpec)
	if err != nil || spec == nil {
		invalidEdit(w, "mihomoSpec must be a JSON object")
		return
	}
	spec, patch, err := catalog.SplitChainDNS(spec)
	if err != nil {
		invalidEdit(w, err.Error())
		return
	}
	if err := catalog.CheckNodeSpec(spec); err != nil {
		invalidEdit(w, err.Error())
		return
	}
	xray, _ := policy.XrayFor(spec)
	if len(req.XrayOutbound) > 0 && string(req.XrayOutbound) != "null" {
		given, err := decodeSpec(req.XrayOutbound)
		if err != nil || given == nil {
			invalidEdit(w, "xrayOutbound must be a JSON object or null")
			return
		}
		delete(given, "tag")
		if err := policy.CheckXrayOutbound(spec, given); err != nil {
			invalidEdit(w, err.Error())
			return
		}
		xray = given
	}
	engine := "auto"
	if req.Engine != nil {
		engine = *req.Engine
	}
	switch engine {
	case "auto", "auto:xray", "mihomo", "xray":
	default:
		invalidEdit(w, "unknown engine choice")
		return
	}
	xray, engine, err = policy.ResyncNode(policy.NodeEdit{MihomoSpec: spec, StoredXray: xray, Engine: engine, EngineSet: req.Engine != nil})
	if err != nil {
		invalidEdit(w, err.Error())
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	lib, id, err := s.store.AddOwnNode(r.Context(), catalog.NativeNode(spec, xray), patch, engine, req.Pick)
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusCreated, struct {
		libraryView
		NodeID ID     `json:"nodeId"`
		Engine string `json:"engine"`
	}{libraryView{ID(lib)}, ID(id), engine})
}

func (s *Server) archiveNode(w http.ResponseWriter, r *http.Request) {
	id, ok := readNodeID(w, r)
	if !ok {
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	editResult(w, s.store.ArchiveNode(r.Context(), id))
}

func (s *Server) deleteNode(w http.ResponseWriter, r *http.Request) {
	id, ok := readNodeID(w, r)
	if !ok {
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	n, err := s.store.Node(r.Context(), id)
	if err != nil {
		editError(w, err)
		return
	}
	if n.Source != "user" && !n.Stale {
		fail(w, http.StatusConflict, "NotOwnNode", catalog.ErrNotOwnNode.Error())
		return
	}
	inUse, err := s.sessionUse(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	if inUse(n) {
		fail(w, http.StatusConflict, "ProfileInUse", "the running session uses this node, or a session change is in progress")
		return
	}
	editResult(w, s.store.DeleteNodes(r.Context(), id))
}

// cleanUpNodes deletes a profile's nodes that its source no longer has,
// all but those the session may hold, and reports how many of each.
func (s *Server) cleanUpNodes(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok {
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	detail, err := s.store.Detail(r.Context(), int64(id))
	if err != nil {
		editError(w, err)
		return
	}
	inUse, err := s.sessionUse(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	var free []int64
	held := 0
	for _, summary := range detail.Nodes {
		if !summary.Stale || summary.OwnerProfile != int64(id) {
			continue
		}
		n, err := s.store.Node(r.Context(), summary.ID)
		if err != nil {
			editError(w, err)
			return
		}
		if inUse(n) {
			held++
		} else {
			free = append(free, n.ID)
		}
	}
	if err := s.store.DeleteNodes(r.Context(), free...); err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		Deleted int `json:"deleted"`
		InUse   int `json:"inUse"`
	}{len(free), held})
}

// sessionUse returns whether the session may hold a node: while a command
// or recovery is unsettled, when the running profile no longer compiles, or
// when its plan compiled now is not the deployed one, it may hold any;
// otherwise it holds those the plan contains or a live group selection
// names. It runs under the gate that session submits take, so no start can
// begin until the delete is done.
func (s *Server) sessionUse(ctx context.Context) (func(catalog.NodeRecord) bool, error) {
	none := func(catalog.NodeRecord) bool { return false }
	every := func(catalog.NodeRecord) bool { return true }
	if s.coordinator == nil {
		return none, nil
	}
	state, err := s.coordinator.Inspect(ctx)
	if err != nil {
		return nil, err
	}
	if state.Operation != nil || state.Status == session.Recovering || state.Status == session.Degraded {
		return every, nil
	}
	if state.Active == nil {
		return none, nil
	}
	plan, err := s.settings.compile(ctx, s.store, int64(state.Active.ProfileID))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return every, nil
	}
	// Only the plan that is deployed shows what the session holds: when the
	// catalog has moved on since, nothing proves the node unused.
	if plan.PlanID == nil || *plan.PlanID != state.Active.PlanID {
		return every, nil
	}
	return func(n catalog.NodeRecord) bool {
		if _, ok := plan.NameByNodeID[n.ID]; ok {
			return true
		}
		for _, member := range state.Active.Selections {
			if member == n.UpstreamName || n.Remark != nil && member == *n.Remark {
				return true
			}
		}
		return false
	}, nil
}

// exportNode serves POST /v1/nodes/export: the effective node (patch
// applied) as a share link and as mihomo YAML, with the fields the link
// loses. The chain DNS setting is MimoX's own and never leaves: it is
// dropped before either form is made, so it is no lost field either.
func (s *Server) exportNode(w http.ResponseWriter, r *http.Request) {
	id, ok := readNodeID(w, r)
	if !ok {
		return
	}
	n, err := s.store.Node(r.Context(), id)
	if err != nil {
		editError(w, err)
		return
	}
	if n.MihomoSpec == nil {
		fail(w, http.StatusConflict, "NotExportable", "an Xray-only node has no mihomo form to export")
		return
	}
	spec := maps.Clone(policy.MergePatch(n.MihomoSpec, n.UserPatch))
	delete(spec, catalog.ChainDNSKey)
	if n.Remark != nil {
		spec["name"] = *n.Remark
	}
	e := catalog.ExportShareLink(spec)
	doc, err := yaml.Marshal(map[string]any{"proxies": []any{spec}})
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		Link       string   `json:"link,omitempty"`
		YAML       string   `json:"yaml"`
		LostFields []string `json:"lostFields"`
	}{e.Link, string(doc), append([]string{}, e.LostFields...)})
}

// nodeResync is PatchNode's hook: the edit's Xray outbound and engine.
func nodeResync(current catalog.NodeRecord, edit catalog.NodePatch) (catalog.Config, string, error) {
	e := policy.NodeEdit{MihomoSpec: current.MihomoSpec, OldPatch: current.UserPatch, NewPatch: current.UserPatch,
		StoredXray: current.XrayOutbound, Engine: current.Engine, EngineSet: edit.Engine != nil}
	if edit.UserPatch != nil {
		e.NewPatch, e.PatchChanged = *edit.UserPatch, true
		if current.MihomoSpec == nil {
			return nil, "", errors.New("an Xray-only node has no mihomo spec to patch")
		}
		if err := policy.CheckPatch(current.MihomoSpec, e.NewPatch, current.Source == "user"); err != nil {
			return nil, "", err
		}
	}
	// An own node is confirmed only once it can run as it would be saved;
	// with a new patch, CheckPatch has already checked that in full.
	if edit.NeedsReview != nil && !*edit.NeedsReview && edit.UserPatch == nil && current.Source == "user" && current.MihomoSpec != nil {
		if err := catalog.CheckNodeSpec(policy.MergePatch(current.MihomoSpec, e.NewPatch)); err != nil {
			return nil, "", fmt.Errorf("the node cannot run yet: %w", err)
		}
	}
	if edit.Engine != nil {
		e.Engine = *edit.Engine
	}
	return policy.ResyncNode(e)
}
