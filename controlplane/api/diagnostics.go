package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// RuntimeDiagnostics reads the engine's live rules and providers, updates
// its rule sets and asks its resolver.
type RuntimeDiagnostics interface {
	Rules(ctx context.Context, deploymentID string) ([]session.RuleInfo, error)
	RuleProviders(ctx context.Context, deploymentID string) ([]session.RuleProvider, error)
	UpdateRuleProvider(ctx context.Context, deploymentID, name string) error
	// ProviderSource is a proxy provider and what it last loaded, for
	// catalog.ProviderNode.
	ProviderSource(deploymentID, name string) (catalog.Config, []byte, error)
	DNSQuery(ctx context.Context, deploymentID, name, qtype string) (session.DNSResult, error)
}

const (
	dnsQuerySlots  = 2
	dnsQueryBudget = 5 * time.Second
)

// dnsQueryIDNA is nontransitional UTS #46 lookup; MapForLookup already
// holds strict domain names, label validation and joiner checks.
var dnsQueryIDNA = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.BidiRule(), idna.VerifyDNSLength(true))

// Leading underscore labels, allowed only for the types that use them.
var (
	srvLabel = regexp.MustCompile(`^_[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	txtLabel = regexp.MustCompile(`^_[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9])?$`)
)

var dnsQueryTypes = map[string]bool{"A": true, "AAAA": true, "CNAME": true, "MX": true, "NS": true, "HTTPS": true, "SRV": true, "TXT": true}

var errDNSQueryName = errors.New("invalid domain name")

// dnsQueryName turns a user's domain into the ASCII name the engine is
// asked for. SRV takes up to two leading _service._proto labels and TXT a
// leading run of policy labels such as _dmarc; both need a host after
// them. No other type admits an underscore.
func dnsQueryName(name, qtype string) (string, error) {
	// One root dot may end the name, in any of the dots UTS #46 maps.
	for _, dot := range []string{".", "\uff0e", "\u3002", "\uff61"} {
		if root, ok := strings.CutSuffix(name, dot); ok {
			name = root
			break
		}
	}
	labels := strings.Split(name, ".")
	var prefix []string
	for len(labels) > 1 && strings.HasPrefix(labels[0], "_") {
		label := strings.ToLower(labels[0])
		switch {
		case qtype == "SRV" && len(prefix) < 2 && srvLabel.MatchString(label):
		case qtype == "TXT" && txtLabel.MatchString(label):
		default:
			return "", errDNSQueryName
		}
		prefix = append(prefix, label)
		labels = labels[1:]
	}
	host, err := dnsQueryIDNA.ToASCII(strings.Join(labels, "."))
	if err != nil {
		return "", errDNSQueryName
	}
	if host == "" {
		return "", errDNSQueryName
	}
	return strings.Join(append(prefix, host), "."), nil
}

func (s *Server) runtimeDiagnostics(w http.ResponseWriter, r *http.Request) (session.Snapshot, RuntimeDiagnostics, bool) {
	active, ok := s.runtimeActive(w, r)
	if !ok {
		return session.Snapshot{}, nil, false
	}
	diagnostics, ok := s.runtime.(RuntimeDiagnostics)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "RuntimeUnsupported", "rule and DNS queries are unavailable")
		return session.Snapshot{}, nil, false
	}
	return active, diagnostics, true
}

// sessionRules shows the rules the engine runs now; the user's rule
// library is edited elsewhere and never changes here.
func (s *Server) sessionRules(w http.ResponseWriter, r *http.Request) {
	active, diagnostics, ok := s.runtimeDiagnostics(w, r)
	if !ok {
		return
	}
	rules, err := diagnostics.Rules(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	if rules == nil {
		rules = []session.RuleInfo{}
	}
	respond(w, http.StatusOK, struct {
		DeploymentID string             `json:"deploymentId"`
		Rules        []session.RuleInfo `json:"rules"`
	}{active.Active.ID, rules})
}

func (s *Server) sessionRuleProviders(w http.ResponseWriter, r *http.Request) {
	active, diagnostics, ok := s.runtimeDiagnostics(w, r)
	if !ok {
		return
	}
	providers, err := diagnostics.RuleProviders(r.Context(), active.Active.ID)
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, struct {
		Providers []session.RuleProvider `json:"providers"`
	}{append([]session.RuleProvider{}, providers...)})
}

// updateRuleProvider fetches one rule set now. The engine keeps matching
// with the rules it has when the fetch fails.
func (s *Server) updateRuleProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req, 4<<10) {
		return
	}
	if req.Name == "" {
		fail(w, http.StatusBadRequest, "InvalidRequest", "name is required")
		return
	}
	active, diagnostics, ok := s.runtimeDiagnostics(w, r)
	if !ok {
		return
	}
	if s.runtimeResult(w, active, diagnostics.UpdateRuleProvider(r.Context(), active.Active.ID, req.Name)) {
		editResult(w, nil)
	}
}

func (s *Server) sessionDNSQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if !readJSON(w, r, &req, 4<<10) {
		return
	}
	qtype := strings.ToUpper(req.Type)
	if qtype == "" {
		qtype = "A"
	}
	if !dnsQueryTypes[qtype] {
		fail(w, http.StatusBadRequest, "InvalidQueryType", "unsupported DNS query type")
		return
	}
	name, err := dnsQueryName(req.Name, qtype)
	if err != nil {
		fail(w, http.StatusBadRequest, "InvalidDomain", "not a valid domain name for this query type")
		return
	}
	if s.dnsQueries.Add(1) > dnsQuerySlots {
		s.dnsQueries.Add(-1)
		fail(w, http.StatusTooManyRequests, "TooManyQueries", "two DNS queries are already running")
		return
	}
	defer s.dnsQueries.Add(-1)
	active, diagnostics, ok := s.runtimeDiagnostics(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dnsQueryBudget)
	defer cancel()
	res, err := diagnostics.DNSQuery(ctx, active.Active.ID, name, qtype)
	if errors.Is(err, session.ErrDNSDisabled) && s.coordinator.HasActiveDeployment(active.Active.ID, active.Generation) {
		respond(w, http.StatusOK, struct {
			DNSDisabled bool   `json:"dnsDisabled"`
			Status      string `json:"status"`
		}{true, "dns_disabled"})
		return
	}
	if !s.runtimeResult(w, active, err) {
		return
	}
	respond(w, http.StatusOK, struct {
		DeploymentID string `json:"deploymentId"`
		Name         string `json:"name"`
		Type         string `json:"type"`
		Status       string `json:"status"`
		session.DNSResult
	}{active.Active.ID, name, qtype, "ok", res})
}
