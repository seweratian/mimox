package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

var errInvalidDNS = errors.New("dns must be a mapping with valid nameserver lists that keeps DNS enabled")

// dnsSettings lists the presets and the dns section in use. Current is the
// preset it equals, or empty for the user's own.
func (s *Server) dnsSettings(w http.ResponseWriter, _ *http.Request) {
	m := s.settings.snapshot().managed
	view := struct {
		Current string               `json:"current"`
		Config  catalog.Config       `json:"config"`
		Presets []compiler.DNSPreset `json:"presets"`
	}{Config: m.DNS, Presets: compiler.DNSPresets(m.IPv6)}
	if view.Config == nil {
		view.Config = view.Presets[0].Config
	}
	own, err := json.Marshal(view.Config)
	if err != nil {
		transportError(w, err)
		return
	}
	for _, p := range view.Presets {
		if sameJSON(own, p.Config) {
			view.Current = p.ID
		}
	}
	respond(w, http.StatusOK, view)
}

// readDNSSetting reads what the user wrote, an object or a string of YAML. The default preset is stored as null, so that it follows later
// changes of the default and of IPv6.
func readDNSSetting(raw json.RawMessage, ipv6 bool) (json.RawMessage, error) {
	if string(raw) == "null" {
		return raw, nil
	}
	var dns catalog.Config
	var err error
	if raw[0] == '"' {
		var text string
		if err = json.Unmarshal(raw, &text); err == nil {
			err = yaml.Unmarshal([]byte(text), &dns)
		}
	} else {
		err = compiler.DecodeJSON(raw, &dns)
	}
	if err != nil || !validDNS(dns) {
		return nil, errInvalidDNS
	}
	out, err := json.Marshal(dns)
	if err != nil { // YAML has values JSON lacks, such as .nan
		return nil, errInvalidDNS
	}
	if sameJSON(out, compiler.DNSPresets(ipv6)[0].Config) {
		return json.RawMessage("null"), nil
	}
	return out, nil
}

func sameJSON(encoded []byte, v any) bool {
	other, err := json.Marshal(v)
	return err == nil && bytes.Equal(encoded, other)
}

func validDNS(dns catalog.Config) bool {
	if len(dns) == 0 || dns["dns"] != nil {
		return false
	}
	if on, ok := dns["enable"]; ok && on != true {
		return false
	}
	for _, key := range []string{"nameserver", "proxy-server-nameserver", "direct-nameserver", "default-nameserver", "fallback"} {
		v, ok := dns[key]
		if !ok {
			continue
		}
		list, ok := v.([]any)
		if !ok || key == "nameserver" && len(list) == 0 {
			return false
		}
		for _, server := range list {
			if text, ok := server.(string); !ok || strings.TrimSpace(text) == "" {
				return false
			}
		}
	}
	return true
}
