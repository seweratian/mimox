package api

import (
	"encoding/json"
	"errors"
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
	known, err := settingsFields(defaultProductSettings())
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
			case "lanUser", "lanPassword", "dns", "advanced", "lastProfileId":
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
	if dns, ok := patch["dns"]; ok {
		if patch["dns"], err = readDNSSetting(dns, s.settings.snapshot().managed.IPv6); err != nil {
			fail(w, http.StatusBadRequest, "InvalidDNS", err.Error())
			return
		}
	}
	next, err := s.patchManaged(patch)
	if errors.Is(err, errInvalidSetting) {
		invalidEdit(w, "invalid managed setting value or type")
		return
	}
	if err != nil {
		transportError(w, err)
		return
	}
	settingsView(w, next)
}

var errInvalidSetting = errors.New("invalid managed setting")

// patchManaged merges known fields into the managed settings and persists
// them. The caller holds the server gate.
func (s *Server) patchManaged(patch map[string]json.RawMessage) (productSettings, error) {
	if raw, ok := patch["tunMtu"]; ok {
		var mtu int
		if json.Unmarshal(raw, &mtu) != nil || !validTunMTU(mtu) {
			return productSettings{}, errInvalidSetting
		}
	}
	current := s.settings.snapshot()
	fields, err := settingsFields(current.managed)
	if err != nil {
		return productSettings{}, err
	}
	for key, val := range patch {
		fields[key] = val
	}
	raw := maps.Clone(current.raw)
	if raw == nil {
		raw = catalog.Config{}
	}
	raw["managed"] = fields
	raw["net.inboundsV1"] = true
	raw["net.fixedMixedPortV1"] = true
	next, err := decodePreferences(raw)
	if err != nil {
		return productSettings{}, errInvalidSetting
	}
	if err := s.settings.replace(next); err != nil {
		return productSettings{}, err
	}
	return next.managed, nil
}

func settingsFields(settings productSettings) (map[string]json.RawMessage, error) {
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

func settingsView(w http.ResponseWriter, settings productSettings) {
	fields, err := settingsFields(settings)
	if err != nil {
		transportError(w, err)
		return
	}
	delete(fields, "lanPassword")
	fields["lanAddresses"], _ = json.Marshal(lanAddresses())
	fields["hasLanPassword"] = json.RawMessage("false")
	if settings.LanPassword != nil && *settings.LanPassword != "" {
		fields["hasLanPassword"] = json.RawMessage("true")
	}
	respond(w, http.StatusOK, fields)
}

// rememberLastProfile records the last selected/activated profile in
// settings.json so restarts restore it across all platforms. The caller holds
// the server gate.
func (s *Server) rememberLastProfile(profileID int64) {
	if s.settings == nil || profileID <= 0 {
		return
	}
	cur := s.settings.snapshot().managed.LastProfileID
	if cur != nil && int64(*cur) == profileID {
		return
	}
	encoded, err := json.Marshal(ID(profileID))
	if err != nil {
		return
	}
	_, _ = s.patchManaged(map[string]json.RawMessage{"lastProfileId": encoded})
}

// clearLastProfileIf clears lastProfileId when that profile is deleted. The
// caller holds the server gate.
func (s *Server) clearLastProfileIf(profileID int64) {
	if s.settings == nil || profileID <= 0 {
		return
	}
	cur := s.settings.snapshot().managed.LastProfileID
	if cur == nil || int64(*cur) != profileID {
		return
	}
	_, _ = s.patchManaged(map[string]json.RawMessage{"lastProfileId": json.RawMessage("null")})
}

func decodeProductJSON(b []byte, dst any) error {
	return compiler.DecodeJSON(b, dst)
}
