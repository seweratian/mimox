package compiler

import (
	"maps"
	"slices"
	"strings"
)

// ProviderInfo describes one provider of the compiled config.
type ProviderInfo struct {
	Kind        string // "proxy" | "rule"
	Name        string
	VehicleType string // lowercase provider type, such as "http" or "file"
	Interval    int    // seconds; 0 when the engine never refreshes it
}

// Providers lists the compiled proxy and rule providers, and the proxy
// providers each group draws members from.
func (r Result) Providers() (map[string][]string, []ProviderInfo) {
	proxy, rule := asMap(r.Config["proxy-providers"]), asMap(r.Config["rule-providers"])
	var out []ProviderInfo
	for kind, specs := range map[string]map[string]any{"proxy": proxy, "rule": rule} {
		for name, raw := range specs {
			spec := asMap(raw)
			out = append(out, ProviderInfo{Kind: kind, Name: name, VehicleType: strings.ToLower(text(spec["type"])), Interval: int(integer(spec["interval"]))})
		}
	}
	slices.SortFunc(out, func(a, b ProviderInfo) int { return strings.Compare(a.Kind+":"+a.Name, b.Kind+":"+b.Name) })
	all := slices.Sorted(maps.Keys(proxy))
	used := map[string][]string{}
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		group := asMap(raw)
		name := text(group["name"])
		var names []string
		if group["include-all"] == true || group["include-all-providers"] == true {
			names = all
		} else {
			for _, p := range listOf(group["use"]) {
				names = append(names, text(p))
			}
		}
		if name != "" && len(names) > 0 {
			used[name] = names
		}
	}
	return used, out
}
