// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package health

import (
	"slices"

	"github.com/aimd54/saravus/internal/journey"
)

// MarkRisk marks every hop downstream of a late or failed one, naming the
// nearest origin: a late or failed hop that no other one feeds. Nothing
// passes through a collapsed box, and a box is never marked. Its cost grows
// with the hops and edges, however many are late or failed.
func MarkRisk(g *journey.Graph) {
	at := make(map[string]int, len(g.Hops))
	for i, h := range g.Hops {
		at[h.ID] = i
	}
	next := make([][]int, len(g.Hops))
	for _, e := range g.Edges {
		from, ok := at[e.From]
		to, known := at[e.To]
		if ok && known && g.Hops[from].Role != journey.RoleCollapsed && g.Hops[to].Role != journey.RoleCollapsed {
			next[from] = append(next[from], to)
		}
	}
	// by is the origin that reached each hop, nearest first, or -1.
	by := make([]int, len(g.Hops))
	for i := range by {
		by[i] = -1
	}
	queue := origins(g.Hops, next)
	for _, o := range queue {
		by[o] = o
	}
	for i := 0; i < len(queue); i++ {
		for _, to := range next[queue[i]] {
			if by[to] < 0 {
				by[to] = by[queue[i]]
				queue = append(queue, to)
			}
		}
	}
	for i, origin := range by {
		if origin >= 0 && origin != i {
			g.Hops[i].AtRisk = &journey.AtRisk{Cause: g.Hops[origin].ID}
		}
	}
}

// origins gives the late or failed hops that no other one feeds, in the
// graph's order. Those on one cycle feed each other; the first in the
// graph's order then stands for them.
func origins(hops []journey.Hop, next [][]int) []int {
	cycles, of := components(next)
	fed := make([]bool, len(cycles))
	var out []int
	// What feeds a component comes after it in cycles.
	for c, members := range slices.Backward(cycles) {
		first := -1
		for _, m := range members {
			if s := hops[m].State; (s == journey.StateFailed || s == journey.StateLate) && (first < 0 || m < first) {
				first = m
			}
		}
		if first >= 0 && !fed[c] {
			out = append(out, first)
		}
		if first < 0 && !fed[c] {
			continue
		}
		for _, m := range members {
			for _, to := range next[m] {
				if of[to] != c {
					fed[of[to]] = true
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// components groups the hops that reach each other, by Tarjan's algorithm
// without recursion. A group comes before every group that feeds it. of
// gives each hop's group.
func components(next [][]int) (groups [][]int, of []int) {
	type step struct{ hop, edge int }
	order, low := make([]int, len(next)), make([]int, len(next)) // order 0 is not visited
	of = make([]int, len(next))
	for i := range of {
		of[i] = -1
	}
	var open []int
	var path []step
	visited := 0
	enter := func(n int) {
		visited++
		order[n], low[n] = visited, visited
		open, path = append(open, n), append(path, step{hop: n})
	}
	for start := range next {
		if order[start] != 0 {
			continue
		}
		enter(start)
		for len(path) > 0 {
			s := &path[len(path)-1]
			n := s.hop
			if s.edge < len(next[n]) {
				to := next[n][s.edge]
				s.edge++
				if order[to] == 0 {
					enter(to)
				} else if of[to] < 0 {
					low[n] = min(low[n], order[to])
				}
				continue
			}
			path = path[:len(path)-1]
			if len(path) > 0 {
				up := path[len(path)-1].hop
				low[up] = min(low[up], low[n])
			}
			if low[n] != order[n] {
				continue
			}
			i := len(open) - 1
			for open[i] != n {
				i--
			}
			group := slices.Clone(open[i:])
			open = open[:i]
			for _, m := range group {
				of[m] = len(groups)
			}
			groups = append(groups, group)
		}
	}
	return groups, of
}
