package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/apps"
)

func (s *Server) scanApps(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, icons := q.Get("kind"), q.Get("icons")
	if len(q["kind"]) > 1 || len(q["icons"]) > 1 || q.Has("kind") && kind != "installed" && kind != "running" && kind != "all" || q.Has("icons") && icons != "true" && icons != "false" {
		invalidEdit(w, "invalid scan kind or icons")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	result, err := s.scanPrograms(ctx, apps.ScanOptions{Kind: kind, IncludeIcons: icons == "true"})
	if errors.Is(err, context.DeadlineExceeded) {
		fail(w, http.StatusGatewayTimeout, "ScanTimeout", "program scan timed out")
		return
	}
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, result)
}
