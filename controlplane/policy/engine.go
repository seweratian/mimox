package policy

import (
	"fmt"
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
	return catalog.MergePatch(target, patch)
}

// EffectiveSpec returns the user's patched mihomo map or an Xray-only
// summary. A chain DNS setting is trusted only from the user patch: the one
// mihomoSpec brings from a subscription or an import is dropped first, on
// a copy.
func EffectiveSpec(n catalog.Node) catalog.Config {
	if n.MihomoSpec != nil {
		return mergePatch(catalog.WithoutChainDNS(n.MihomoSpec), n.UserPatch)
	}
	if n.XrayOutbound == nil {
		return catalog.Config{"name": n.UpstreamName, "type": n.Type}
	}

	return catalog.XraySummary(n.XrayOutbound, n.UpstreamName)
}

// changedXrayFields lists the fields an edit changed that an Xray outbound
// is built from; the name, udp and the chain DNS setting are not.
func changedXrayFields(before, after catalog.Config) []string {
	ignored := func(k string) bool { return k == "name" || k == "udp" || k == catalog.ChainDNSKey }
	var changed []string
	for k := range before {
		if !ignored(k) && !reflect.DeepEqual(before[k], after[k]) {
			changed = append(changed, k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok && !ignored(k) && after[k] != nil {
			changed = append(changed, k)
		}
	}
	slices.Sort(changed)
	return changed
}

// frontProxyField names the front proxy a spec dials through, "" for none.
// Only mihomo chains outbounds, so such a node never runs on Xray.
func frontProxyField(spec catalog.Config) string {
	switch {
	case spec[catalog.FrontProxyKey] != nil:
		return catalog.FrontProxyKey
	case strings.TrimSpace(textValue(spec["dialer-proxy"])) != "":
		return "dialer-proxy"
	}
	return ""
}

func xrayForEdits(n catalog.Node) (catalog.Config, *string) {
	before, xray := n.MihomoSpec, n.XrayOutbound
	if before == nil || xray == nil {
		return xray, nil
	}
	edited := mergePatch(before, n.UserPatch)
	if field := frontProxyField(edited); field != "" {
		return nil, &field
	}
	changed := changedXrayFields(before, edited)
	if len(changed) == 0 {
		return xray, nil
	}
	rebuilt := rebuildOutbound(catalog.WithoutChainDNS(edited))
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

// UsableEngines lists the backends that can run the stored node now, in
// the order DecideEngine considers them.
func UsableEngines(n catalog.Node, opts EngineOptions) []string {
	xray, _ := xrayForEdits(n)
	return usableEngines(n.MihomoSpec != nil, xray, opts)
}

func usableEngines(mihomo bool, xray catalog.Config, opts EngineOptions) []string {
	usable := []string{}
	if mihomo {
		usable = append(usable, "mihomo")
	}
	if xray != nil && !opts.DisableXray {
		usable = append(usable, "xray")
	}
	return usable
}

// DecideEngine chooses the backend for a stored node. A nil outbound and
// nil issue indicate native mihomo. A non-nil issue blocks compilation.
func DecideEngine(n catalog.Node, opts EngineOptions) (catalog.Config, *EngineIssue) {
	xray, refusedField := xrayForEdits(n)
	mihomo := n.MihomoSpec != nil
	usable := usableEngines(mihomo, xray, opts)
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
