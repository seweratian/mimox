package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/policy"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	maxNodeLocationEntries = 4096
	maxNodeLocationBytes   = 1 << 20
	// locationStaleAfter is how long a result is trusted: the provider can move
	// the exit or the server while the node stays the same.
	locationStaleAfter = 7 * 24 * time.Hour
)

type exitProber interface {
	ProbeExit(context.Context, compiler.Result, string, int) (session.ExitLocation, error)
}

type cachedNodeLocation struct {
	Country   string `json:"country"`
	ExitIP    string `json:"exitIp,omitempty"`
	Colo      string `json:"colo,omitempty"` // Cloudflare data centre (IATA) of an exit probe
	// City, Lat and Lon are where a database puts the exit IP; all empty
	// when it does not say.
	City      string  `json:"city,omitempty"`
	Lat       float64 `json:"lat,omitempty"`
	Lon       float64 `json:"lon,omitempty"`
	Source    string  `json:"source"`    // "exit" or "geoip"
	Spec      string  `json:"spec"`      // nodeSpecKey when it was looked up
	CheckedAt int64   `json:"checkedAt"` // unix ms
}

// view is the entry as clients read it.
func (e cachedNodeLocation) view() map[string]any {
	v := map[string]any{"country": e.Country, "source": e.Source, "checkedAt": ID(e.CheckedAt), "stale": e.stale(),
		"exitIp": e.ExitIP, "colo": e.Colo}
	if e.City != "" {
		v["city"], v["lat"], v["lon"] = e.City, e.Lat, e.Lon
	}
	return v
}

// validPlace reports whether city can name a place on a map at lat, lon.
// 0,0 is what a database without an answer gives.
func validPlace(city string, lat, lon float64) bool {
	return city != "" && utf8.RuneCountInString(city) <= 64 && utf8.ValidString(city) && strings.IndexFunc(city, unicode.IsControl) < 0 &&
		math.Abs(lat) <= 90 && math.Abs(lon) <= 180 && (lat != 0 || lon != 0)
}

// stale reports a result too old to answer for a new one; it still beats no
// answer, so it keeps being shown.
func (e cachedNodeLocation) stale() bool {
	return time.Since(time.UnixMilli(e.CheckedAt)) > locationStaleAfter
}

type nodeLocationCache struct {
	mu      sync.Mutex
	loaded  bool
	entries map[string]cachedNodeLocation
}

func (s *Server) nodeLocationPath() string {
	if s.store == nil || s.store.DataDir() == "" {
		return ""
	}
	return filepath.Join(s.store.DataDir(), "node_locations.json")
}

func (s *Server) loadNodeLocationsLocked() {
	if s.nodeLocs.loaded {
		return
	}
	s.nodeLocs.loaded = true
	s.nodeLocs.entries = map[string]cachedNodeLocation{}
	path := s.nodeLocationPath()
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxNodeLocationBytes {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var disk map[string]cachedNodeLocation
	if json.Unmarshal(data, &disk) != nil {
		return
	}
	for k, v := range disk {
		if len(s.nodeLocs.entries) >= maxNodeLocationEntries {
			break
		}
		v.Country = validCountryCode(v.Country)
		if v.Country == "" || (v.Source != "exit" && v.Source != "geoip") {
			continue
		}
		if v.ExitIP != "" {
			if addr, err := netip.ParseAddr(v.ExitIP); err == nil {
				v.ExitIP = addr.Unmap().String()
			} else {
				v.ExitIP = ""
			}
		}
		if !validPlace(v.City, v.Lat, v.Lon) {
			v.City, v.Lat, v.Lon = "", 0, 0
		}
		s.nodeLocs.entries[k] = v
	}
}

func (s *Server) saveNodeLocationsLocked() {
	path := s.nodeLocationPath()
	if path == "" {
		return
	}
	data, err := json.Marshal(s.nodeLocs.entries)
	if err != nil || len(data) > maxNodeLocationBytes {
		return
	}
	_ = localhost.WritePrivate(path, data)
}

func (s *Server) getCachedNodeLocation(nodeID int64, spec string) (cachedNodeLocation, bool) {
	s.nodeLocs.mu.Lock()
	defer s.nodeLocs.mu.Unlock()
	s.loadNodeLocationsLocked()
	entry, ok := s.nodeLocs.entries[strconv.FormatInt(nodeID, 10)]
	if !ok || entry.Spec != spec {
		return cachedNodeLocation{}, false
	}
	return entry, true
}

func (s *Server) putCachedNodeLocation(nodeID int64, entry cachedNodeLocation) {
	entry.Country = validCountryCode(entry.Country)
	if entry.Country == "" || (entry.Source != "exit" && entry.Source != "geoip") {
		return
	}
	key := strconv.FormatInt(nodeID, 10)
	s.nodeLocs.mu.Lock()
	defer s.nodeLocs.mu.Unlock()
	s.loadNodeLocationsLocked()
	// Never downgrade a verified exit probe of the same spec to an offline geoip guess.
	if prev, ok := s.nodeLocs.entries[key]; ok && prev.Source == "exit" && entry.Source == "geoip" && prev.Spec == entry.Spec {
		return
	}
	if len(s.nodeLocs.entries) >= maxNodeLocationEntries {
		if _, exists := s.nodeLocs.entries[key]; !exists {
			s.dropOldestNodeLocationLocked()
		}
	}
	entry.CheckedAt = time.Now().UnixMilli()
	s.nodeLocs.entries[key] = entry
	s.saveNodeLocationsLocked()
}

// dropOldestNodeLocationLocked makes room for one entry. Those of deleted
// nodes are never renewed, so they end up the oldest.
func (s *Server) dropOldestNodeLocationLocked() {
	oldest, at := "", int64(math.MaxInt64)
	for k, v := range s.nodeLocs.entries {
		if v.CheckedAt < at {
			oldest, at = k, v.CheckedAt
		}
	}
	delete(s.nodeLocs.entries, oldest)
}

func validCountryCode(code string) string {
	u := strings.ToUpper(strings.TrimSpace(code))
	if len(u) == 2 && u[0] >= 'A' && u[0] <= 'Z' && u[1] >= 'A' && u[1] <= 'Z' && u != "XX" && u != "T1" {
		return u
	}
	return ""
}

// nodeSpecKey identifies what decides where a node exits: its server, account
// and transport, as a hash. A name or remark does not count. The summary of an
// Xray-only node leaves its transport out, so that one is hashed whole.
//
// A front proxy does not count either: with dialer-proxy the front only
// connects to this node, and this node connects to the site, so the exit is
// its own. The exception is a server address that means another machine from
// another front, such as a private one; a forced probe corrects that.
func nodeSpecKey(n catalog.Node) string {
	if n.MihomoSpec == nil && n.XrayOutbound != nil {
		hash, err := catalog.XrayHash(n.XrayOutbound)
		if err != nil {
			return ""
		}
		return hash
	}
	fp, err := catalog.FingerprintOf(policy.EffectiveSpec(n))
	if err != nil {
		return ""
	}
	return fp.Full
}

func (s *Server) nodeLocationsList(w http.ResponseWriter, r *http.Request) {
	s.nodeLocs.mu.Lock()
	s.loadNodeLocationsLocked()
	snapshot := make(map[string]cachedNodeLocation, len(s.nodeLocs.entries))
	for k, v := range s.nodeLocs.entries {
		snapshot[k] = v
	}
	s.nodeLocs.mu.Unlock()

	out := make(map[string]map[string]any, len(snapshot))
	for idStr, entry := range snapshot {
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if s.store != nil {
			n, err := s.store.Node(r.Context(), id)
			if err != nil {
				continue
			}
			if entry.Spec != nodeSpecKey(n.Node) {
				continue
			}
		}
		out[idStr] = entry.view()
	}
	respond(w, http.StatusOK, map[string]any{"locations": out})
}

func (s *Server) nodeLocationExit(w http.ResponseWriter, r *http.Request, nodeID ID, profileID *ID, proxyName string, refresh bool) {
	n, err := s.store.Node(r.Context(), int64(nodeID))
	if err != nil {
		editError(w, err)
		return
	}
	spec := nodeSpecKey(n.Node)
	answer := func(e cachedNodeLocation, cached bool) {
		v := e.view()
		v["nodeId"], v["cached"], v["ipFamily"] = nodeID, cached, ipFamily(e.ExitIP)
		respond(w, http.StatusOK, v)
	}
	if !refresh {
		if cached, ok := s.getCachedNodeLocation(int64(nodeID), spec); ok && cached.Source == "exit" && !cached.stale() {
			answer(cached, true)
			return
		}
	}
	prober, ok := s.runtime.(exitProber)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "ExitProbeUnsupported", "exit location probing is unavailable on this host")
		return
	}
	var targetProfile ID
	if profileID != nil && *profileID > 0 {
		targetProfile = *profileID
	} else if s.coordinator != nil {
		if snap, snapErr := s.coordinator.Inspect(r.Context()); snapErr == nil && snap.Active != nil && snap.Active.ProfileID > 0 {
			targetProfile = ID(snap.Active.ProfileID)
		}
	}
	if targetProfile <= 0 {
		fail(w, http.StatusBadRequest, "InvalidRequest", "profileId or active session is required for exit probing")
		return
	}
	result, _, ok := s.compileProfile(w, r, targetProfile)
	if !ok {
		return
	}
	name := strings.TrimSpace(proxyName)
	if id, ok := result.NodeIDByName[name]; !ok || id != int64(nodeID) {
		// No name, or one that is another node's by now: the ID decides.
		name = ""
		for compiledName, id := range result.NodeIDByName {
			if id == int64(nodeID) {
				name = compiledName
				break
			}
		}
	}
	if name == "" && n.Node.OwnerProfile == int64(targetProfile) {
		// An own node outside the library's picks: probe it alone.
		solo := int64(nodeID)
		if result, _, ok = s.compileProfileWith(w, r, targetProfile, func(snap *catalog.Snapshot) { snap.Profile.SoloNode = &solo }); !ok {
			return
		}
		for compiledName, id := range result.NodeIDByName {
			if id == int64(nodeID) {
				name = compiledName
				break
			}
		}
	}
	if name == "" {
		fail(w, http.StatusNotFound, "ProxyNotFound", "node is not present in the compiled profile")
		return
	}
	if !s.beginLookup(w) {
		return
	}
	defer s.dnsBusy.Add(-1)

	loc, err := prober.ProbeExit(r.Context(), result, name, 10000)
	if err != nil {
		fail(w, http.StatusBadGateway, "ExitProbeFailed", "could not probe node exit location")
		return
	}
	entry := cachedNodeLocation{Country: validCountryCode(loc.Country), Colo: validColo(loc.Colo), Source: "exit", Spec: spec, CheckedAt: time.Now().UnixMilli()}
	if addr, err := netip.ParseAddr(loc.IP); err == nil {
		addr = addr.Unmap()
		entry.ExitIP = addr.String()
		if entry.Country == "" {
			if status, db := s.geoFile(1, true); status.Valid {
				if looked, err := db.country(addr); err == nil {
					entry.Country = validCountryCode(looked)
				}
			}
		}
	}
	if city := strings.TrimSpace(loc.City); validPlace(city, loc.Lat, loc.Lon) {
		entry.City, entry.Lat, entry.Lon = city, loc.Lat, loc.Lon
	}
	s.putCachedNodeLocation(int64(nodeID), entry)
	answer(entry, false)
}

// validColo is the IATA code of a Cloudflare data centre, or "".
func validColo(code string) string {
	u := strings.ToUpper(strings.TrimSpace(code))
	if len(u) == 3 && strings.Trim(u, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		return u
	}
	return ""
}
