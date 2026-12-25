package policy

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// EngineIssue carries a backend refusal without any node credentials.
type EngineIssue struct {
	Backend string
	Code    string
	NodeID  int64
	Field   *string // the parameters Xray cannot run, when that is why
}

// Refused reports a node only Xray could run and Xray no longer accepts.
func (e EngineIssue) Refused() bool { return e.Code == "no_runnable_backend" && e.Field != nil }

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

// xrayForEdits is the Xray outbound that runs the node as the user edited
// it, or nil and why there is none.
func xrayForEdits(n catalog.Node) (catalog.Config, *string) {
	xray, refused := editedOutbound(n)
	if xray == nil {
		return nil, refused
	}
	if reason := XrayRefusal(xray); reason != "" {
		return nil, &reason
	}
	return xray, nil
}

// editedOutbound is the outbound of the node as edited. A node from a Clash
// subscription comes without one; it is derived here.
func editedOutbound(n catalog.Node) (catalog.Config, *string) {
	before, xray := n.MihomoSpec, n.XrayOutbound
	if before == nil {
		return xray, nil
	}
	edited := mergePatch(before, n.UserPatch)
	if xray == nil {
		derived, reason := XrayFor(edited)
		if derived == nil {
			return nil, &reason
		}
		return derived, nil
	}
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
func UsableEngines(n catalog.Node) []string {
	usable := []string{}
	if n.MihomoSpec != nil && mihomoBlocker(EffectiveSpec(n)) == "" {
		usable = append(usable, "mihomo")
	}
	if xray, _ := xrayForEdits(n); xray != nil {
		usable = append(usable, "xray")
	}
	return usable
}

// DecideEngine chooses the backend for a stored node. A nil outbound and
// nil issue indicate native mihomo. A non-nil issue blocks compilation.
func DecideEngine(n catalog.Node) (catalog.Config, *EngineIssue) {
	xray, refusedField := xrayForEdits(n)
	mihomo := n.MihomoSpec != nil
	if !mihomo && xray == nil {
		return nil, &EngineIssue{Backend: "xray", Code: "no_runnable_backend", NodeID: n.ID, Field: refusedField}
	}
	switch n.Engine {
	case "mihomo":
		if !mihomo {
			return nil, &EngineIssue{Backend: "mihomo", Code: "engine_unsupported", NodeID: n.ID}
		}
		return nil, nil
	case "xray":
		if xray == nil {
			return nil, &EngineIssue{Backend: "xray", Code: "engine_unsupported", NodeID: n.ID, Field: refusedField}
		}
		return xray, nil
	}
	if !mihomo || n.Engine == "auto:xray" || xray != nil && mihomoBlocker(EffectiveSpec(n)) != "" || n.Engine == "auto" && mapValue(n.XrayOutbound["streamSettings"])["network"] == "xhttp" {
		return xray, nil
	}
	return nil, nil
}
