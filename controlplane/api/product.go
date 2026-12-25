package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

type memberRef struct {
	Node         *ID                      `json:"node,omitempty"`
	Group        *string                  `json:"group,omitempty"`
	Builtin      *string                  `json:"builtin,omitempty"`
	RuntimeProxy *catalog.RuntimeProxyRef `json:"runtimeProxy,omitempty"`
}

func wireMember(m catalog.Member) memberRef {
	return memberRef{Node: wireID(m.Node), Group: m.Group, Builtin: m.Builtin, RuntimeProxy: m.RuntimeProxy}
}

func wireID(n *int64) *ID {
	if n == nil {
		return nil
	}
	v := ID(*n)
	return &v
}

func (m memberRef) catalogMember() (catalog.Member, bool) {
	out := catalog.Member{Group: m.Group, Builtin: m.Builtin, RuntimeProxy: m.RuntimeProxy}
	n := 0
	if m.Node != nil && *m.Node > 0 {
		id := int64(*m.Node)
		out.Node = &id
		n++
	} else if m.Node != nil {
		return out, false
	}
	for _, label := range []*string{m.Group, m.Builtin} {
		if label != nil {
			if !validLabel(*label) {
				return out, false
			}
			n++
		}
	}
	if r := m.RuntimeProxy; r != nil {
		if !r.Valid() {
			return out, false
		}
		n++
	}
	return out, n == 1
}

type profileMetadataView struct {
	Profile
	URLOrigin         string  `json:"urlOrigin,omitempty"`
	HasUserAgent      bool    `json:"hasUserAgent"`
	RuleSource        *string `json:"ruleSource"`
	PrimaryGroup      *string `json:"primaryGroup"`
	SourceFormat      *string `json:"sourceFormat"`
	SoloNode          *ID     `json:"soloNode"`
	AutoUpdate        bool    `json:"autoUpdate"`
	UseProxyUpdate    bool    `json:"useProxyUpdate"`
	UpdateIntervalMin *ID     `json:"updateIntervalMin"`
	LastUpdatedAt     *ID     `json:"lastUpdatedAt"`
	LastAttemptAt     *ID     `json:"lastAttemptAt"`
	LastError         string  `json:"lastError,omitempty"`
}

type nodeDetailView struct {
	IPFamily       string  `json:"ipFamily,omitempty"`
	ID             ID      `json:"id"`
	OwnerProfileID ID      `json:"ownerProfileId"`
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	Source         string  `json:"source"`
	Engine         string  `json:"engine"`
	Remark         *string `json:"remark"`
	Favorite       bool    `json:"favorite"`
	Hidden         bool    `json:"hidden"`
	Stale          bool    `json:"stale"`
	NeedsReview    bool    `json:"needsReview"`
	HasUserPatch   bool    `json:"hasUserPatch"`
	InLibrary      bool    `json:"inLibrary"`
}

func nodeView(n catalog.NodeSummary) nodeDetailView {
	return nodeDetailView{
		IPFamily: n.IPFamily, ID: ID(n.ID), OwnerProfileID: ID(n.OwnerProfile), Name: n.Name, Type: n.Type,
		Source: n.Source, Engine: n.Engine, Remark: n.Remark, Favorite: n.Favorite,
		Hidden: n.Hidden, Stale: n.Stale, NeedsReview: n.NeedsReview, HasUserPatch: n.HasUserPatch,
		InLibrary: n.InLibrary,
	}
}

type groupDetailView struct {
	ID              ID          `json:"id"`
	SourceProfileID ID          `json:"sourceProfileId"`
	Name            string      `json:"name"`
	Type            string      `json:"type"`
	Source          string      `json:"source"`
	Hidden          bool        `json:"hidden"`
	Members         []memberRef `json:"members"`
}

type selectionDetailView struct {
	Member memberRef `json:"member"`
	Fixed  bool      `json:"fixed"`
}

type overrideDetailView struct {
	ID         ID     `json:"id"`
	ProfileID  *ID    `json:"profileId"`
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	Kind       string `json:"kind"`
	Enabled    bool   `json:"enabled"`
	Priority   int64  `json:"priority,string"`
	HasContent bool   `json:"hasContent"`
}

type borrowDetailView struct {
	SourceProfileID ID     `json:"sourceProfileId"`
	Group           string `json:"group"`
	Mode            string `json:"mode"`
	NodeIDs         []ID   `json:"nodeIds"`
	UserSet         bool   `json:"userSet"`
}

func (s *Server) profileDetail(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()["profileId"]
	var id ID
	if len(query) != 1 || id.UnmarshalJSON([]byte(strconv.Quote(query[0]))) != nil || id == 0 {
		invalidEdit(w, "profileId must be a positive decimal string")
		return
	}
	d, err := s.store.Detail(r.Context(), int64(id))
	if err != nil {
		editError(w, err)
		return
	}
	p := d.Profile
	view := struct {
		Additions  []additionView                 `json:"additions"`
		Profile    profileMetadataView            `json:"profile"`
		Nodes      []nodeDetailView               `json:"nodes"`
		OwnNodes   []nodeDetailView               `json:"ownNodes,omitempty"`
		Groups     []groupDetailView              `json:"groups"`
		Selections map[string]selectionDetailView `json:"selections"`
		Overrides  []overrideDetailView           `json:"overrides"`
		Borrow     []borrowDetailView             `json:"borrow"`
	}{
		Additions: additionViews(d.Additions),
		Profile: profileMetadataView{
			Profile: Profile{ID: id, Name: p.Name, Kind: p.Kind}, URLOrigin: sourceOrigin(p.URL),
			HasUserAgent: p.UserAgent != nil && *p.UserAgent != "", RuleSource: p.RuleSource, PrimaryGroup: p.PrimaryGroup, SourceFormat: p.SourceFormat,
			SoloNode: wireID(p.SoloNode), AutoUpdate: p.AutoUpdate, UseProxyUpdate: p.UseProxyUpdate,
			UpdateIntervalMin: wireID(p.UpdateIntervalMin), LastUpdatedAt: wireID(p.LastUpdatedAt), LastError: d.Refresh.LastError,
		},
		Nodes: make([]nodeDetailView, 0, len(d.Nodes)), Groups: make([]groupDetailView, 0, len(d.Groups)),
		Selections: make(map[string]selectionDetailView, len(d.Selections)),
		Overrides:  make([]overrideDetailView, 0, len(d.Overrides)), Borrow: make([]borrowDetailView, 0, len(d.Borrow)),
	}
	if d.Refresh.LastAttemptAt != nil {
		timestamp := ID(d.Refresh.LastAttemptAt.UnixMilli())
		view.Profile.LastAttemptAt = &timestamp
	}
	for _, n := range d.Nodes {
		view.Nodes = append(view.Nodes, nodeView(n))
	}
	if p.Kind == "library" {
		view.OwnNodes = make([]nodeDetailView, 0, len(d.OwnNodes))
		for _, n := range d.OwnNodes {
			view.OwnNodes = append(view.OwnNodes, nodeView(n))
		}
	}
	for _, g := range d.Groups {
		members := make([]memberRef, 0, len(g.Members))
		for _, m := range g.Members {
			members = append(members, wireMember(m))
		}
		view.Groups = append(view.Groups, groupDetailView{
			ID: ID(g.ID), SourceProfileID: ID(g.SourceProfileID), Name: g.Name, Type: g.Type,
			Source: g.Source, Hidden: g.Hidden, Members: members,
		})
	}
	for group, choice := range d.Selections {
		view.Selections[group] = selectionDetailView{wireMember(choice.Member), choice.Fixed}
	}
	for _, o := range d.Overrides {
		view.Overrides = append(view.Overrides, overrideDetailView{
			ID: ID(o.ID), ProfileID: wireID(o.ProfileID), Name: o.Name, Scope: o.Scope,
			Kind: o.Kind, Enabled: o.Enabled, Priority: o.Priority, HasContent: o.HasContent,
		})
	}
	for _, b := range d.Borrow {
		ids := make([]ID, 0, len(b.NodeIDs))
		for _, n := range b.NodeIDs {
			ids = append(ids, ID(n))
		}
		view.Borrow = append(view.Borrow, borrowDetailView{
			SourceProfileID: ID(b.SourceProfileID), Group: b.Group, Mode: b.Mode, NodeIDs: ids, UserSet: b.UserSet,
		})
	}
	respond(w, http.StatusOK, view)
}

func sourceOrigin(raw *string) string {
	if raw == nil {
		return ""
	}
	u, err := url.Parse(*raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// profileSource serves POST /v1/profiles/source: the whole address of a
// subscription. It carries the account, so detail answers with its origin
// only and this is for who may change it.
func (s *Server) profileSource(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok {
		return
	}
	d, err := s.store.Detail(r.Context(), int64(id))
	if err != nil {
		editError(w, err)
		return
	}
	if d.Profile.URL == nil {
		fail(w, http.StatusNotFound, "NotFound", "the profile has no subscription address")
		return
	}
	respond(w, http.StatusOK, map[string]string{"url": *d.Profile.URL})
}

type profileUpdateRequest struct {
	ProfileRequest
	Name              *string         `json:"name"`
	URL               json.RawMessage `json:"url"`
	UserAgent         json.RawMessage `json:"userAgent"`
	RuleSource        json.RawMessage `json:"ruleSource"`
	PrimaryGroup      json.RawMessage `json:"primaryGroup"`
	AutoUpdate        *bool           `json:"autoUpdate"`
	UseProxyUpdate    *bool           `json:"useProxyUpdate"`
	UpdateIntervalMin json.RawMessage `json:"updateIntervalMin"`
	SoloNode          json.RawMessage `json:"soloNode"`
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	var req profileUpdateRequest
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	u, okURL := nullableField[string](req.URL)
	ua, okUA := nullableField[string](req.UserAgent)
	rs, okRules := nullableField[string](req.RuleSource)
	pg, okPrimary := nullableField[string](req.PrimaryGroup)
	interval, okInterval := nullableField[ID](req.UpdateIntervalMin)
	solo, okSolo := nullableField[ID](req.SoloNode)
	if solo != nil && *solo != nil && **solo <= 0 {
		okSolo = false
	}
	if req.ProfileID == 0 || req.Name != nil && !validLabel(*req.Name) || !okURL || !okUA || !okRules || !okPrimary || !okInterval || !okSolo {
		invalidEdit(w, "invalid profile fields")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		var updateInterval **int64
		if interval != nil {
			var minutes *int64
			if *interval != nil {
				value := int64(**interval)
				minutes = &value
			}
			updateInterval = &minutes
		}
		var soloNode **int64
		if solo != nil {
			var node *int64
			if *solo != nil {
				value := int64(**solo)
				node = &value
			}
			soloNode = &node
		}
		return s.store.PatchProfile(ctx, int64(req.ProfileID), catalog.ProfilePatch{
			Name: req.Name, URL: u, UserAgent: ua, RuleSource: rs, PrimaryGroup: pg, AutoUpdate: req.AutoUpdate,
			UseProxyUpdate: req.UseProxyUpdate, UpdateIntervalMin: updateInterval, SoloNode: soloNode,
		})
	})
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok || !s.sessionAvailable(w) {
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	// The library is refused as such, whether or not it is running.
	profiles, err := s.store.Profiles(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	for _, p := range profiles {
		if p.ID == int64(id) && p.Kind == "library" {
			editError(w, catalog.ErrLibraryProtected)
			return
		}
	}
	state, err := s.coordinator.Inspect(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	if state.Operation != nil || state.Status == session.Recovering || state.Status == session.Degraded ||
		s.usesSource(r.Context(), state.Active, int64(id)) {
		fail(w, http.StatusConflict, "ProfileInUse", "profile cannot be deleted during an active or unsettled session")
		return
	}
	err = s.store.DeleteProfile(r.Context(), int64(id))
	if err == nil {
		s.clearLastProfileIf(int64(id))
	}
	editResult(w, err)
}

type nodeUpdateRequest struct {
	NodeID      ID              `json:"nodeId"`
	UserPatch   json.RawMessage `json:"userPatch"`
	Engine      *string         `json:"engine"`
	Remark      json.RawMessage `json:"remark"`
	Favorite    *bool           `json:"favorite"`
	Hidden      *bool           `json:"hidden"`
	NeedsReview *bool           `json:"needsReview"`
}

func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	var req nodeUpdateRequest
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	remark, ok := nullableField[string](req.Remark)
	var patch *catalog.Config
	if len(req.UserPatch) > 0 {
		decoded, err := decodeSpec(req.UserPatch)
		if err != nil {
			invalidEdit(w, "userPatch must be a JSON object or null")
			return
		}
		patch = &decoded
	}
	if req.NodeID == 0 || !ok {
		invalidEdit(w, "invalid node fields")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		return s.store.PatchNode(ctx, int64(req.NodeID), catalog.NodePatch{
			UserPatch: patch, Engine: req.Engine, Remark: remark, Favorite: req.Favorite, Hidden: req.Hidden,
			NeedsReview: req.NeedsReview, Resync: nodeResync,
		})
	})
}

func (s *Server) setSelection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileRequest
		Group  string     `json:"group"`
		Member *memberRef `json:"member"`
		Fixed  bool       `json:"fixed"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ProfileID == 0 || !validLabel(req.Group) {
		invalidEdit(w, "profileId and group are required")
		return
	}
	var member json.RawMessage
	if req.Member != nil {
		m, ok := req.Member.catalogMember()
		if !ok {
			invalidEdit(w, "member must reference exactly one node, group, or builtin")
			return
		}
		var err error
		if member, err = json.Marshal(m); err != nil {
			invalidEdit(w, err.Error())
			return
		}
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		return s.coordinator.WritePreference(ctx, int64(req.ProfileID), req.Group, member, req.Fixed)
	})
}

// setExit saves the choices that make one node the exit of a profile that
// is not running, along the path the globe takes on a running engine. The
// library is compiled whole, whatever node it runs alone now.
func (s *Server) setExit(w http.ResponseWriter, r *http.Request) {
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
	plan, _, ok := s.compileProfileWith(w, r, req.ProfileID, func(snap *catalog.Snapshot) { snap.Profile.SoloNode = nil })
	if !ok {
		return
	}
	root := plan.ControlGroup()
	if s.settings.snapshot().managed.Mode == "global" {
		root = "GLOBAL"
	}
	path := plan.ExitPath(root, plan.NameByNodeID[int64(req.NodeID)])
	if path == nil {
		fail(w, http.StatusConflict, "NotReachable", "no policy group of this profile leads to the node")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		for group, intent := range path {
			ref := catalog.Member{Group: &intent.Member}
			if id, isNode := plan.NodeIDByName[intent.Member]; isNode {
				ref = catalog.Member{Node: &id}
			}
			member, err := json.Marshal(ref)
			if err != nil {
				return err
			}
			if err := s.coordinator.WritePreference(ctx, int64(req.ProfileID), group, member, intent.Fixed); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) upsertOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID        *ID     `json:"id"`
		ProfileID *ID     `json:"profileId"`
		Name      string  `json:"name"`
		Kind      string  `json:"kind"`
		Content   *string `json:"content"`
		Enabled   *bool   `json:"enabled"`
		Priority  int64   `json:"priority,string"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ProfileID != nil && *req.ProfileID == 0 || req.ID != nil && *req.ID == 0 || !validLabel(req.Name) || (req.ID == nil && req.Content == nil) {
		invalidEdit(w, "invalid override fields")
		return
	}
	switch req.Kind {
	case "visual", "yaml_merge", "script":
	default:
		invalidEdit(w, "unknown override kind")
		return
	}
	content := ""
	keepContent := false
	if req.Content != nil {
		content = *req.Content
	} else {
		keepContent = true
	}
	o := catalog.OverrideSettings{
		Enabled:     req.Enabled == nil || *req.Enabled,
		KeepContent: keepContent,
		Override:    catalog.Override{Name: req.Name, Kind: req.Kind, Content: content, Priority: req.Priority},
	}
	if req.ID != nil {
		o.ID = int64(*req.ID)
	}
	if req.ProfileID != nil {
		id := int64(*req.ProfileID)
		o.ProfileID = &id
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	id, err := s.store.SaveOverride(r.Context(), o)
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		ID ID `json:"id"`
	}{ID(id)})
}

// testOverride serves POST /v1/overrides/test: it compiles a profile with a
// script as the editor holds it, stores nothing, and answers with what the
// script wrote to the console and why the profile was refused, if it was.
// Without content the stored text of override id runs.
func (s *Server) testOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileRequest
		ID       ID      `json:"id"`
		Name     string  `json:"name"`
		Content  *string `json:"content"`
		Priority int64   `json:"priority,string"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ProfileID <= 0 || req.ID < 0 || req.ID == 0 && req.Content == nil {
		invalidEdit(w, "a profile and a script are required")
		return
	}
	draft := catalog.Override{ID: int64(req.ID), Name: req.Name, Kind: "script", Priority: req.Priority}
	if draft.ID == 0 {
		draft.ID = math.MaxInt64 // a new override runs after the others
	}
	if req.Content != nil {
		draft.Content = *req.Content
	} else {
		stored, err := s.store.OverrideContent(r.Context(), draft.ID)
		if err != nil {
			editError(w, err)
			return
		}
		draft.Content = stored
	}
	result, _, ok := s.runCompile(w, r, req.ProfileID, func(snap *catalog.Snapshot) {
		snap.Overrides = slices.DeleteFunc(snap.Overrides, func(o catalog.Override) bool { return o.ID == draft.ID })
		snap.Overrides = append(snap.Overrides, draft)
	})
	if !ok {
		return
	}
	respond(w, http.StatusOK, map[string]any{"output": nonNil(result.ScriptOutput[draft.ID]), "error": result.Error})
}

func (s *Server) deleteOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID ID `json:"id"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ID == 0 {
		invalidEdit(w, "override id is required")
		return
	}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		return s.store.DeleteOverride(ctx, int64(req.ID))
	})
}

func (s *Server) setBorrow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileRequest
		SourceProfileID ID     `json:"sourceProfileId"`
		Group           string `json:"group"`
		Mode            string `json:"mode"`
		NodeIDs         []ID   `json:"nodeIds"`
		UserSet         *bool  `json:"userSet"`
		Remove          bool   `json:"remove"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.ProfileID == 0 || !validLabel(req.Group) {
		invalidEdit(w, "profileId and group are required")
		return
	}
	if req.Remove {
		s.catalogEdit(w, r, func(ctx context.Context) error {
			return s.store.DeleteBorrowEntry(ctx, int64(req.ProfileID), req.Group)
		})
		return
	}
	switch req.Mode {
	case "as_is", "all_nodes", "follow_main", "pick":
	default:
		invalidEdit(w, "unknown borrow mode")
		return
	}
	if req.SourceProfileID == 0 || (req.Mode == "pick") != (len(req.NodeIDs) > 0) {
		invalidEdit(w, "sourceProfileId is required and nodeIds are required only for pick")
		return
	}
	ids := make([]int64, 0, len(req.NodeIDs))
	for _, id := range req.NodeIDs {
		if id == 0 {
			invalidEdit(w, "nodeIds must contain positive decimal strings")
			return
		}
		ids = append(ids, int64(id))
	}
	entry := catalog.BorrowEntry{Mode: req.Mode, NodeIDs: ids, UserSet: req.UserSet == nil || *req.UserSet}
	s.catalogEdit(w, r, func(ctx context.Context) error {
		return s.store.SetBorrowEntry(ctx, int64(req.ProfileID), int64(req.SourceProfileID), req.Group, entry)
	})
}

func nullableField[T any](raw json.RawMessage) (**T, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var v *T
	err := json.Unmarshal(raw, &v)
	return &v, err == nil
}

func validLabel(label string) bool {
	return strings.TrimSpace(label) != "" && len(label) <= 4096
}

func (s *Server) catalogEdit(w http.ResponseWriter, r *http.Request, edit func(context.Context) error) {
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	editResult(w, edit(r.Context()))
}

func editResult(w http.ResponseWriter, err error) {
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}

func invalidEdit(w http.ResponseWriter, message string) {
	fail(w, http.StatusBadRequest, "InvalidRequest", message)
}

func editError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		fail(w, http.StatusNotFound, "NotFound", "catalog item was not found")
	case errors.Is(err, catalog.ErrInvalidEdit):
		invalidEdit(w, err.Error())
	case errors.Is(err, session.ErrEpochMismatch):
		fail(w, http.StatusConflict, "StaleEpoch", err.Error())
	case errors.Is(err, catalog.ErrNotOwnNode):
		fail(w, http.StatusConflict, "NotOwnNode", err.Error())
	case errors.Is(err, catalog.ErrNotUserRule):
		fail(w, http.StatusConflict, "NotUserRule", err.Error())
	case errors.Is(err, catalog.ErrDuplicateAddition):
		fail(w, http.StatusConflict, "DuplicateAddition", catalog.ErrDuplicateAddition.Error())
	case errors.Is(err, catalog.ErrLibraryProtected):
		fail(w, http.StatusConflict, "LibraryProtected", "the node library cannot be deleted")
	default:
		transportError(w, err)
	}
}
