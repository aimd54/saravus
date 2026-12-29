// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	at := make(map[string]int32, len(g.Hops))
	var bad []int32
	for i, h := range g.Hops {
		n := int32(i) //nolint:gosec // G115: a graph has far fewer hops than an int32 counts
		at[h.ID] = n
		if h.State == journey.StateFailed || h.State == journey.StateLate {
			bad = append(bad, n)
		}
	}
	next := make([][]int32, len(g.Hops))
	for _, e := range g.Edges {
		from, ok := at[e.From]
		to, known := at[e.To]
		if ok && known && g.Hops[from].Role != journey.RoleCollapsed && g.Hops[to].Role != journey.RoleCollapsed {
			next[from] = append(next[from], to)
		}
	}
	for i, origin := range Spread(next, bad) {
		if origin >= 0 {
			g.Hops[i].AtRisk = &journey.AtRisk{Cause: g.Hops[origin].ID}
		}
	}
}

// Spread gives for each hop the late or failed one its risk comes from, or
// -1: the nearest one upstream that no other late or failed hop feeds. next
// says what each hop feeds. bad lists the late or failed hops in the
// graph's order, which decides between two as near.
func Spread(next [][]int32, bad []int32) []int32 {
	by := make([]int32, len(next))
	for i := range by {
		by[i] = -1
	}
	// queue is every hop reached, nearest first.
	queue := origins(next, bad)
	first := len(queue)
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
	for _, o := range queue[:first] {
		by[o] = -1
	}
	return by
}

// origins gives the hops of bad that no other one feeds, in the same
// order. Those on one cycle feed each other; the first of them then stands
// for all.
func origins(next [][]int32, bad []int32) []int32 {
	if len(bad) == 0 {
		return nil
	}
	cycles, of := components(next)
	// first is the first late or failed hop of each group, or -1.
	first := make([]int32, len(cycles))
	for c := range first {
		first[c] = -1
	}
	for _, b := range bad {
		if first[of[b]] < 0 {
			first[of[b]] = b
		}
	}
	fed := make([]bool, len(cycles))
	// What feeds a component comes after it in cycles.
	for c, members := range slices.Backward(cycles) {
		if first[c] < 0 && !fed[c] {
			continue
		}
		for _, m := range members {
			for _, to := range next[m] {
				if int(of[to]) != c {
					fed[of[to]] = true
				}
			}
		}
	}
	var out []int32
	for _, b := range bad {
		if c := of[b]; first[c] == b && !fed[c] {
			out = append(out, b)
		}
	}
	return out
}

// components groups the hops that reach each other, by Tarjan's algorithm
// without recursion. A group comes before every group that feeds it. of
// gives each hop's group.
func components(next [][]int32) (groups [][]int32, of []int32) {
	type step struct {
		hop  int32
		edge int
	}
	order, low := make([]int32, len(next)), make([]int32, len(next)) // order 0 is not visited
	of = make([]int32, len(next))
	for i := range of {
		of[i] = -1
	}
	var open []int32
	var path []step
	visited := int32(0)
	enter := func(n int32) {
		visited++
		order[n], low[n] = visited, visited
		open, path = append(open, n), append(path, step{hop: n})
	}
	for i := range next {
		start := int32(i) //nolint:gosec // G115: hops are numbered by int32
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
				of[m] = int32(len(groups)) //nolint:gosec // G115: no more groups than hops
			}
			groups = append(groups, group)
		}
	}
	return groups, of
}
