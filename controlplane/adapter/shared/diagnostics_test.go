package shared

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestRuleProvidersAreListedAndUpdated(t *testing.T) {
	var updated []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /providers/rules":
			w.Write([]byte(`{"providers":{"b/x":{"name":"b/x","vehicleType":"HTTP","ruleCount":7,"updatedAt":"2026-12-01T08:00:00Z"},"a":{"name":"a","vehicleType":"File","updatedAt":"0001-01-01T00:00:00Z"}}}`))
		case "PUT /providers/rules/b/x":
			updated = append(updated, r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		case "PUT /providers/rules/a":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c := Controller{client: server.Client(), base: server.URL}

	got, err := RuleProviders(t.Context(), c)
	want := []session.RuleProvider{{Name: "a", VehicleType: "file"}, {Name: "b/x", VehicleType: "http", RuleCount: 7, UpdatedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("rule providers = %+v, %v", got, err)
	}
	var flights Flights
	if err := UpdateRuleProvider(t.Context(), c, &flights, "dep", "b/x"); err != nil || !slices.Equal(updated, []string{"/providers/rules/b%2Fx"}) {
		t.Errorf("update = %v, asked for %v", err, updated)
	}
	if err := UpdateRuleProvider(t.Context(), c, &flights, "dep", "a"); err == nil || errors.Is(err, session.ErrProviderNotFound) {
		t.Errorf("a failed fetch = %v", err)
	}
	if err := UpdateRuleProvider(t.Context(), c, &flights, "dep", "gone"); !errors.Is(err, session.ErrProviderNotFound) {
		t.Errorf("an unknown provider = %v", err)
	}
}

func TestProviderSourceIsWhatTheEngineLoaded(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "mihomo.yaml")
	if err := errors.Join(
		os.WriteFile(filepath.Join(home, "a.yaml"), []byte("loaded"), 0o600),
		os.WriteFile(config, []byte(`proxy-providers:
  a: {type: http, path: ./a.yaml, override: {udp: true}}
  late: {type: http, path: ./late.yaml, payload: [{name: x}]}
  in: {type: inline, payload: [{name: x}]}
`), 0o600)); err != nil {
		t.Fatal(err)
	}
	d := session.Deployment{ConfigPath: config, WorkDir: home}
	for name, want := range map[string]string{"a": "loaded", "late": "", "in": ""} {
		provider, source, err := ProviderSource(d, name)
		if err != nil || string(source) != want || (source == nil) != (want == "") || provider["type"] == nil {
			t.Errorf("%s = %v, %q, %v", name, provider, source, err)
		}
	}
	if _, _, err := ProviderSource(d, "gone"); !errors.Is(err, session.ErrProviderNotFound) {
		t.Errorf("an unknown provider = %v", err)
	}
}

func TestControllerRulesAndDNSQuery(t *testing.T) {
	var dns func(w http.ResponseWriter, r *http.Request)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rules":
			w.Write([]byte(`{"rules":[{"index":0,"type":"GeoSite","payload":"cn","proxy":"DIRECT","size":42,"extra":{"disabled":true,"hitCount":3}},{"index":1,"type":"Match","payload":"","proxy":"Main","size":-1}]}`))
		case "/dns/query":
			dns(w, r)
		}
	}))
	defer server.Close()
	c := Controller{client: server.Client(), base: server.URL}

	rules, err := c.Rules(t.Context())
	if err != nil || len(rules) != 2 || rules[0] != (session.RuleInfo{Index: 0, Type: "GeoSite", Payload: "cn", Proxy: "DIRECT", Size: 42, Disabled: true, HitCount: 3}) || rules[1].Size != -1 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}

	dns = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "example.com" || r.URL.Query().Get("type") != "AAAA" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		w.Write([]byte(`{"Status":0,"Question":[],"Answer":[{"name":"example.com.","type":28,"TTL":30,"data":"2001:db8::1"}]}`))
	}
	res, err := c.DNSQuery(t.Context(), "example.com", "AAAA")
	if err != nil || res.Rcode != 0 || len(res.Answer) != 1 || res.Answer[0] != (session.DNSRecord{Name: "example.com.", Type: 28, TTL: 30, Data: "2001:db8::1"}) {
		t.Fatalf("answer = %+v, %v", res, err)
	}

	for _, c2 := range []struct {
		status int
		body   string
		want   func(error) bool
	}{
		{500, `{"message":"DNS section is disabled"}`, func(err error) bool { return errors.Is(err, session.ErrDNSDisabled) }},
		{500, `{"message":"dial 10.9.8.7:53: i/o timeout"}`, func(err error) bool {
			return errors.As(err, new(StatusError)) && !strings.Contains(err.Error(), "10.9.8.7")
		}},
		{200, `{"Status":0,"Answer":[{"data":"` + strings.Repeat("x", dnsQueryLimit) + `"}]}`, func(err error) bool { return err != nil }},
	} {
		dns = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c2.status)
			w.Write([]byte(c2.body))
		}
		if _, err := c.DNSQuery(t.Context(), "example.com", "A"); !c2.want(err) {
			t.Errorf("status %d %.40s: err = %v", c2.status, c2.body, err)
		}
	}
}
