package policy

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// EngineOptions controls whether the Xray plugin and the stored choice apply.
type EngineOptions struct {
	DisableXray   bool
	IgnoreChoice  bool
	PluginIssue   string
	PluginVersion *string
}

// EngineIssue carries a backend refusal without any node credentials.
type EngineIssue struct {
	Backend  string   `json:"backend"`
	Stage    string   `json:"stage"`
	Code     string   `json:"code"`
	NodeID   int64    `json:"nodeId,string"`
	Resource *string  `json:"resource"`
	Field    *string  `json:"field"`
	Usable   []string `json:"usable"`
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func mapValue(v any) catalog.Config {
	m, _ := v.(map[string]any)
	return m
}

func listValue(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out
	default:
		return nil
	}
}

func textValue(v any) string {
	if v == nil {
		return ""
	}
	switch n := v.(type) {
	case float64:
		s := strconv.FormatFloat(n, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	default:
		return fmt.Sprint(v)
	}
}

func mergePatch(target, patch catalog.Config) catalog.Config {
	if len(patch) == 0 {
		return target
	}
	out := maps.Clone(target)
	for key, value := range patch {
		switch {
		case value == nil:
			delete(out, key)
		case mapValue(target[key]) != nil && mapValue(value) != nil:
			out[key] = mergePatch(mapValue(target[key]), mapValue(value))
		default:
			out[key] = value
		}
	}
	return out
}

func firstMap(value any) catalog.Config {
	if l := listValue(value); len(l) > 0 {
		return mapValue(l[0])
	}
	return nil
}

// EffectiveSpec returns the user's patched mihomo map or an Xray-only summary.
func EffectiveSpec(n catalog.Node) catalog.Config {
	if n.MihomoSpec != nil {
		return mergePatch(n.MihomoSpec, n.UserPatch)
	}
	if n.XrayOutbound == nil {
		return catalog.Config{"name": n.UpstreamName, "type": n.Type}
	}

	outbound := n.XrayOutbound
	protocol := textValue(outbound["protocol"])
	if outbound["protocol"] == nil {
		protocol = "?"
	}
	switch protocol {
	case "shadowsocks":
		protocol = "ss"
	case "socks":
		protocol = "socks5"
	case "hysteria":
		protocol = "hysteria2"
	}
	settings := mapValue(outbound["settings"])
	server := settings
	for _, key := range []string{"vnext", "servers", "peers"} {
		if item := firstMap(settings[key]); item != nil {
			server = item
			break
		}
	}
	user := firstMap(server["users"])
	if user == nil {
		user = server
	}
	host, port := server["address"], server["port"]
	if ep := textValue(server["endpoint"]); ep != "" {
		epHost, epPort := splitEndpoint(ep)
		if host == nil {
			host = epHost
		}
		if port == nil && epPort != nil {
			port = *epPort
		}
	}
	out := catalog.Config{"name": n.UpstreamName, "type": protocol, "server": host, "port": port}
	for _, key := range []struct{ in, out string }{{"id", "uuid"}, {"password", "password"}, {"pass", "password"}, {"user", "username"}} {
		if value := user[key.in]; value != nil {
			out[key.out] = value
		}
	}
	return out
}

func splitEndpoint(s string) (string, *int64) {
	var host, port string
	if close := strings.IndexByte(s, ']'); strings.HasPrefix(s, "[") && close > 1 {
		host = s[1:close]
		port = strings.TrimPrefix(s[close+1:], ":")
		if !strings.HasPrefix(s[close+1:], ":") {
			port = ""
		}
	} else if colon := strings.IndexByte(s, ':'); colon > 0 && colon == strings.LastIndexByte(s, ':') {
		host, port = s[:colon], s[colon+1:]
	} else {
		host = s
	}
	if i, err := parseInt(port); err == nil {
		return host, &i
	}
	return host, nil
}

func changedXrayFields(before, after catalog.Config) []string {
	var changed []string
	for k := range before {
		if k != "name" && k != "udp" && !reflect.DeepEqual(before[k], after[k]) {
			changed = append(changed, k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok && k != "name" && k != "udp" && after[k] != nil {
			changed = append(changed, k)
		}
	}
	slices.Sort(changed)
	return changed
}

func hasDialerProxy(spec catalog.Config) bool {
	return strings.TrimSpace(textValue(spec["dialer-proxy"])) != ""
}

func xrayForEdits(n catalog.Node) (catalog.Config, *string) {
	before, xray := n.MihomoSpec, n.XrayOutbound
	if before == nil || xray == nil {
		return xray, nil
	}
	edited := mergePatch(before, n.UserPatch)
	if hasDialerProxy(edited) {
		field := "dialer-proxy"
		return nil, &field
	}
	changed := changedXrayFields(before, edited)
	if len(changed) == 0 {
		return xray, nil
	}
	rebuilt := rebuildOutbound(edited)
	if rebuilt == nil {
		field := strings.Join(changed, ", ")
		return nil, &field
	}
	oldReality := mapValue(mapValue(xray["streamSettings"])["realitySettings"])
	newReality := mapValue(mapValue(rebuilt["streamSettings"])["realitySettings"])
	if oldReality != nil && newReality != nil && reflect.DeepEqual(oldReality["publicKey"], newReality["publicKey"]) {
		for _, key := range []string{"spiderX", "mldsa65Verify"} {
			if oldReality[key] != nil && newReality[key] == nil {
				newReality[key] = oldReality[key]
			}
		}
	}
	return rebuilt, nil
}

// DecideEngine chooses the backend for a stored node. A nil outbound and
// nil issue indicate native mihomo. A non-nil issue blocks compilation.
func DecideEngine(n catalog.Node, opts EngineOptions) (catalog.Config, *EngineIssue) {
	xray, refusedField := xrayForEdits(n)
	mihomo := n.MihomoSpec != nil
	usable := []string{}
	if mihomo {
		usable = append(usable, "mihomo")
	}
	if xray != nil && !opts.DisableXray {
		usable = append(usable, "xray")
	}
	refuse := func(backend, stage, code string, field, resource *string) (catalog.Config, *EngineIssue) {
		return nil, &EngineIssue{Backend: backend, Stage: stage, Code: code, NodeID: n.ID, Resource: resource, Field: field, Usable: usable}
	}
	onXray := func() (catalog.Config, *EngineIssue) {
		if !opts.DisableXray {
			return xray, nil
		}
		code := opts.PluginIssue
		if code == "" {
			code = "plugin_missing"
		}
		return refuse("xray", "preflight", code, nil, opts.PluginVersion)
	}
	if !mihomo && xray == nil {
		return refuse("xray", "static", "no_runnable_backend", nil, nil)
	}

	engine := n.Engine
	if opts.IgnoreChoice {
		engine = "auto"
	}
	switch engine {
	case "mihomo":
		if mihomo {
			return nil, nil
		}
		return refuse("mihomo", "static", "engine_unsupported", nil, nil)
	case "xray":
		if xray == nil {
			return refuse("xray", "static", "engine_unsupported", refusedField, nil)
		}
		return onXray()
	}
	if xray != nil {
		preferred := engine == "auto:xray" || engine == "auto" && mapValue(n.XrayOutbound["streamSettings"])["network"] == "xhttp"
		if !mihomo || preferred && !opts.DisableXray {
			return onXray()
		}
	}
	return nil, nil
}
