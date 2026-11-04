// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package journey

import (
	"fmt"
	"maps"
	"time"
)

// Walk returns the journey from root within depth steps in direction dir.
// Both means upstream and downstream from the root, never turning round
// midway. Hops and edges keep the graph's order, so a layout seeded with
// that order stays put between refreshes. Each hop counts the neighbours left
// out on the side it was reached from, which is what a greater depth would
// show, so the interface can offer them; a hop that a walk could never reach,
// such as a sibling, is not counted. A collapsed box counts nothing, since it
// must not say how many hops it hides. An at-risk cause outside the walk is
// kept as an empty cause.
func (g Graph) Walk(root string, dir Direction, depth int, observedAt time.Time) (Journey, error) {
	if depth < 1 {
		return Journey{}, fmt.Errorf("depth %d: must be at least 1", depth)
	}
	if !dir.valid() {
		return Journey{}, fmt.Errorf("unknown direction %q", dir)
	}
	found := false
	for _, h := range g.Hops {
		found = found || h.ID == root
	}
	if !found {
		return Journey{}, fmt.Errorf("%w: %s", ErrNotFound, root)
	}
	in := map[string][]string{}
	out := map[string][]string{}
	for _, e := range g.Edges {
		out[e.From] = append(out[e.From], e.To)
		in[e.To] = append(in[e.To], e.From)
	}
	keep := map[string]bool{root: true}
	upstream, downstream := map[string]bool{}, map[string]bool{}
	if dir == Upstream || dir == Both {
		upstream[root] = true
		reach(root, in, depth, upstream)
		maps.Copy(keep, upstream)
	}
	if dir == Downstream || dir == Both {
		downstream[root] = true
		reach(root, out, depth, downstream)
		maps.Copy(keep, downstream)
	}
	j := Journey{Root: root, Direction: dir, Depth: depth, ObservedAt: observedAt, Hops: []Hop{}, Edges: []Edge{}}
	for _, h := range g.Hops {
		if !keep[h.ID] {
			continue
		}
		h.Beyond = nil
		if h.Role != RoleCollapsed {
			var b Beyond
			if upstream[h.ID] {
				b.Upstream = left(in[h.ID], keep)
			}
			if downstream[h.ID] {
				b.Downstream = left(out[h.ID], keep)
			}
			if b.Upstream > 0 || b.Downstream > 0 {
				h.Beyond = &b
			}
		}
		if h.AtRisk != nil && !keep[h.AtRisk.Cause] {
			h.AtRisk = &AtRisk{}
		}
		j.Hops = append(j.Hops, h)
	}
	for _, e := range g.Edges {
		if keep[e.From] && keep[e.To] {
			j.Edges = append(j.Edges, e)
		}
	}
	return j, nil
}

// reach marks every hop within depth steps of root along next.
func reach(root string, next map[string][]string, depth int, keep map[string]bool) {
	seen := map[string]bool{root: true}
	frontier := []string{root}
	for d := 0; d < depth && len(frontier) > 0; d++ {
		var following []string
		for _, id := range frontier {
			for _, n := range next[id] {
				if !seen[n] {
					seen[n] = true
					keep[n] = true
					following = append(following, n)
				}
			}
		}
		frontier = following
	}
}

func left(neighbours []string, keep map[string]bool) int {
	n := 0
	for _, id := range neighbours {
		if !keep[id] {
			n++
		}
	}
	return n
}
