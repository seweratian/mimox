package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

const (
	maxNodeLocationEntries = 4096
	maxNodeLocationBytes   = 1 << 20
)

type exitProber interface {
	ProbeExit(context.Context, compiler.Result, string, int) (country, exitIP, colo string, err error)
}

type cachedNodeLocation struct {
	Country  string `json:"country"`
	ExitIP   string `json:"exitIp,omitempty"`
	Colo     string `json:"colo,omitempty"` // Cloudflare data centre (IATA) of an exit probe
	Source   string `json:"source"`         // "exit" or "geoip"
	Endpoint string `json:"endpoint,omitempty"`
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

func (s *Server) getCachedNodeLocation(nodeID int64, endpoint string) (cachedNodeLocation, bool) {
	s.nodeLocs.mu.Lock()
	defer s.nodeLocs.mu.Unlock()
	s.loadNodeLocationsLocked()
	entry, ok := s.nodeLocs.entries[strconv.FormatInt(nodeID, 10)]
	if !ok {
		return cachedNodeLocation{}, false
	}
	if endpoint != "" && entry.Endpoint != "" && entry.Endpoint != endpoint {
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
	// Never downgrade a verified exit probe for the same endpoint to an offline geoip guess.
	if prev, ok := s.nodeLocs.entries[key]; ok && prev.Source == "exit" && entry.Source == "geoip" && prev.Endpoint == entry.Endpoint {
		return
	}
	if len(s.nodeLocs.entries) >= maxNodeLocationEntries {
		if _, exists := s.nodeLocs.entries[key]; !exists {
			return
		}
	}
	s.nodeLocs.entries[key] = entry
	s.saveNodeLocationsLocked()
}

func validCountryCode(code string) string {
	u := strings.ToUpper(strings.TrimSpace(code))
	if len(u) == 2 && u[0] >= 'A' && u[0] <= 'Z' && u[1] >= 'A' && u[1] <= 'Z' && u != "XX" && u != "T1" {
		return u
	}
	return ""
}

func nodeEndpointKey(n catalog.Node) string {
	host := strings.ToLower(strings.TrimSpace(nodeHost(n)))
	if host == "" {
		return ""
	}
	var port any
	if p, ok := n.UserPatch["port"]; ok && p != nil {
		port = p
	} else if p, ok := n.MihomoSpec["port"]; ok && p != nil {
		port = p
	} else if settings, ok := n.XrayOutbound["settings"].(map[string]any); ok {
		for _, key := range []string{"vnext", "servers"} {
			if list, ok := settings[key].([]any); ok && len(list) > 0 {
				if first, ok := list[0].(map[string]any); ok && first["port"] != nil {
					port = first["port"]
					break
				}
			}
		}
	}
	if port == nil {
		return host
	}
	return fmt.Sprintf("%s:%v", host, port)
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
			ep := nodeEndpointKey(n.Node)
			if ep != "" && entry.Endpoint != "" && entry.Endpoint != ep {
				continue
			}
		}
		item := map[string]any{
			"country": entry.Country,
			"source":  entry.Source,
		}
		if entry.ExitIP != "" {
			item["exitIp"] = entry.ExitIP
		}
		if entry.Colo != "" {
			item["colo"] = entry.Colo
		}
		out[idStr] = item
	}
	respond(w, http.StatusOK, map[string]any{"locations": out})
}

func (s *Server) nodeLocationExit(w http.ResponseWriter, r *http.Request, nodeID ID, profileID *ID, proxyName string, refresh bool) {
	n, err := s.store.Node(r.Context(), int64(nodeID))
	if err != nil {
		editError(w, err)
		return
	}
	ep := nodeEndpointKey(n.Node)
	if !refresh {
		if cached, ok := s.getCachedNodeLocation(int64(nodeID), ep); ok && cached.Source == "exit" {
			respond(w, http.StatusOK, map[string]any{
				"nodeId":   nodeID,
				"country":  cached.Country,
				"exitIp":   cached.ExitIP,
				"colo":     cached.Colo,
				"source":   "exit",
				"cached":   true,
				"ipFamily": ipFamily(cached.ExitIP),
			})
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
	if name == "" || result.ProxySpec(name) == nil {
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
		if result, _, ok = s.compileProfileSolo(w, r, targetProfile, &solo); !ok {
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

	country, exitIP, colo, err := prober.ProbeExit(r.Context(), result, name, 10000)
	if err != nil {
		fail(w, http.StatusBadGateway, "ExitProbeFailed", "could not probe node exit location")
		return
	}
	country = validCountryCode(country)
	if exitIP != "" {
		if addr, parseErr := netip.ParseAddr(exitIP); parseErr == nil {
			exitIP = addr.Unmap().String()
			if country == "" {
				if status, db := s.geoFile(1, true); status.Valid {
					if looked, geoErr := db.country(addr); geoErr == nil {
						country = validCountryCode(looked)
					}
				}
			}
		} else {
			exitIP = ""
		}
	}
	if country != "" {
		s.putCachedNodeLocation(int64(nodeID), cachedNodeLocation{
			Country:  country,
			ExitIP:   exitIP,
			Colo:     colo,
			Source:   "exit",
			Endpoint: ep,
		})
	}
	respond(w, http.StatusOK, map[string]any{
		"nodeId":   nodeID,
		"country":  country,
		"exitIp":   exitIP,
		"colo":     colo,
		"source":   "exit",
		"cached":   false,
		"ipFamily": ipFamily(exitIP),
	})
}
