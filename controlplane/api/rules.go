package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

func (s *Server) addRuleRoutes() {
	s.routes["/v1/proxifier-rules"] = route{"GET", s.processRules}
	s.routes["/v1/proxifier-rules/upsert"] = route{"POST", s.saveProcessRule}
	s.routes["/v1/proxifier-rules/delete"] = route{"POST", s.deleteItem(s.store.DeleteProcessRule)}
	s.routes["/v1/proxifier-rules/order"] = route{"PUT", s.orderProcessRules}
	s.routes["/v1/rules"] = route{"GET", s.userRules}
	s.routes["/v1/rules/upsert"] = route{"POST", s.saveUserRule}
	s.routes["/v1/rules/delete"] = route{"POST", s.deleteItem(s.store.DeleteUserRule)}
	s.routes["/v1/rules/order"] = route{"PUT", s.orderUserRules}
	s.routes["/v1/additions"] = route{"GET", s.additions}
	s.routes["/v1/additions/add"] = route{"POST", s.addAddition}
	s.routes["/v1/additions/delete"] = route{"POST", s.deleteItem(s.store.DeleteGroupAddition)}
	s.routes["/v1/apps/scan"] = route{"GET", s.scanApps}
}

func (s *Server) deleteItem(del func(context.Context, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID ID `json:"id"`
		}
		if !readJSON(w, r, &req, maxJSON) {
			return
		}
		if req.ID <= 0 {
			invalidEdit(w, "positive id required")
			return
		}
		s.catalogEdit(w, r, func(ctx context.Context) error { return del(ctx, int64(req.ID)) })
	}
}

func (s *Server) saveItem(w http.ResponseWriter, r *http.Request, create bool, save func(context.Context) (any, error)) {
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	item, err := save(r.Context())
	if err != nil {
		editError(w, err)
		return
	}
	status := http.StatusOK
	if create {
		status = http.StatusCreated
	}
	respond(w, status, item)
}

type processRuleView struct {
	ID              ID      `json:"id"`
	Name            string  `json:"name"`
	MatchKind       string  `json:"matchKind"`
	Pattern         string  `json:"pattern"`
	Children        bool    `json:"children"`
	Protocols       string  `json:"protocols"`
	Action          string  `json:"action"`
	TargetProfileID *ID     `json:"targetProfileId"`
	TargetGroup     *string `json:"targetGroup"`
	Enabled         bool    `json:"enabled"`
	SortOrder       int64   `json:"sortOrder,string"`
}

func processView(p catalog.ProcessRule) processRuleView {
	return processRuleView{
		ID: ID(p.ID), Name: p.Name, MatchKind: p.MatchKind, Pattern: p.Pattern,
		Children: p.Children, Protocols: p.Protocols, Action: p.Action,
		TargetProfileID: wireID(p.TargetProfileID), TargetGroup: p.TargetGroup,
		Enabled: p.Enabled, SortOrder: p.SortOrder,
	}
}

func (s *Server) processRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ProcessRules(r.Context())
	if err != nil {
		editError(w, err)
		return
	}
	out := make([]processRuleView, 0, len(rules))
	for _, p := range rules {
		out = append(out, processView(p))
	}
	respond(w, 200, map[string]any{"rules": out})
}

func (s *Server) saveProcessRule(w http.ResponseWriter, r *http.Request) {
	p := processRuleView{Enabled: true, Protocols: "tcp,udp"}
	if !readJSON(w, r, &p, maxJSON) {
		return
	}
	if p.ID < 0 || (p.TargetProfileID != nil && *p.TargetProfileID <= 0) {
		invalidEdit(w, "invalid id or targetProfileId")
		return
	}
	s.saveItem(w, r, p.ID == 0, func(ctx context.Context) (any, error) {
		saved, err := s.store.SaveProcessRule(ctx, catalog.ProcessRule{
			ID: int64(p.ID), Name: p.Name, MatchKind: p.MatchKind, Pattern: p.Pattern,
			Children: p.Children, Protocols: p.Protocols, Action: p.Action,
			TargetProfileID: (*int64)(p.TargetProfileID), TargetGroup: p.TargetGroup, Enabled: p.Enabled,
		})
		return processView(saved), err
	})
}

type userRuleView struct {
	ID        ID     `json:"id"`
	ProfileID *ID    `json:"profileId"`
	Position  string `json:"position"`
	Raw       string `json:"raw"`
	Enabled   bool   `json:"enabled"`
	SortOrder int64  `json:"sortOrder,string"`
	Source    string `json:"source"`
}

func userView(r catalog.UserRule) userRuleView {
	return userRuleView{ID(r.ID), wireID(r.ProfileID), r.Position, r.Raw, r.Enabled, r.SortOrder, "user"}
}

func queryProfile(r *http.Request) (*int64, bool) {
	values, has := r.URL.Query()["profileId"]
	if !has {
		return nil, true
	}
	var id ID
	if len(values) != 1 || id.UnmarshalJSON([]byte(strconv.Quote(values[0]))) != nil || id <= 0 {
		return nil, false
	}
	return (*int64)(&id), true
}

func (s *Server) userRules(w http.ResponseWriter, r *http.Request) {
	id, ok := queryProfile(r)
	q := r.URL.Query()
	scope := q.Get("scope")
	if !ok || len(q["scope"]) > 1 || !(scope == "" || scope == "profile" && id != nil || (scope == "all" || scope == "global") && id == nil) {
		invalidEdit(w, "invalid rule scope or profileId")
		return
	}
	rules, err := s.store.UserRules(r.Context(), id)
	if err != nil {
		editError(w, err)
		return
	}
	out := make([]userRuleView, 0, len(rules))
	for _, v := range rules {
		if scope != "global" || v.ProfileID == nil {
			out = append(out, userView(v))
		}
	}
	respond(w, 200, map[string]any{"rules": out})
}

func (s *Server) saveUserRule(w http.ResponseWriter, r *http.Request) {
	p := userRuleView{Enabled: true}
	if !readJSON(w, r, &p, maxJSON) {
		return
	}
	if p.ID < 0 || (p.ProfileID != nil && *p.ProfileID <= 0) {
		invalidEdit(w, "invalid id or profileId")
		return
	}
	if target := policy.RuleTarget(p.Raw); target == nil || strings.TrimSpace(*target) == "" {
		invalidEdit(w, "missing rule target")
		return
	}
	s.saveItem(w, r, p.ID == 0, func(ctx context.Context) (any, error) {
		saved, err := s.store.SaveUserRule(ctx, catalog.UserRule{ID: int64(p.ID), ProfileID: (*int64)(p.ProfileID), Position: p.Position, Raw: p.Raw, Enabled: p.Enabled})
		return userView(saved), err
	})
}

func orderIDs(ids []ID) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return out
}

func (s *Server) orderProcessRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []ID `json:"ids"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.IDs == nil {
		invalidEdit(w, "ids required")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error { return s.store.ReorderProcessRules(ctx, orderIDs(req.IDs)) })
}

func (s *Server) orderUserRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs       []ID   `json:"ids"`
		ProfileID *ID    `json:"profileId"`
		Position  string `json:"position"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.IDs == nil {
		invalidEdit(w, "ids required")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		return s.store.ReorderUserRules(ctx, (*int64)(req.ProfileID), req.Position, orderIDs(req.IDs))
	})
}

type additionView struct {
	ID        ID        `json:"id"`
	ProfileID ID        `json:"profileId"`
	GroupName string    `json:"groupName"`
	Member    memberRef `json:"member"`
	Position  string    `json:"position"`
	Orphaned  bool      `json:"orphaned"`
}

func additionWire(a catalog.Addition) additionView {
	return additionView{ID(a.ID), ID(a.ProfileID), a.GroupName, wireMember(a.Member), a.Position, a.Orphaned}
}

func additionViews(items []catalog.Addition) []additionView {
	out := make([]additionView, 0, len(items))
	for _, a := range items {
		out = append(out, additionWire(a))
	}
	return out
}

func (s *Server) additions(w http.ResponseWriter, r *http.Request) {
	id, ok := queryProfile(r)
	if !ok || id == nil {
		invalidEdit(w, "profileId required")
		return
	}
	items, err := s.store.Additions(r.Context(), *id)
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, 200, map[string]any{"additions": additionViews(items)})
}

func (s *Server) addAddition(w http.ResponseWriter, r *http.Request) {
	var req additionView
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	m, ok := req.Member.catalogMember()
	if !ok || req.ProfileID <= 0 {
		invalidEdit(w, "invalid profileId or member")
		return
	}
	s.saveItem(w, r, true, func(ctx context.Context) (any, error) {
		a, err := s.store.AddGroupAddition(ctx, int64(req.ProfileID), req.GroupName, m, req.Position)
		return additionWire(a), err
	})
}
