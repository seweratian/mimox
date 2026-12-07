package policy

import (
	"fmt"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// ServiceRule is the effective decision for one enabled per-program rule.
type ServiceRule struct {
	Kind     string `json:"kind"`
	Pattern  string `json:"pattern"`
	Action   string `json:"action"`
	Port     *int   `json:"port"`
	Children bool   `json:"children"`
}

// ProcessRules projects stored process rules using the selected profile's
// groups and caller-supplied listener bindings.
func ProcessRules(rules []catalog.ProcessRule, profileID int64, groups []string, groupPorts map[string]int) ([]ServiceRule, map[int64]string) {
	names := make(map[string]bool, len(groups))
	for _, name := range groups {
		names[name] = true
	}
	out := make([]ServiceRule, 0, len(rules))
	problems := map[int64]string{}
	for _, entry := range rules {
		if !entry.Enabled {
			continue
		}
		r := ServiceRule{Kind: "name", Pattern: entry.Pattern, Children: entry.Children, Action: entry.Action}
		switch entry.MatchKind {
		case "exe_path":
			r.Kind = "path"
		case "name_glob":
			r.Kind = "name-wildcard"
		case "path_glob":
			r.Kind = "path-wildcard"
		}
		switch entry.Action {
		case "follow_rules":
			r.Action = "core"
		case "direct", "reject":
		case "force_group":
			group := deref(entry.TargetGroup)
			port, hasPort := groupPorts[group]
			r.Action = "reject"
			switch {
			case entry.TargetProfileID == nil || *entry.TargetProfileID != profileID:
				problems[entry.ID] = "策略组属于另一个配置，现在的配置里没有自动沿用，请重新选择"
			case entry.TargetGroup == nil || !names[group]:
				problems[entry.ID] = fmt.Sprintf("策略组「%s」已不存在，请重新选择", group)
			case !hasPort:
				problems[entry.ID] = fmt.Sprintf("策略组「%s」没有可用的本地端口", group)
			default:
				r.Action = "listener"
				r.Port = &port
			}
		default:
			continue
		}
		out = append(out, r)
	}
	return out, problems
}
