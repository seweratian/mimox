package compiler

import (
	"maps"
	"slices"

	"github.com/seweratian/mimox/controlplane/selectpath"
)

// PreferredExit is what the plan's preferred node asks of its groups: the
// choices that point the plan at it, or, when none can, the group it was
// sought from and why. The session decides whether a deployment applies it.
type PreferredExit struct {
	Selections map[string]SelectionIntent
	Group      string
	Code       string // PreferredNodeUnapplied | PreferredNodeAmbiguous
	Reason     string // not_reachable | primary_unbound | ambiguous
}

// preferredExit points the plan at leaf. From the primary group it takes
// the shortest path down to the node through the select, url-test and
// fallback groups, as the globe does on the running engine, and pins the
// url-test and fallback groups on it. Without a primary group it uses the
// one select group that holds the node directly, and never guesses between
// several.
func (r Result) preferredExit(root, leaf string) PreferredExit {
	selectors := r.SelectorOptions()
	autos := r.groupOptions("url-test", "fallback")
	if root != "" {
		groups := maps.Clone(autos)
		maps.Copy(groups, selectors)
		steps, found := selectpath.Shortest(groups, root, leaf)
		if !found {
			return PreferredExit{Group: root, Code: "PreferredNodeUnapplied", Reason: "not_reachable"}
		}
		out := PreferredExit{Selections: map[string]SelectionIntent{}}
		for _, step := range steps {
			_, auto := autos[step.Group]
			out.Selections[step.Group] = SelectionIntent{Member: step.Member, Fixed: auto}
		}
		return out
	}
	var holders []string
	for _, group := range slices.Sorted(maps.Keys(selectors)) {
		if slices.Contains(selectors[group], leaf) {
			holders = append(holders, group)
		}
	}
	switch len(holders) {
	case 0:
		return PreferredExit{Code: "PreferredNodeUnapplied", Reason: "primary_unbound"}
	case 1:
		return PreferredExit{Selections: map[string]SelectionIntent{holders[0]: {Member: leaf}}}
	}
	return PreferredExit{Code: "PreferredNodeAmbiguous", Reason: "ambiguous"}
}
