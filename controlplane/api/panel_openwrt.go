//go:build mimox_openwrt

package api

import (
	"net/http"
)

func init() {
	registerPanel = func(s *Server, routes map[string]route) {
		routes["GET /v1/session/udp-health"] = route{"udp.health", "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if runtime, ok := s.runtime.(interface{ UDPHealth() any }); ok {
				respond(w, http.StatusOK, runtime.UDPHealth())
				return
			}
			respond(w, http.StatusOK, struct{}{})
		}}
		routes["POST /v1/overrides/content"] = route{"override.content", "", s.overrideContent}
	}
}

// Only the local authenticated listener exposes the source. Profile metadata
// and the remote listener never return override contents.
func (s *Server) overrideContent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID ID `json:"id"`
	}
	if !readJSON(w, r, &req, 4096) {
		return
	}
	if req.ID <= 0 {
		invalidEdit(w, "override id is required")
		return
	}
	content, err := s.store.OverrideContent(r.Context(), int64(req.ID))
	if err != nil {
		editError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, map[string]string{"content": content})
}
