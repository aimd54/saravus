// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package health

import "github.com/aimd54/saravus/internal/journey"

// MarkRisk marks every hop downstream of a late or failed one, naming the
// nearest origin: a late or failed hop that no other one feeds. Nothing
// passes through a collapsed box, and a box is never marked.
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
	// spread visits what the sources feed, nearest first, and gives the
	// source that reached each hop, or -1.
	spread := func(sources []int) []int {
		by := make([]int, len(g.Hops))
		for i := range by {
			by[i] = -1
		}
		queue := append([]int(nil), sources...)
		for _, s := range sources {
			by[s] = s
		}
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			for _, to := range next[n] {
				if by[to] < 0 {
					by[to] = by[n]
					queue = append(queue, to)
				}
			}
		}
		return by
	}
	var bad []int
	for i, h := range g.Hops {
		if h.State == journey.StateFailed || h.State == journey.StateLate {
			bad = append(bad, i)
		}
	}
	// On a cycle, two bad hops feed each other; the first in the graph's
	// order is then the origin.
	fed := map[int]bool{}
	for _, b := range bad {
		if fed[b] {
			continue
		}
		by := spread([]int{b})
		for _, other := range bad {
			if other != b && by[other] >= 0 {
				fed[other] = true
			}
		}
	}
	var origins []int
	for _, b := range bad {
		if !fed[b] {
			origins = append(origins, b)
		}
	}
	for i, origin := range spread(origins) {
		if origin >= 0 && origin != i {
			g.Hops[i].AtRisk = &journey.AtRisk{Cause: g.Hops[origin].ID}
		}
	}
}
