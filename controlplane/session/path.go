package session

// pathStep sets group to member.
type pathStep struct{ group, member string }

// pathTo finds the shortest path of groups from root down to leaf, the way
// the 1.0.15 globe did: breadth first in member order, so of two paths of
// the same length the one through the earlier member wins. members lists
// the groups that may be switched; any other name is a leaf. The steps run
// innermost first, so an outer group only ever switches to a group that is
// already set.
func pathTo(members map[string][]string, root, leaf string) ([]pathStep, bool) {
	if _, ok := members[root]; !ok {
		return nil, false
	}
	parent := map[string]string{root: ""}
	queue := []string{root}
	for len(queue) > 0 {
		group := queue[0]
		queue = queue[1:]
		for _, member := range members[group] {
			if member == leaf {
				var steps []pathStep
				for group != "" {
					steps = append(steps, pathStep{group, member})
					member, group = group, parent[group]
				}
				return steps, true
			}
			if _, seen := parent[member]; !seen {
				if _, isGroup := members[member]; isGroup {
					parent[member] = group
					queue = append(queue, member)
				}
			}
		}
	}
	return nil, false
}
