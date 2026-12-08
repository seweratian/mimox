package api

import (
	"encoding/json"
	"maps"
	"net/http"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func (s *Server) managedSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settingsView(w, s.settings.snapshot().managed)
	case http.MethodPut:
		s.updateManagedSettings(w, r)
	default:
		w.Header().Set("Allow", "GET, PUT")
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method is not allowed for settings")
	}
}

func (s *Server) updateManagedSettings(w http.ResponseWriter, r *http.Request) {
	var patch map[string]json.RawMessage
	if !readJSON(w, r, &patch, maxJSON) {
		return
	}
	if patch == nil {
		invalidEdit(w, "settings must be a JSON object")
		return
	}
	known, err := settingsFields(compiler.DefaultManagedSettings())
	if err != nil {
		transportError(w, err)
		return
	}
	for key, val := range patch {
		if _, ok := known[key]; !ok {
			invalidEdit(w, "unknown managed settings field")
			return
		}
		if string(val) == "null" {
			switch key {
			case "lanUser", "lanPassword", "dns", "advanced":
			default:
				invalidEdit(w, "managed settings field cannot be null")
				return
			}
		}
	}
	if err := s.acquire(r.Context()); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()

	current := s.settings.snapshot()
	fields, err := settingsFields(current.managed)
	if err != nil {
		transportError(w, err)
		return
	}
	for key, val := range patch {
		fields[key] = val
	}
	raw := maps.Clone(current.raw)
	if raw == nil {
		raw = catalog.Config{}
	}
	raw["managed"] = fields
	next, err := decodePreferences(raw)
	if err != nil {
		invalidEdit(w, "invalid managed setting value or type")
		return
	}
	if err := s.settings.replace(next); err != nil {
		transportError(w, err)
		return
	}
	settingsView(w, next.managed)
}

func settingsFields(settings compiler.ManagedSettings) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func settingsView(w http.ResponseWriter, settings compiler.ManagedSettings) {
	fields, err := settingsFields(settings)
	if err != nil {
		transportError(w, err)
		return
	}
	delete(fields, "lanPassword")
	fields["hasLanPassword"] = json.RawMessage("false")
	if settings.LanPassword != nil && *settings.LanPassword != "" {
		fields["hasLanPassword"] = json.RawMessage("true")
	}
	respond(w, http.StatusOK, fields)
}

func decodeProductJSON(b []byte, dst any) error {
	return compiler.DecodeJSON(b, dst)
}
