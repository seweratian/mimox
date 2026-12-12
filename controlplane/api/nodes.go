package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
	"go.yaml.in/yaml/v3"
)

// Node routes return or change node secrets: the remote role matrix keeps
// every one of them to admin.
func (s *Server) addNodeRoutes() {
	s.routes["/v1/nodes/detail"] = route{http.MethodPost, s.nodeDetail}
	s.routes["/v1/nodes/delete"] = route{http.MethodPost, s.deleteNode}
	s.routes["/v1/nodes/export"] = route{http.MethodPost, s.exportNode}
	s.routes["/v1/library/node"] = route{http.MethodPost, s.createOwnNode}
}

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
	Caps           ID             `json:"caps"`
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
		ID: ID(n.ID), OwnerProfileID: ID(n.OwnerProfile), Name: n.UpstreamName, Type: n.Type, Source: n.Source,
		Engine: n.Engine, Remark: n.Remark, Favorite: n.Favorite, Hidden: n.Hidden, Stale: n.Stale,
		NeedsReview: n.NeedsReview, InLibrary: n.InLibrary, MihomoSpec: n.MihomoSpec, XrayOutbound: n.XrayOutbound,
		UserPatch: n.UserPatch, Caps: ID(n.Caps), UsableEngines: policy.UsableEngines(n.Node, policy.EngineOptions{}),
	})
}

// createOwnNode serves POST /v1/library/node: a node the user filled in,
// checked against the protocol matrix and stored only when an engine can
// run it.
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
	if err := catalog.CheckNodeSpec(spec); err != nil {
		invalidEdit(w, err.Error())
		return
	}
	xray, reason := policy.XrayFor(spec)
	if len(req.XrayOutbound) > 0 && string(req.XrayOutbound) != "null" {
		given, err := decodeSpec(req.XrayOutbound)
		if err != nil || given == nil {
			invalidEdit(w, "xrayOutbound must be a JSON object or null")
			return
		}
		if xray == nil {
			invalidEdit(w, "xrayOutbound cannot run this node: "+reason)
			return
		}
		if err := sameEndpoint(spec, given); err != nil {
			invalidEdit(w, err.Error())
			return
		}
		delete(given, "tag")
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
	lib, id, err := s.store.AddOwnNode(r.Context(), catalog.NativeNode(spec, xray), engine, req.Pick)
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

// sameEndpoint refuses an Xray outbound given next to a spec when it
// does not reach the same server with the same protocol.
func sameEndpoint(spec, xray catalog.Config) error {
	summary := catalog.XraySummary(xray, "")
	if summary["type"] != spec["type"] || summary["server"] != spec["server"] || summary["port"] != spec["port"] {
		return errors.New("xrayOutbound must use the protocol, server and port of mihomoSpec")
	}
	return nil
}

// deleteNode serves POST /v1/nodes/delete for own nodes. The library's
// running single node is refused with ProfileInUse.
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
	if n.Source != "user" {
		fail(w, http.StatusConflict, "NotOwnNode", catalog.ErrNotOwnNode.Error())
		return
	}
	if s.coordinator != nil {
		running, err := s.runsSoloNode(r.Context(), n.OwnerProfile, id)
		if err != nil {
			transportError(w, err)
			return
		}
		if running {
			fail(w, http.StatusConflict, "ProfileInUse", "the node library is running this node on its own")
			return
		}
	}
	editResult(w, s.store.DeleteOwnNode(r.Context(), id))
}

func (s *Server) runsSoloNode(ctx context.Context, library, node int64) (bool, error) {
	state, err := s.coordinator.Inspect(ctx)
	if err != nil {
		return false, err
	}
	if state.Active == nil || int64(state.Active.ProfileID) != library {
		return false, nil
	}
	d, err := s.store.Detail(ctx, library)
	if err != nil {
		return false, err
	}
	return d.Profile.SoloNode != nil && *d.Profile.SoloNode == node, nil
}

// exportNode serves POST /v1/nodes/export: the effective node (patch
// applied) as a share link and as mihomo YAML, with the fields the link
// loses.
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
		// Own nodes meet the matrix a new node meets; upstream nodes may
		// carry what only their subscription vouches for.
		if current.Source == "user" {
			if err := catalog.CheckNodeSpec(policy.MergePatch(current.MihomoSpec, e.NewPatch)); err != nil {
				return nil, "", err
			}
		}
	}
	if edit.Engine != nil {
		e.Engine = *edit.Engine
	}
	return policy.ResyncNode(e)
}
