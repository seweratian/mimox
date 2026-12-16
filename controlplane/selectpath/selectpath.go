// Package selectpath finds the groups to switch so that a policy group
// leads to a given member. It is a pure function shared by the globe's path
// select (on what the engine runs) and the preferred node (on the compiled
// plan), so both take the same path for the same groups.
package selectpath

// Step sets Group to Member.
type Step struct{ Group, Member string }

// Shortest finds the shortest path of groups from root down to leaf, the
// way the 1.0.15 globe did: breadth first in member order, so of two paths
// of the same length the one through the earlier member wins. groups lists
// the groups that may be switched with their members; any other name is a
// leaf. The steps run innermost first, so an outer group only ever switches
// to a group that is already set.
func Shortest(groups map[string][]string, root, leaf string) ([]Step, bool) {
	if _, ok := groups[root]; !ok {
		return nil, false
	}
	parent := map[string]string{root: ""}
	queue := []string{root}
	for len(queue) > 0 {
		group := queue[0]
		queue = queue[1:]
		for _, member := range groups[group] {
			if member == leaf {
				var steps []Step
				for group != "" {
					steps = append(steps, Step{group, member})
					member, group = group, parent[group]
				}
				return steps, true
			}
			if _, seen := parent[member]; !seen {
				if _, isGroup := groups[member]; isGroup {
					parent[member] = group
					queue = append(queue, member)
				}
			}
		}
	}
	return nil, false
}
