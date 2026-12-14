package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func nodeHost(n catalog.Node) string {
	if h, ok := n.UserPatch["server"].(string); ok {
		return h
	}
	if h, ok := n.MihomoSpec["server"].(string); ok {
		return h
	}
	settings, _ := n.XrayOutbound["settings"].(map[string]any)
	for _, key := range []string{"vnext", "servers"} {
		list, _ := settings[key].([]any)
		if len(list) > 0 {
			first, _ := list[0].(map[string]any)
			host, _ := first["address"].(string)
			return host
		}
	}
	return ""
}
func ipFamily(host string) string {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	if addr.Unmap().Is4() {
		return "v4"
	}
	return "v6"
}

func publicDomain(host string) bool {
	if ipFamily(host) != "" || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".local", ".lan", ".internal", ".localhost", ".home.arpa", ".onion", ".invalid", ".test", ".example", ".arpa"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// No requests are made to the node. Only explicit probes of a stored public
// hostname query this fixed resolver, never a URL from an imported profile.
func doh(ctx context.Context, host string) []netip.Addr {
	if !publicDomain(host) {
		return nil
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var ips []netip.Addr
	for _, kind := range []string{"A", "AAAA"} {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://dns.google/resolve?name="+url.QueryEscape(host)+"&type="+kind, nil)
		if err != nil {
			return nil
		}
		res, err := client.Do(req)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
		res.Body.Close()
		var msg struct {
			Status int
			Answer []struct {
				Type int
				Data string
			}
		}
		if err != nil || res.StatusCode != 200 || len(b) > 65536 || json.Unmarshal(b, &msg) != nil || msg.Status != 0 {
			continue
		}
		for _, answer := range msg.Answer {
			if answer.Type != 1 && answer.Type != 28 {
				continue
			}
			if addr, err := netip.ParseAddr(answer.Data); err == nil && publicIP(addr) {
				ips = append(ips, addr.Unmap())
			}
		}
	}
	return ips
}

var fakeRange = netip.MustParsePrefix("198.18.0.0/15")

func publicIP(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !fakeRange.Contains(a) && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// Distinct public answers may simply be CDN variation. A TUN fake address
// is not evidence of hijacking either. No persistent DNS changes are made.
func dnsVerdict(system, secure []netip.Addr) string {
	if len(secure) == 0 {
		return "inconclusive"
	}
	if len(system) == 0 {
		return "system_failed"
	}
	for _, a := range system {
		for _, b := range secure {
			if a.Unmap() == b.Unmap() {
				return "consistent"
			}
		}
	}
	for _, a := range system {
		if fakeRange.Contains(a.Unmap()) {
			return "fake_ip"
		}
	}
	for _, a := range system {
		if publicIP(a) {
			return "different"
		}
	}
	return "suspected_hijack"
}

func (s *Server) dnsGuard(w http.ResponseWriter, r *http.Request) {
	prefs := s.settings.snapshot().managed
	status := map[string]any{"status": "not_probed", "forced": prefs.DNSForce, "custom": prefs.DNS != nil}
	q := r.URL.Query()
	if !q.Has("probe") {
		respond(w, 200, status)
		return
	}
	text := q.Get("nodeId")
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != text || len(q["nodeId"]) != 1 || len(q["probe"]) != 1 || q.Get("probe") != "true" {
		invalidEdit(w, "expected nodeId and probe=true")
		return
	}
	n, err := s.store.Node(r.Context(), id)
	if err != nil {
		editError(w, err)
		return
	}
	host := strings.ToLower(nodeHost(n.Node))
	if ipFamily(host) != "" || !publicDomain(host) {
		status["status"] = "not_applicable"
		respond(w, 200, status)
		return
	}
	if !s.beginLookup(w) {
		return
	}
	defer s.dnsBusy.Add(-1)
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	// A stalled system resolver must not consume the DoH probe's budget.
	result := make(chan []netip.Addr, 1)
	go func() { result <- doh(ctx, host) }()
	system, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	secure := <-result
	status["status"] = dnsVerdict(system, secure)
	respond(w, 200, status)
}

func (s *Server) beginLookup(w http.ResponseWriter) bool {
	if s.dnsBusy.Add(1) > 4 {
		s.dnsBusy.Add(-1)
		fail(w, 429, "LookupBusy", "too many lookups")
		return false
	}
	return true
}
func (s *Server) nodeLocation(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.nodeLocationsList(w, r)
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST")
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "HTTP method is not supported by this route")
		return
	}
	var req struct {
		NodeID    ID     `json:"nodeId"`
		AllowDoH  bool   `json:"allowDoh"`
		Mode      string `json:"mode,omitempty"`
		ProfileID *ID    `json:"profileId,omitempty"`
		ProxyName string `json:"proxyName,omitempty"`
		Refresh   bool   `json:"refresh,omitempty"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.NodeID <= 0 {
		invalidEdit(w, "positive nodeId required")
		return
	}
	switch req.Mode {
	case "exit":
		s.nodeLocationExit(w, r, req.NodeID, req.ProfileID, req.ProxyName, req.Refresh)
		return
	case "", "geoip":
	default:
		invalidEdit(w, "mode must be geoip or exit")
		return
	}
	n, err := s.store.Node(r.Context(), int64(req.NodeID))
	if err != nil {
		editError(w, err)
		return
	}
	if !s.beginLookup(w) {
		return
	}
	defer s.dnsBusy.Add(-1)
	host := strings.ToLower(nodeHost(n.Node))
	addr, err := netip.ParseAddr(host)
	var addrs []netip.Addr
	if err == nil {
		if publicIP(addr) {
			addrs = []netip.Addr{addr}
		}
	} else if req.AllowDoH && publicDomain(host) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		addrs = doh(ctx, host)
	}
	if len(addrs) == 0 {
		respond(w, 200, map[string]any{"nodeId": req.NodeID, "country": "", "source": "geoip", "ipFamily": ipFamily(host)})
		return
	}
	status, db := s.geoFile(1, true)
	if !status.Valid {
		fail(w, 409, "GeoDataUnavailable", "valid GeoIP database required")
		return
	}
	code := ""
	for _, a := range addrs {
		addr = a
		code, err = db.country(addr)
		if err != nil {
			fail(w, 409, "GeoDataUnavailable", "invalid GeoIP record")
			return
		}
		if code != "" {
			break
		}
	}
	if code = validCountryCode(code); code != "" {
		s.putCachedNodeLocation(int64(req.NodeID), cachedNodeLocation{
			Country:  code,
			Source:   "geoip",
			Endpoint: nodeEndpointKey(n.Node),
		})
	}
	respond(w, 200, map[string]any{"nodeId": req.NodeID, "country": code, "source": "geoip", "ipFamily": ipFamily(addr.String())})
}
