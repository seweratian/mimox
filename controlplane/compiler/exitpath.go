package compiler

import (
	"maps"
	"slices"

	"github.com/seweratian/mimox/controlplane/selectpath"
)

// ExitPath is the choices that make leaf the exit of root, or nil when none
// do. From root it takes the shortest path down to the node through the
// select, url-test and fallback groups, as the globe does on the running
// engine, and pins the url-test and fallback groups on it. With root empty
// it uses the one select group that holds the node directly, and never
// guesses between several.
func (r Result) ExitPath(root, leaf string) map[string]SelectionIntent {
	selectors := r.SelectorOptions()
	if root == "" {
		var holders []string
		for group, members := range selectors {
			if slices.Contains(members, leaf) {
				holders = append(holders, group)
			}
		}
		if len(holders) != 1 {
			return nil
		}
		return map[string]SelectionIntent{holders[0]: {Member: leaf}}
	}
	autos := r.groupOptions("url-test", "fallback")
	groups := maps.Clone(autos)
	maps.Copy(groups, selectors)
	if !slices.Contains(r.Groups, "GLOBAL") {
		groups["GLOBAL"] = r.globalMembers()
	}
	steps, found := selectpath.Shortest(groups, root, leaf)
	if !found {
		return nil
	}
	out := map[string]SelectionIntent{}
	for _, step := range steps {
		_, auto := autos[step.Group]
		out[step.Group] = SelectionIntent{Member: step.Member, Fixed: auto}
	}
	return out
}
