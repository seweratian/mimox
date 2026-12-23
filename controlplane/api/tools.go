package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"

	"github.com/seweratian/mimox/controlplane"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

func (s *Server) addToolRoutes() {
	s.routes["/v1/compile/raw"] = route{"GET", s.rawConfig}
	s.routes["/v1/session/logs"] = route{"GET", s.sessionLogs}
	s.routes["/v1/diagnostics/export"] = route{"POST", s.exportDiagnostics}
	s.routes["/v1/geodata/status"] = route{"GET", s.geoStatus}
	s.routes["/v1/geodata/update"] = route{"POST", s.geoUpdate}
	s.routes["/v1/system/versions"] = route{"GET", s.versions}
	s.routes["/v1/settings/dns"] = route{"GET", s.dnsSettings}
	s.routes["/v1/dns_guard/status"] = route{"GET", s.dnsGuard}
	s.routes["/v1/nodes/location"] = route{"", s.nodeLocation}
}

// Arbitrary plugin/provider keys, header names and rule strings can all
// carry credentials. Preserve only known field names and structural shape.
func redactedConfig(config catalog.Config) catalog.Config {
	out := catalog.Config{}
	for _, key := range []string{"mixed-port", "port", "socks-port", "mode", "ipv6", "allow-lan", "authentication", "secret", "log-level", "dns", "sniffer", "tun", "hosts", "proxies", "proxy-groups", "proxy-providers", "rule-providers", "rules", "sub-rules", "listeners", "external-controller"} {
		v, ok := config[key]
		if !ok {
			continue
		}
		switch key {
		case "allow-lan", "ipv6":
			out[key], _ = v.(bool)
		case "proxies", "proxy-groups", "rules", "authentication", "listeners":
			data, _ := json.Marshal(v)
			var list []json.RawMessage
			if json.Unmarshal(data, &list) != nil {
				out[key] = "***"
				continue
			}
			masked := make([]any, len(list))
			for i, item := range list {
				masked[i] = "***"
				if key != "proxies" && key != "proxy-groups" {
					continue
				}
				var obj map[string]json.RawMessage
				if json.Unmarshal(item, &obj) != nil {
					continue
				}
				fields := catalog.Config{}
				for _, k := range []string{"name", "type", "server", "port", "password", "uuid", "username", "proxies", "url", "network", "tls", "sni", "dialer-proxy", "headers", "ws-opts", "private-key", "token"} {
					if _, ok := obj[k]; ok {
						fields[k] = "***"
					}
				}
				masked[i] = fields
			}
			out[key] = masked
		default:
			out[key] = "***"
		}
	}
	return out
}

func (s *Server) rawConfig(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	id, ok := queryProfile(r)
	delete(q, "profileId")
	mask := q.Get("redact")
	valid := len(q) == 0 || len(q) == 1 && len(q["redact"]) == 1 && (mask == "true" || mask == "false")
	if err != nil || !ok || id == nil || !valid {
		invalidEdit(w, "expected profileId and optional redact=true or false")
		return
	}
	redact := q.Get("redact") != "false"
	result, epoch, ok := s.compileProfile(w, r, ID(*id))
	if !ok {
		return
	}
	config := result.Config
	if redact {
		config = redactedConfig(config)
	}
	raw, err := yaml.Marshal(config)
	if err != nil || len(raw) > 16<<20 {
		fail(w, 422, "CompileRejected", "cannot render configuration")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]any{"profileId": ID(*id), "catalogEpoch": ID(epoch), "redacted": redact, "yaml": string(raw)})
}

func (s *Server) versions(w http.ResponseWriter, r *http.Request) {
	var installed map[string]string
	if engine, ok := s.runtime.(interface{ InstalledVersions() map[string]string }); ok {
		installed = engine.InstalledVersions()
	}
	respond(w, 200, map[string]any{"engines": controlplane.EngineVersions(), "source": "upstream-manifest", "installed": installed, "geodata": s.geoFiles(), "protocol": Version})
}

var checkHint = regexp.MustCompile(`^(mihomo|Xray) configuration check: ((proxy|rule|group)\[[0-9]{1,7}\]|geodata|group|dns-config|relay-unsupported|rule-provider|port-in-use|unknown):`)

func diagnosticFailure(f *session.Fault) map[string]string {
	out := map[string]string{}
	switch f.Stage {
	case "compile", "catalog", "preflight", "persist", "prepare", "replace", "activate", "probe", "systemProxy", "privileged", "startup":
		out["stage"] = f.Stage
	}
	switch f.Code {
	case "DeployFailed", "CompileFailed", "PrepareFailed", "Interrupted", "SystemProxyFailed", "PrivilegedFailed":
		out["code"] = f.Code
	}
	if m := checkHint.FindStringSubmatch(f.Message); m != nil {
		out["engine"], out["reason"] = m[1], m[2]
		return out
	}
	for _, hint := range []string{"mihomo configuration check", "Xray configuration check", "deadline exceeded", "stock mihomo unavailable", "stock Xray unavailable", "restore captured selection", "selection for group", "mihomo readiness", "Xray readiness", "choose a private IPv4", "profile could not produce a usable plan", "unable to compile profile", "address already in use", "only one usage", "access is denied"} {
		if strings.Contains(strings.ToLower(f.Message), strings.ToLower(hint)) {
			out["reason"] = hint
			break
		}
	}
	if strings.Contains(f.Message, "deadline exceeded") {
		out["timeout"] = "true"
	}
	return out
}

// No config, error messages, host names, paths, logs, identifiers or user
// strings enter this archive. Never derive it by filtering a backup.
func (s *Server) exportDiagnostics(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	profiles, err := s.store.Profiles(r.Context())
	if err != nil {
		transportError(w, err)
		return
	}
	var nodes int64
	for _, p := range profiles {
		nodes += p.NodeCount
	}
	report := map[string]any{"protocol": Version, "os": runtime.GOOS, "arch": runtime.GOARCH, "engines": controlplane.EngineVersions(), "profileCount": len(profiles), "nodeMemberships": nodes}
	if s.coordinator != nil {
		snap, err := s.coordinator.Inspect(r.Context())
		if err != nil {
			transportError(w, err)
			return
		}
		report["active"] = runtimeLive(snap)
		report["busy"] = snap.Operation != nil
		report["hasFault"] = snap.Fault != nil
		if f := s.coordinator.LastDeploymentFailure(); f != nil {
			report["lastDeploymentFailure"] = diagnosticFailure(f)
		}
		if p := snap.Capabilities.Privileged; p != nil {
			capture := map[string]any{"available": p.ServiceAvailable, "tun": p.TunSupported, "process": p.ProxifierSupported && p.NdisAvailable}
			switch p.Reason {
			case "ProtocolMismatch", "AccessDenied", "ServiceNotInstalled", "Unsupported", "DriverUnavailable":
				capture["reason"] = p.Reason
			}
			report["capture"] = capture
		}
		for _, file := range s.geoFiles() {
			report[file.Name] = file.Valid
		}
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	f, err := z.Create("diagnostics.json")
	if err == nil {
		err = json.NewEncoder(f).Encode(report)
	}
	if err != nil || z.Close() != nil {
		fail(w, 500, "Internal", "cannot create diagnostic archive")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=mimox-diagnostics.zip")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}
