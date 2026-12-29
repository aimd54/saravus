// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

const (
	// MostOpened is how many hops an opened box shows.
	MostOpened = 20
	// MostSearched is how many hidden hops are searched behind a box before
	// it is said to continue.
	MostSearched = 20_000
)

// Walk returns the journey from root within depth steps in direction dir.
// Both means upstream and downstream from the root, never turning round
// midway. Hops and edges keep the graph's order, so a layout seeded with
// that order stays put between refreshes. Each hop counts the neighbours left
// out on the side it was reached from, which is what a greater depth would
// show, so the interface can offer them; a hop that a walk could never reach,
// such as a sibling, is not counted. An at-risk cause outside the walk is
// kept as an empty cause.
//
// The walk stops at hidden hops. Those of one team next to the hops of one
// side are one box, a step of depth like any hop, whose edges are idle. The
// boxes that through names are opened: the nearest hops behind them are
// drawn, and the walk does not go on from those. A name that matches no box
// is ignored. Boxes and their edges come last.
func (g Graph) Walk(root string, dir Direction, depth int, observedAt time.Time, through ...Through) (Journey, error) {
	if depth < 1 {
		return Journey{}, fmt.Errorf("depth %d: must be at least 1", depth)
	}
	if !dir.valid() {
		return Journey{}, fmt.Errorf("unknown direction %q", dir)
	}
	hops := make(map[string]Hop, len(g.Hops))
	for _, h := range g.Hops {
		hops[h.ID] = h
	}
	if h, ok := hops[root]; !ok || h.Role == RoleCollapsed {
		return Journey{}, fmt.Errorf("%w: %s", ErrNotFound, root)
	}
	in, out := map[string][]string{}, map[string][]string{}
	for _, e := range g.Edges {
		out[e.From] = append(out[e.From], e.To)
		in[e.To] = append(in[e.To], e.From)
	}
	up, down := &half{dir: Upstream, hops: hops, next: in}, &half{dir: Downstream, hops: hops, next: out}
	if dir != Downstream {
		up.reach(root, depth)
	}
	if dir != Upstream {
		down.reach(root, depth)
	}
	reached := func(id string) bool { return up.seen[id] || down.seen[id] }

	boxes := slices.Concat(up.join(g.Hops), down.join(g.Hops))
	asked := make(map[Through]bool, len(through))
	for _, t := range through {
		asked[t] = true
	}
	opened := map[string]bool{}
	for _, b := range boxes {
		if asked[Through{b.half.dir, b.team}] {
			b.behind, _ = b.search(reached, MostOpened)
			for _, id := range b.behind {
				opened[id] = true
			}
		}
	}
	keep := func(id string) bool { return reached(id) || opened[id] }

	j := Journey{Root: root, Direction: dir, Depth: depth, ObservedAt: observedAt, Hops: []Hop{}, Edges: []Edge{}}
	place := map[string]int{}
	for _, h := range g.Hops {
		if !keep(h.ID) {
			continue
		}
		h.Beyond = nil
		if b := (Beyond{Upstream: up.left(h.ID, keep), Downstream: down.left(h.ID, keep)}); b != (Beyond{}) {
			h.Beyond = &b
		}
		if h.AtRisk != nil && !keep(h.AtRisk.Cause) {
			h.AtRisk = &AtRisk{}
		}
		place[h.ID] = len(j.Hops)
		j.Hops = append(j.Hops, h)
	}
	for _, e := range g.Edges {
		if keep(e.From) && keep(e.To) {
			j.Edges = append(j.Edges, e)
		}
	}
	for _, b := range boxes {
		h := g.Box(root, b.half.dir, b.team)
		more, stopped := b.search(keep, 1)
		h.Box = &Box{Side: b.half.dir, Continues: len(more) > 0 || stopped}
		j.Hops = append(j.Hops, h)
		slices.SortFunc(b.behind, func(a, b string) int { return cmp.Compare(place[a], place[b]) })
		from, to := b.near, b.behind
		if b.half.dir == Upstream {
			from, to = to, from
		}
		for _, id := range from {
			j.Edges = append(j.Edges, Edge{ID: id + ">" + h.ID, From: id, To: h.ID, Flow: FlowIdle})
		}
		for _, id := range to {
			j.Edges = append(j.Edges, Edge{ID: h.ID + ">" + id, From: h.ID, To: id, Flow: FlowIdle})
		}
	}
	return j, nil
}

// half is a walk from the root in one direction.
type half struct {
	dir  Direction
	hops map[string]Hop
	next map[string][]string
	// seen holds the visible hops reached, the root among them, and boxes the
	// teams whose hidden hops were.
	seen  map[string]bool
	boxes map[string]*box
}

// box is one team's hidden hops next to the hops of a half.
type box struct {
	half *half
	team string
	// near are the hops the box is joined to, hidden the hops it stands for,
	// and behind those drawn past it.
	near, hidden, behind []string
}

// reach marks every hop within depth steps of root, going through visible
// ones alone.
func (h *half) reach(root string, depth int) {
	h.seen, h.boxes = map[string]bool{root: true}, map[string]*box{}
	frontier := []string{root}
	for d := 0; d < depth && len(frontier) > 0; d++ {
		var following []string
		for _, id := range frontier {
			for _, n := range h.next[id] {
				if hop := h.hops[n]; hop.Role == RoleCollapsed {
					h.boxes[hop.Team] = &box{half: h, team: hop.Team}
				} else if !h.seen[n] {
					h.seen[n] = true
					following = append(following, n)
				}
			}
		}
		frontier = following
	}
}

// join ties each box to every hop reached that is next to it, in the order
// of hops, and returns the boxes by team.
func (h *half) join(hops []Hop) []*box {
	within := map[string]bool{}
	for _, hop := range hops {
		if !h.seen[hop.ID] {
			continue
		}
		for _, n := range h.next[hop.ID] {
			b := h.boxes[h.hops[n].Team]
			if h.hops[n].Role != RoleCollapsed || b == nil {
				continue
			}
			if len(b.near) == 0 || b.near[len(b.near)-1] != hop.ID {
				b.near = append(b.near, hop.ID)
			}
			if !within[n] {
				within[n] = true
				b.hidden = append(b.hidden, n)
			}
		}
	}
	var out []*box
	for _, b := range h.boxes {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b *box) int { return cmp.Compare(a.team, b.team) })
	return out
}

// left counts the neighbours of a hop that this half reached and the journey
// leaves out: each visible one, and each team without a box here.
func (h *half) left(id string, keep func(string) bool) int {
	if !h.seen[id] {
		return 0
	}
	n := 0
	teams := map[string]bool{}
	for _, to := range h.next[id] {
		switch hop := h.hops[to]; {
		case hop.Role != RoleCollapsed:
			if !keep(to) {
				n++
			}
		case h.boxes[hop.Team] == nil && !teams[hop.Team]:
			teams[hop.Team] = true
			n++
		}
	}
	return n
}

// search returns up to most visible hops that are not drawn and that the
// box's direction leads to through its team's hidden hops alone, nearest
// first and then by name. stopped says that it gave up at MostSearched.
func (b *box) search(drawn func(string) bool, most int) (found []string, stopped bool) {
	h, seen, searched := b.half, map[string]bool{}, 0
	for _, id := range b.hidden {
		seen[id] = true
	}
	for level := b.hidden; len(level) > 0 && len(found) < most && !stopped; {
		var near, following []string
		for _, id := range level {
			if searched == MostSearched {
				stopped = true
				break
			}
			searched++
			for _, n := range h.next[id] {
				if seen[n] {
					continue
				}
				seen[n] = true
				if hop := h.hops[n]; hop.Role != RoleCollapsed {
					if !drawn(n) {
						near = append(near, n)
					}
				} else if hop.Team == b.team {
					following = append(following, n)
				}
			}
		}
		slices.SortFunc(near, func(a, b string) int { return cmp.Or(cmp.Compare(h.hops[a].Name, h.hops[b].Name), cmp.Compare(a, b)) })
		found = append(found, near...)
		level = following
	}
	return found[:min(len(found), most)], stopped
}
