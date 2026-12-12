package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/seweratian/mimox/controlplane/catalog"
)

const libraryPicksPath = "/v1/library/picks/"

func (s *Server) addLibraryRoutes() {
	s.routes["/v1/library/ensure"] = route{http.MethodPost, s.ensureLibrary}
	s.routes["/v1/library/import"] = route{http.MethodPost, s.importOwnNodes}
	s.routes["/v1/library/picks"] = route{http.MethodPost, s.addLibraryPick}
	s.routes["/v1/library/picks/order"] = route{http.MethodPut, s.reorderLibraryPicks}
}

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
// pick also adds them to the library ("导入并加入节点库"); without it they
// only run alone ("仅导入"). Items that cannot be read are reported, not
// imported.
func (s *Server) importOwnNodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
		Pick    bool   `json:"pick"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	nodes, warnings, err := catalog.ParseNodeImport(req.Content, xrayOf)
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, "SourceRejected", err.Error())
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	lib, ids, err := s.store.ImportOwnNodes(r.Context(), nodes, req.Pick)
	if err != nil {
		transportError(w, err)
		return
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
func (s *Server) removeLibraryPick(w http.ResponseWriter, r *http.Request, raw string) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", http.MethodDelete)
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "HTTP method is not supported by this route")
		return
	}
	var id ID
	if id.UnmarshalJSON([]byte(strconv.Quote(raw))) != nil || id <= 0 {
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
