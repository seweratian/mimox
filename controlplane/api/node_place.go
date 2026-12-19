package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"strings"
)

// nodePlace is where the user put a node on the map. Without a city it is
// the centre of its country.
type nodePlace struct {
	Country string  `json:"country"`
	City    string  `json:"city,omitempty"`
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
}

func (p nodePlace) valid() bool {
	return validCountryCode(p.Country) == p.Country && p.Country != "" &&
		(p == nodePlace{Country: p.Country} || validPlace(p.City, p.Lat, p.Lon))
}

// knownPlace is where a node is as far as it is known and not just guessed:
// set by the user, else seen by an exit probe of the node as it is.
func (s *Server) knownPlace(ctx context.Context, id int64) nodePlace {
	if p, ok := s.settings.snapshot().managed.NodePlaces[ID(id)]; ok {
		return p
	}
	s.nodeLocs.mu.Lock()
	s.loadNodeLocationsLocked()
	e := s.nodeLocs.entries[strconv.FormatInt(id, 10)]
	s.nodeLocs.mu.Unlock()
	if e.Source != "exit" {
		return nodePlace{}
	}
	if n, err := s.store.Node(ctx, id); err != nil || nodeSpecKey(n.Node) != e.Spec {
		return nodePlace{}
	}
	return nodePlace{Country: e.Country, City: e.City, Lat: e.Lat, Lon: e.Lon}
}

// setNodePlace serves POST /v1/nodes/place: puts a node on the map by hand,
// or with no place leaves it to what MimoX finds out.
func (s *Server) setNodePlace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NodeID ID         `json:"nodeId"`
		Place  *nodePlace `json:"place"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req.Place != nil {
		req.Place.City = strings.TrimSpace(req.Place.City)
	}
	if req.NodeID <= 0 || req.Place != nil && !req.Place.valid() {
		invalidEdit(w, "nodeId and a country, with a city and its coordinates or without, are required")
		return
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	if s.restorePending(w) {
		return
	}
	if _, err := s.store.Node(r.Context(), int64(req.NodeID)); err != nil {
		editError(w, err)
		return
	}
	places := map[ID]nodePlace{}
	maps.Copy(places, s.settings.snapshot().managed.NodePlaces)
	if req.Place == nil {
		delete(places, req.NodeID)
	} else {
		places[req.NodeID] = *req.Place
	}
	encoded, err := json.Marshal(places)
	if err == nil {
		_, err = s.patchManaged(map[string]json.RawMessage{"nodePlaces": encoded})
	}
	if err != nil {
		transportError(w, err)
		return
	}
	respond(w, http.StatusOK, struct{}{})
}
