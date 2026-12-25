package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestDNSQueryNameIsNontransitionalWithStrictUnderscoreLabels(t *testing.T) {
	for _, c := range []struct{ name, qtype, want string }{
		{"example.com", "A", "example.com"},
		{"Example.COM.", "AAAA", "example.com"},
		{"münchen.de", "A", "xn--mnchen-3ya.de"},
		{"faß.de", "A", "xn--fa-hia.de"}, // nontransitional: ß stays
		{"例子。测试", "A", "xn--fsqu00a.xn--0zwm56d"},
		{"例子．测试．", "A", "xn--fsqu00a.xn--0zwm56d"},
		{"_sip._tcp.example.com", "SRV", "_sip._tcp.example.com"},
		{"_SIP._TCP.Example.com", "SRV", "_sip._tcp.example.com"},
		{"_dmarc.example.com", "TXT", "_dmarc.example.com"},
		{"_smtp._tls.example.com", "TXT", "_smtp._tls.example.com"},
		{"_acme-challenge.例子.com", "TXT", "_acme-challenge.xn--fsqu00a.com"},
	} {
		got, err := dnsQueryName(c.name, c.qtype)
		if err != nil || got != c.want {
			t.Errorf("dnsQueryName(%q, %s) = %q, %v; want %q", c.name, c.qtype, got, err, c.want)
		}
	}
	for _, c := range []struct{ name, qtype string }{
		{"", "A"},
		{".", "A"},
		{"_sip._tcp.example.com", "A"},   // A never admits an underscore
		{"_dmarc.example.com", "AAAA"},   // nor AAAA
		{"host_name.example.com", "TXT"}, // only leading labels
		{"_a._b._c.example.com", "SRV"},  // at most _service._proto
		{"_sip_x.example.com", "SRV"},    // SRV labels take no inner underscore
		{"_sip-.example.com", "SRV"},     // nor a trailing hyphen
		{"_dmarc", "TXT"},                // a host must follow
		{"_dmärc.example.com", "TXT"},    // strictly ASCII
		{"xn--zz.example.com", "A"},      // invalid punycode
		{"xn--a.example.com", "A"},
		{"a\u200db.example.com", "A"}, // joiner outside a joining context
		{"\u05d0a.example.com", "A"},  // Bidi rule: RTL label with LTR letter
		{"a..example.com", "A"},       // empty label
		{"example.com..", "A"},        // one root dot only
		{strings.Repeat("a", 64) + ".com", "A"},
		{"exa mple.com", "A"},
	} {
		if got, err := dnsQueryName(c.name, c.qtype); err == nil {
			t.Errorf("dnsQueryName(%q, %s) = %q, want a rejection", c.name, c.qtype, got)
		}
	}
}

type diagnosticsStub struct {
	probeStub
	rules func(context.Context, string) ([]session.RuleInfo, error)
	dns   func(context.Context, string, string, string) (session.DNSResult, error)
}

func (s diagnosticsStub) Rules(ctx context.Context, id string) ([]session.RuleInfo, error) {
	return s.rules(ctx, id)
}
func (s diagnosticsStub) RuleProviders(context.Context, string) ([]session.RuleProvider, error) {
	return []session.RuleProvider{{Name: "gfw", VehicleType: "http", RuleCount: 3}}, nil
}
func (s diagnosticsStub) UpdateRuleProvider(_ context.Context, _, name string) error {
	return map[string]error{"gone": session.ErrProviderNotFound, "slow": session.ErrUpdateInFlight, "down": errors.New("dial 10.9.8.7")}[name]
}
func (s diagnosticsStub) ProviderMembers(context.Context) (map[string][]string, error) {
	return map[string][]string{"b": {"HK", "US"}, "a": {"HK"}}, nil
}
func (s diagnosticsStub) ProviderSource(_, name string) (catalog.Config, []byte, error) {
	if name != "a" {
		return nil, nil, session.ErrProviderNotFound
	}
	return catalog.Config{"type": "http"}, []byte("proxies:\n  - {name: HK, type: socks5, server: hk.example, port: 1080}\n"), nil
}
func (s diagnosticsStub) DNSQuery(ctx context.Context, id, name, qtype string) (session.DNSResult, error) {
	return s.dns(ctx, id, name, qtype)
}

func TestSessionRulesAndDNSQueryRoutes(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Fixture", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	request := session.Request{ClientID: "diag", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	ready := getTerminal(t, srv, request)
	if ready.Active == nil {
		t.Fatalf("session did not start: %+v", ready)
	}

	stub := diagnosticsStub{
		rules: func(_ context.Context, id string) ([]session.RuleInfo, error) {
			return []session.RuleInfo{{Index: 0, Type: "Match", Proxy: "Main", Size: -1}}, nil
		},
	}
	var asked []string
	var mu sync.Mutex
	stub.dns = func(_ context.Context, id, name, qtype string) (session.DNSResult, error) {
		mu.Lock()
		asked = append(asked, name+"/"+qtype)
		mu.Unlock()
		if id != ready.Active.ID {
			t.Errorf("query sent to %s", id)
		}
		return session.DNSResult{Rcode: 0, Answer: []session.DNSRecord{{Name: name + ".", Type: 1, TTL: 60, Data: "192.0.2.1"}}}, nil
	}
	srv.runtime = stub

	var rules struct {
		DeploymentID string             `json:"deploymentId"`
		Rules        []session.RuleInfo `json:"rules"`
	}
	call(t, srv, http.MethodGet, "/v1/session/rules", nil, http.StatusOK, &rules)
	if rules.DeploymentID != ready.Active.ID || len(rules.Rules) != 1 || rules.Rules[0].Proxy != "Main" {
		t.Fatalf("rules = %+v", rules)
	}

	var sets struct {
		Providers []map[string]any `json:"providers"`
	}
	call(t, srv, http.MethodGet, "/v1/session/rule-providers", nil, http.StatusOK, &sets)
	if len(sets.Providers) != 1 || sets.Providers[0]["name"] != "gfw" || sets.Providers[0]["updatedAt"] != nil {
		t.Fatalf("rule providers = %+v", sets)
	}
	for name, want := range map[string]struct {
		status int
		code   string
	}{"gfw": {200, ""}, "": {400, "InvalidRequest"}, "gone": {404, "ProviderNotFound"}, "slow": {409, "ProviderUpdateRunning"}, "down": {502, "RuntimeQueryFailed"}} {
		var got Error
		body := call(t, srv, http.MethodPost, "/v1/session/rule-providers/update", map[string]string{"name": name}, want.status, &got)
		if got.Code != want.code || strings.Contains(string(body), "10.9.8.7") {
			t.Errorf("update %q = %s", name, body)
		}
	}

	// A node a provider loaded says so, and is copied into the library.
	var live struct {
		Providers map[string]string `json:"providers"`
	}
	call(t, srv, http.MethodGet, "/v1/session/proxies", nil, http.StatusOK, &live)
	if !maps.Equal(live.Providers, map[string]string{"HK": "a", "US": "b"}) {
		t.Fatalf("nodes of providers = %v", live.Providers)
	}
	var copied struct{ LibraryID, NodeID ID }
	for range 2 { // the second finds the first
		call(t, srv, http.MethodPost, "/v1/library/provider-node", map[string]string{"provider": "a", "name": "HK"}, http.StatusOK, &copied)
	}
	library, err := store.Detail(t.Context(), int64(copied.LibraryID))
	if err != nil || len(library.Nodes) != 1 || library.Nodes[0].ID != int64(copied.NodeID) || library.Nodes[0].Name != "HK" {
		t.Fatalf("library = %+v, %v", library.Nodes, err)
	}
	for _, c := range []struct {
		provider, name string
		status         int
		code           string
	}{{"gone", "HK", 404, "ProviderNotFound"}, {"a", "gone", 422, "ProviderNodeRefused"}} {
		var got Error
		call(t, srv, http.MethodPost, "/v1/library/provider-node", map[string]string{"provider": c.provider, "name": c.name}, c.status, &got)
		if got.Code != c.code {
			t.Errorf("copy %q of %q = %+v", c.name, c.provider, got)
		}
	}

	var answer map[string]any
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "münchen.de"}, http.StatusOK, &answer)
	if answer["name"] != "xn--mnchen-3ya.de" || answer["type"] != "A" || answer["status"] != "ok" || len(answer["answer"].([]any)) != 1 {
		t.Fatalf("answer = %v", answer)
	}
	var reject Error
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "_sip._tcp.example.com", "type": "A"}, http.StatusBadRequest, &reject)
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com", "type": "ANY"}, http.StatusBadRequest, &reject)
	if reject.Code != "InvalidQueryType" || len(asked) != 1 {
		t.Fatalf("an invalid query reached the engine: %v %v", reject, asked)
	}

	// The exact disabled message becomes a 200; any other failure keeps
	// its upstream text inside.
	stub.dns = func(context.Context, string, string, string) (session.DNSResult, error) {
		return session.DNSResult{}, session.ErrDNSDisabled
	}
	srv.runtime = stub
	var disabled struct {
		DNSDisabled bool   `json:"dnsDisabled"`
		Status      string `json:"status"`
	}
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusOK, &disabled)
	if !disabled.DNSDisabled || disabled.Status != "dns_disabled" {
		t.Fatalf("disabled = %+v", disabled)
	}
	stub.dns = func(context.Context, string, string, string) (session.DNSResult, error) {
		return session.DNSResult{}, errors.New("dial udp 10.9.8.7:53 secret-upstream")
	}
	srv.runtime = stub
	body := call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusBadGateway, &reject)
	if strings.Contains(string(body), "10.9.8.7") || strings.Contains(string(body), "secret") {
		t.Fatalf("upstream detail leaked: %s", body)
	}
	stub.dns = func(ctx context.Context, _, _, _ string) (session.DNSResult, error) {
		<-ctx.Done()
		return session.DNSResult{}, ctx.Err()
	}
	srv.runtime = stub
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusGatewayTimeout, &reject)

	// Two queries run at once; a third is turned away.
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	stub.dns = func(context.Context, string, string, string) (session.DNSResult, error) {
		started <- struct{}{}
		<-release
		return session.DNSResult{}, nil
	}
	srv.runtime = stub
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusOK, nil)
		})
	}
	<-started
	<-started
	body = call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusTooManyRequests, &reject)
	if reject.Code != "TooManyQueries" {
		t.Fatalf("third query = %s", body)
	}
	close(release)
	wg.Wait()
	var ok json.RawMessage
	stub.dns = func(context.Context, string, string, string) (session.DNSResult, error) {
		return session.DNSResult{}, nil
	}
	srv.runtime = stub
	call(t, srv, http.MethodPost, "/v1/session/dns/query", map[string]string{"name": "example.com"}, http.StatusOK, &ok)
}
