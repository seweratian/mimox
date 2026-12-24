package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/policy"
)

type (
	ImportRequest  = wire.ImportRequest
	ProfileRequest = wire.ProfileRequest
)

// Profile is the public listing and import receipt for a source.
type Profile struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func profileView(p catalog.Profile) Profile {
	return Profile{ID: ID(p.ID), Name: p.Name, Kind: p.Kind}
}

// profileListView is a listed source with its card's metadata. Byte counts
// and times are decimal strings; expiry is Unix seconds (0 = never),
// lastUpdatedAt Unix milliseconds.
type profileListView struct {
	Profile
	NodeCount     ID      `json:"nodeCount"`
	InfoUpload    *ID     `json:"infoUpload"`
	InfoDownload  *ID     `json:"infoDownload"`
	InfoTotal     *ID     `json:"infoTotal"`
	InfoExpire    *ID     `json:"infoExpire"`
	WebPage       *string `json:"webPage,omitempty"`
	LastUpdatedAt *ID     `json:"lastUpdatedAt"`
	LastError     string  `json:"lastError,omitempty"`
	PrimaryGroup  *string `json:"primaryGroup,omitempty"`
	SoloNode      *ID     `json:"soloNode"`
}

func (s *Server) profiles(w http.ResponseWriter, r *http.Request) {
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	rows, err := s.store.Profiles(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	out := make([]profileListView, 0, len(rows))
	for _, p := range rows {
		out = append(out, profileListView{
			Profile: profileView(p.Profile), NodeCount: ID(p.NodeCount),
			InfoUpload: wireID(p.InfoUpload), InfoDownload: wireID(p.InfoDownload), InfoTotal: wireID(p.InfoTotal),
			InfoExpire: wireID(p.InfoExpire), WebPage: p.WebPage, LastUpdatedAt: wireID(p.LastUpdatedAt), LastError: p.LastError,
			PrimaryGroup: p.PrimaryGroup, SoloNode: wireID(p.SoloNode),
		})
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) importProfile(w http.ResponseWriter, r *http.Request) {
	var input ImportRequest
	if !readJSON(w, r, &input, int64(base64JSONLimit(MaxSourceBytes))) {
		return
	}
	input.URL = strings.TrimSpace(input.URL)
	input.Name = strings.TrimSpace(input.Name)
	input.UserAgent = strings.TrimSpace(input.UserAgent)
	if (input.URL == "") == (len(input.Content) == 0) || len(input.URL) > 16384 || len(input.Name) > 512 ||
		input.UserAgent != "" && (input.URL == "" || len(input.UserAgent) > 512 || strings.ContainsFunc(input.UserAgent, unicode.IsControl)) {
		fail(w, http.StatusBadRequest, "InvalidRequest", "provide exactly one source URL or a local file")
		return
	}
	if len(input.Content) > MaxSourceBytes {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "subscription exceeds size limit")
		return
	}
	ctx := r.Context()
	source := catalog.ProfileSettings{Name: input.Name}
	var downloaded catalog.FetchResult
	if input.URL != "" {
		source.URL, source.AutoUpdate = &input.URL, true
		ua := "clash.meta"
		if input.UserAgent != "" {
			ua, source.UserAgent = input.UserAgent, &input.UserAgent
		}
		var err error
		downloaded, err = (catalog.HTTPFetcher{}).Fetch(ctx, catalog.FetchRequest{URL: input.URL, UserAgent: ua})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				transportError(w, err)
				return
			}
			fail(w, http.StatusBadGateway, "FetchFailed", "could not download subscription")
			return
		}
	}
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	validate := catalog.RefreshOptions{Validate: compiler.ValidateSource}
	var id int64
	var err error
	if source.URL != nil {
		id, _, err = s.store.CreateSubscription(ctx, source, downloaded, validate)
	} else {
		id, _, err = s.store.CreateLocalYAML(ctx, source.Name, input.Content, validate)
	}
	if err != nil {
		sourceError(w, err, "subscription or local YAML is unusable")
		return
	}
	s.respondProfile(ctx, w, id)
}

type profileYAMLView struct {
	Content  []byte `json:"content"`
	Revision string `json:"revision"`
}

// unreachableRules counts the rules of a source text that never match; none
// when it cannot be read.
func unreachableRules(content []byte) int {
	sub, _ := catalog.ParseSubscription(content)
	return policy.Unreachable(sub.Rules)
}

// profileYAML serves POST /v1/profiles/yaml: the source text of a local YAML
// profile, and the revision that saving an edit of it names.
func (s *Server) profileYAML(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok {
		return
	}
	source, err := s.store.ReadSource(r.Context(), int64(id))
	if err == nil && source.Kind != "local_yaml" {
		err = catalog.ErrNotFound
	}
	if err != nil {
		editError(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		profileYAMLView
		UnreachableRules int `json:"unreachableRules"`
	}{profileYAMLView{source.Text, source.Revision}, unreachableRules(source.Text)})
}

// saveProfileYAML serves POST /v1/profiles/yaml/save. An edit of a text that
// was replaced meanwhile is refused, and so is one that does not import; its
// author is told why.
func (s *Server) saveProfileYAML(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfileRequest
		profileYAMLView
	}
	if !readJSON(w, r, &req, int64(base64JSONLimit(MaxSourceBytes))) {
		return
	}
	if req.ProfileID <= 0 || req.Revision == "" {
		fail(w, http.StatusBadRequest, "InvalidRequest", "profileId and revision are required")
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	_, err := s.store.ReplaceLocalYAML(r.Context(), int64(req.ProfileID), req.Revision, req.Content, catalog.RefreshOptions{Validate: compiler.ValidateSource})
	switch {
	case err == nil:
		respond(w, http.StatusOK, struct {
			UnreachableRules int `json:"unreachableRules"`
		}{unreachableRules(req.Content)})
	case errors.Is(err, catalog.ErrSourceChanged):
		fail(w, http.StatusConflict, "SourceChanged", "the source was changed elsewhere")
	case errors.Is(err, catalog.ErrSourceRejected) && r.Context().Err() == nil:
		fail(w, http.StatusUnprocessableEntity, "InvalidSource", strings.TrimPrefix(err.Error(), catalog.ErrSourceRejected.Error()+": "))
	default:
		transportError(w, err)
	}
}

// sourceError answers a failed first import: 422 only when the content is
// at fault, never for storage.
func sourceError(w http.ResponseWriter, err error, message string) {
	if errors.Is(err, catalog.ErrSourceRejected) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		fail(w, http.StatusUnprocessableEntity, "SourceRejected", message)
		return
	}
	transportError(w, err)
}

// respondProfile answers 201 with the profile just created.
func (s *Server) respondProfile(ctx context.Context, w http.ResponseWriter, id int64) {
	snap, err := s.store.Snapshot(ctx, id)
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusCreated, profileView(snap.Profile))
}

type refreshView struct {
	ProfileID ID  `json:"profileId"`
	Matched   int `json:"matched"`
	Inserted  int `json:"inserted"`
	Stale     int `json:"stale"`
	Deleted   int `json:"deleted"`
	Warnings  int `json:"warningCount"`
	// ReviewCount nodes wait for the user to confirm them (待确认).
	ReviewCount   int  `json:"reviewCount"`
	ReviewNodeIDs []ID `json:"reviewNodeIds"`
}

func (s *Server) refreshProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok {
		return
	}
	refreshed, err := s.Refresh(r.Context(), int64(id), nil)
	if err != nil {
		switch {
		case errors.As(err, new(*recoveryError)): // joined to what the refresh failed with
			transportError(w, err)
		case errors.Is(err, catalog.ErrRefreshProxyUnavailable):
			fail(w, http.StatusConflict, "RefreshProxyUnavailable", "the subscription requires an active update proxy")
		case errors.Is(err, catalog.ErrStaleEpoch):
			fail(w, http.StatusConflict, "StaleEpoch", "catalog was restored")
		case errors.Is(err, catalog.ErrSuperseded):
			fail(w, http.StatusConflict, "Superseded", "a newer request was accepted")
		case errors.Is(err, catalog.ErrSourceChanged):
			fail(w, http.StatusConflict, "SourceChanged", "subscription changed during refresh")
		case errors.Is(err, catalog.ErrRevisionConflict):
			fail(w, http.StatusConflict, "RevisionConflict", "catalog changed during refresh")
		case errors.Is(err, catalog.ErrNotFound):
			fail(w, http.StatusNotFound, "NotFound", "profile does not exist")
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			transportError(w, err)
		case errors.Is(err, catalog.ErrFetchFailed) || errors.Is(err, catalog.ErrSourceRejected):
			fail(w, http.StatusUnprocessableEntity, "RefreshFailed", "subscription download, parsing or validation failed")
		default:
			transportError(w, err)
		}
		return
	}
	review := make([]ID, 0, len(refreshed.ReviewNodeIDs))
	for _, n := range refreshed.ReviewNodeIDs {
		review = append(review, ID(n))
	}
	respond(w, http.StatusOK, refreshView{id, len(refreshed.Matched), len(refreshed.Inserted), len(refreshed.Stale),
		len(refreshed.Deletes), len(refreshed.Warnings), len(review), review})
}

func readProfile(w http.ResponseWriter, r *http.Request) (ID, bool) {
	var input ProfileRequest
	if !readJSON(w, r, &input, maxJSON) {
		return 0, false
	}
	if input.ProfileID <= 0 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "profileId must be a positive decimal string")
		return 0, false
	}
	return input.ProfileID, true
}

type previewNode struct {
	ID   *ID    `json:"id,omitempty"`
	Name string `json:"name"`
	// The fields of knownPlace, left out while nothing is known. Both
	// coordinates come with a city: 0 is one of them on the equator.
	Country string   `json:"country,omitempty"`
	City    string   `json:"city,omitempty"`
	Lat     *float64 `json:"lat,omitempty"`
	Lon     *float64 `json:"lon,omitempty"`
}

type previewView struct {
	PolicyGroups       []compiler.PolicyGroup              `json:"policyGroups,omitempty"`
	Primary            string                              `json:"primary,omitempty"`
	PrimaryGroup       string                              `json:"primaryGroup,omitempty"`
	PrimaryGroupStatus string                              `json:"primaryGroupStatus,omitempty"`
	ProfileID          ID                                  `json:"profileId"`
	CatalogEpoch       ID                                  `json:"catalogEpoch"`
	PlanID             string                              `json:"planId"`
	Nodes              []previewNode                       `json:"nodes"`
	Groups             []string                            `json:"groups"`
	RuleCount          int                                 `json:"ruleCount"`
	Selections         map[string]compiler.SelectionIntent `json:"selections"`
	StaleSelections    []compiler.StaleSelection           `json:"staleSelections"`
	XrayRequired       bool                                `json:"xrayRequired"`
	Warnings           []catalog.Issue                     `json:"warnings"`
	ChainDNS           []compiler.ChainDNSEntry            `json:"chainDns"`
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	id, ok := readProfile(w, r)
	if !ok {
		return
	}
	result, epoch, ok := s.compileProfile(w, r, id)
	if !ok {
		return
	}
	nodes := make([]previewNode, 0, len(result.Nodes))
	for _, name := range result.Nodes {
		n := previewNode{Name: name}
		if id, ok := result.NodeIDByName[name]; ok {
			wire := ID(id)
			n.ID = &wire
			p := s.knownPlace(r.Context(), id)
			n.Country, n.City = p.Country, p.City
			if p.City != "" {
				n.Lat, n.Lon = &p.Lat, &p.Lon
			}
		}
		nodes = append(nodes, n)
	}
	respond(w, http.StatusOK, previewView{
		ProfileID: id, CatalogEpoch: ID(epoch), PlanID: *result.PlanID, Nodes: nodes, Groups: result.Groups,
		RuleCount: len(result.Rules), Selections: result.Selections, StaleSelections: result.StaleSelections, XrayRequired: len(result.XrayRunIDs) > 0, Warnings: result.Warnings,
		PolicyGroups: result.PolicyGroups(), Primary: result.ControlGroup(),
		PrimaryGroup: result.PrimaryGroup, PrimaryGroupStatus: result.PrimaryGroupStatus, ChainDNS: result.ChainDNS,
	})
}

func base64JSONLimit(payload int) int {
	return ((payload+2)/3)*4 + maxJSON
}

func (s *Server) compileProfile(w http.ResponseWriter, r *http.Request, id ID) (compiler.Result, int64, bool) {
	return s.compileProfileWith(w, r, id, nil)
}

// compileProfileWith is compileProfile with the edit of preferences.compile.
func (s *Server) compileProfileWith(w http.ResponseWriter, r *http.Request, id ID, edit func(*catalog.Snapshot)) (compiler.Result, int64, bool) {
	result, epoch, ok := s.runCompile(w, r, id, edit)
	if ok && (result.Error != nil || result.PlanID == nil) {
		code := "CompileRejected"
		if len(result.EngineIssues) > 0 {
			code = result.EngineIssues[0].Code
		}
		fail(w, http.StatusUnprocessableEntity, code, "profile could not produce a usable plan")
		return compiler.Result{}, 0, false
	}
	return result, epoch, ok
}

// runCompile is compileProfileWith whose result may be a rejection.
func (s *Server) runCompile(w http.ResponseWriter, r *http.Request, id ID, edit func(*catalog.Snapshot)) (compiler.Result, int64, bool) {
	ctx := r.Context()
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return compiler.Result{}, 0, false
	}
	defer s.release()
	epoch, err := s.store.Epoch(ctx)
	if err != nil {
		transportError(w, err)
		return compiler.Result{}, 0, false
	}
	result, err := s.settings.snapshot().compile(ctx, s.store, int64(id), edit)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			fail(w, http.StatusNotFound, "NotFound", "profile does not exist")
			return compiler.Result{}, 0, false
		}
		transportError(w, err)
		return compiler.Result{}, 0, false
	}
	return result, epoch, true
}
