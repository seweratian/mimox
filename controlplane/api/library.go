package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

type libraryView struct {
	LibraryID ID `json:"libraryId"`
}

func (s *Server) ensureLibrary(w http.ResponseWriter, r *http.Request) {
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	id, err := s.store.EnsureLibrary(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, libraryView{ID(id)})
}

// importOwnNodes stores pasted share links, or a sing-box or Xray JSON
// config, a WireGuard/AmneziaWG .conf or an OpenVPN .ovpn, as own nodes.
// pick also adds them to the library, and groups to those groups of
// profileId; with neither they only run alone ("仅导入"). Items that cannot
// be read are reported, not imported.
func (s *Server) importOwnNodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content   string   `json:"content"`
		Pick      bool     `json:"pick"`
		ProfileID ID       `json:"profileId"`
		Groups    []string `json:"groups"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if (req.ProfileID > 0) != (len(req.Groups) > 0) {
		invalidEdit(w, "groups go with the profileId they belong to")
		return
	}
	nodes, warnings, err := parseOwnNodes(req.Content)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, "SourceRejected", err.Error())
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	lib, ids, err := s.store.ImportOwnNodes(r.Context(), nodes, catalog.ImportTarget{
		Pick: req.Pick, Profile: int64(req.ProfileID), Groups: req.Groups,
	})
	if err != nil {
		editError(w, err)
		return
	}
	for _, n := range nodes {
		if n.NeedsReview {
			warnings = append(warnings, ".ovpn asks for a username and password: add them in the node editor before running it")
		}
	}
	out := struct {
		libraryView
		NodeIDs  []ID     `json:"nodeIds"`
		Warnings []string `json:"warnings"`
	}{libraryView{ID(lib)}, make([]ID, 0, len(ids)), append([]string{}, warnings...)}
	for _, id := range ids {
		out.NodeIDs = append(out.NodeIDs, ID(id))
	}
	respond(w, http.StatusOK, out)
}

// copyProviderNode stores a node the engine loaded from a proxy provider
// as an own node in the library.
func (s *Server) copyProviderNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Name     string `json:"name"`
	}
	if !readJSON(w, r, &req, 4<<10) {
		return
	}
	active, diagnostics, ok := s.runtimeDiagnostics(w, r)
	if !ok {
		return
	}
	provider, source, err := diagnostics.ProviderSource(active.Active.ID, req.Provider)
	var node catalog.SubscriptionNode
	if err == nil {
		node, err = catalog.ProviderNode(provider, source, req.Name, xrayOf)
	}
	if !s.runtimeResult(w, active, err) {
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	lib, ids, err := s.store.ImportOwnNodes(r.Context(), []catalog.SubscriptionNode{node}, catalog.ImportTarget{Pick: true})
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		libraryView
		NodeID ID `json:"nodeId"`
	}{libraryView{ID(lib)}, ID(ids[0])})
}

type importPreviewNode struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// DuplicateOf names the node kept instead of this one; null when new.
	DuplicateOf *string `json:"duplicateOf"`
	NeedsReview bool    `json:"needsReview"`
}

// parseOwnNodes reads text as own nodes, leaving out with a warning each node
// only Xray could run and the pinned Xray refuses.
func parseOwnNodes(text string) ([]catalog.SubscriptionNode, []string, error) {
	nodes, warnings, err := catalog.ParseNodeImport(text, xrayOf)
	if err != nil {
		return nil, warnings, err
	}
	kept := nodes[:0]
	for _, n := range nodes {
		if n.Spec == nil {
			if reason := policy.XrayRefusal(n.XrayOutbound); reason != "" {
				err = errors.New(reason)
				warnings = append(warnings, fmt.Sprintf("node %q: %v", n.Name, err))
				continue
			}
		}
		kept = append(kept, n)
	}
	if len(kept) > 0 {
		err = nil
	}
	return kept, warnings, err
}

// previewOwnNodes reports what importOwnNodes would do with the same
// content, item by item, and stores nothing.
func (s *Server) previewOwnNodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	nodes, failed, err := parseOwnNodes(req.Content)
	if err != nil && len(failed) == 0 {
		fail(w, http.StatusUnprocessableEntity, "SourceRejected", err.Error())
		return
	}
	duplicates, err := s.store.OwnDuplicates(r.Context(), nodes)
	if err != nil {
		transportError(w, err)
		return
	}
	out := struct {
		Nodes   []importPreviewNode `json:"nodes"`
		Failed  []string            `json:"failed"`
		Ignored []string            `json:"ignored,omitempty"`
	}{make([]importPreviewNode, len(nodes)), append([]string{}, failed...), catalog.IgnoredImport(req.Content)}
	for i, n := range nodes {
		out.Nodes[i] = importPreviewNode{n.Name, n.Type, duplicates[i], n.NeedsReview}
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) addLibraryPick(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID ID `json:"nodeId"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.NodeID <= 0 {
		invalidEdit(w, "nodeId must be a positive decimal string")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error { return s.store.AddLibraryPick(ctx, int64(req.NodeID)) })
}

// removeLibraryPick serves DELETE /v1/library/picks/{nodeId}.
func (s *Server) removeLibraryPick(w http.ResponseWriter, r *http.Request) {
	var id ID
	if id.UnmarshalJSON([]byte(strconv.Quote(lastSegment(r)))) != nil || id <= 0 {
		invalidEdit(w, "nodeId must be a positive decimal string")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error { return s.store.RemoveLibraryPick(ctx, int64(id)) })
}

func (s *Server) reorderLibraryPicks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeIDs []ID `json:"nodeIds"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	ids := make([]int64, 0, len(req.NodeIDs))
	for _, id := range req.NodeIDs {
		if id <= 0 {
			invalidEdit(w, "nodeIds must contain positive decimal strings")
			return
		}
		ids = append(ids, int64(id))
	}
	s.catalogEdit(w, r, func(ctx context.Context) error { return s.store.ReorderLibraryPicks(ctx, ids) })
}
