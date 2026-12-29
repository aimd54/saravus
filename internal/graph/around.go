// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// Query asks for a journey, as journey.Graph.Walk does.
type Query struct {
	Viewer view.Viewer
	// Now is when the hops are judged. Clock is the time it is, when that is
	// later: what the viewer sees through an edge goes once it has faded by
	// either.
	Now, Clock time.Time
	Root       string
	Direction  journey.Direction
	Depth      int
	Through    []journey.Through
}

// Drawing is a part of the graph as a viewer sees it. It is a copy, which
// a later Apply does not change.
type Drawing struct {
	Hops  []Hop  // in the graph's order
	Edges []Edge // between Hops, in the store's order; only from Around
	Boxes []Box  // the upstream ones first, then by team
	// Consulted is what the drawing follows from beside its Query. It names
	// hops hidden from the viewer, and is for Changed.Meets alone.
	Consulted Consulted
	// Applied is how many changes the graph had taken.
	Applied uint64

	risk risk
}

// Edge joins two of a drawing's hops by their indices.
type Edge struct {
	From, To int
	Access   store.Access
}

// Box stands for a team's hidden hops on one side of the root.
type Box struct {
	Side      journey.Direction
	Team      string
	Continues bool
	// Near are the hops the box is joined to, and Behind those drawn past
	// it, by their indices.
	Near, Behind []int
}

// Around draws the journey that journey.Graph.Walk describes. It gives
// journey.ErrNotFound for a root the viewer does not see.
func (g *Graph) Around(q Query) (*Drawing, error) {
	s, done := g.look(q.Viewer, q.Now, q.Clock)
	defer done()
	root, err := s.find(q.Root)
	if err != nil {
		return nil, err
	}
	if q.Depth < 1 {
		return nil, fmt.Errorf("depth %d: must be at least 1", q.Depth)
	}
	up, down := &half{sight: s, side: journey.Upstream, seen: &s.up}, &half{sight: s, side: journey.Downstream, seen: &s.down}
	switch q.Direction {
	case journey.Upstream:
		up.reach(root, q.Depth)
	case journey.Downstream:
		down.reach(root, q.Depth)
	case journey.Both:
		up.reach(root, q.Depth)
		down.reach(root, q.Depth)
	default:
		return nil, fmt.Errorf("unknown direction %q", q.Direction)
	}

	var hops []int32
	for _, i := range slices.Concat(up.reached, down.reached) {
		if s.kept.add(i) {
			hops = append(hops, i)
		}
	}
	s.order(hops)
	boxes := slices.Concat(up.join(hops), down.join(hops))
	// Every box is opened on the hops reached alone, so that two can show
	// the same hop.
	for _, b := range boxes {
		if slices.Contains(q.Through, journey.Through{Side: b.half.side, Team: b.team}) {
			b.behind, _ = b.search(journey.MostOpened)
		}
	}
	reached := len(hops)
	for _, b := range boxes {
		for _, i := range b.behind {
			if s.kept.add(i) {
				hops = append(hops, i)
			}
		}
	}
	if len(hops) > reached {
		s.order(hops)
	}

	d := &Drawing{Hops: make([]Hop, len(hops))}
	for k, i := range hops {
		s.place[i] = int32(k) //nolint:gosec // G115: a graph has far fewer hops than an int32 counts
	}
	for k, i := range hops {
		d.Hops[k] = s.hop(i, false)
		d.Hops[k].Beyond = journey.Beyond{Upstream: up.left(i), Downstream: down.left(i)}
	}
	d.Edges = s.edges(hops)
	for _, b := range boxes {
		more, stopped := b.search(1)
		d.Boxes = append(d.Boxes, Box{Side: b.half.side, Team: b.team, Continues: len(more) > 0 || stopped,
			Near: s.places(b.near), Behind: s.places(b.behind)})
	}
	d.risk = s.risks(hops)
	d.Consulted, d.Applied = s.used, g.applied
	return d, nil
}

// places are the sorted indices of hops in the drawing.
func (s *sight) places(hops []int32) []int {
	out := make([]int, len(hops))
	for k, i := range hops {
		out[k] = int(s.place[i])
	}
	slices.Sort(out)
	return out
}

// edges are those between the kept hops.
func (s *sight) edges(hops []int32) []Edge {
	type edge struct {
		store.Edge
		drawn Edge
	}
	var found []edge
	for k, i := range hops {
		n := s.at(i)
		if n.job == nil {
			continue
		}
		for _, e := range n.in {
			if o := s.at(e.to); !s.faded(e) && s.kept.has(e.to) {
				found = append(found, edge{store.Edge{Job: n.ref.Ref, Dataset: o.ref.Ref, Access: store.Reads, FirstSeen: e.first},
					Edge{From: int(s.place[e.to]), To: k, Access: store.Reads}})
			}
		}
		for _, e := range n.out {
			if o := s.at(e.to); !s.faded(e) && s.kept.has(e.to) {
				found = append(found, edge{store.Edge{Job: n.ref.Ref, Dataset: o.ref.Ref, Access: store.Writes, FirstSeen: e.first},
					Edge{From: k, To: int(s.place[e.to]), Access: store.Writes}})
			}
		}
	}
	slices.SortFunc(found, func(a, b edge) int { return store.CompareEdges(a.Edge, b.Edge) })
	out := make([]Edge, len(found))
	for k, e := range found {
		out[k] = e.drawn
	}
	return out
}

// half is a walk from the root in one direction.
type half struct {
	*sight
	side journey.Direction
	// seen holds the visible hops reached, the root among them; reached lists
	// them. boxes are the teams whose hidden hops were met.
	seen    *marks
	reached []int32
	boxes   map[string]*box
}

// box is one team's hidden hops next to the hops of a half.
type box struct {
	half *half
	team string
	// near are the hops the box is joined to, hidden the hops it stands for,
	// and behind those drawn past it.
	near, hidden, behind []int32
}

// next is what a hop leads to, faded edges included.
func (h *half) next(i int32) []end {
	if h.side == journey.Upstream {
		return h.at(i).in
	}
	return h.at(i).out
}

// reach marks every hop within depth steps of root, going through visible
// ones alone.
func (h *half) reach(root int32, depth int) {
	h.boxes = map[string]*box{}
	h.seen.add(root)
	h.reached = []int32{root}
	for from := 0; depth > 0 && from < len(h.reached); depth-- {
		frontier := h.reached[from:]
		from = len(h.reached)
		for _, i := range frontier {
			for _, e := range h.next(i) {
				switch {
				case h.gone(e):
				case h.hidden(e.to):
					if team := h.at(e.to).team; h.boxes[team] == nil {
						h.boxes[team] = &box{half: h, team: team}
					}
				case h.seen.add(e.to):
					h.reached = append(h.reached, e.to)
				}
			}
		}
	}
}

// join ties each box to every hop reached that is next to it, in the order
// of hops, and returns the boxes by team.
func (h *half) join(hops []int32) []*box {
	h.searched.empty(len(h.g.slots))
	for _, i := range hops {
		if !h.seen.has(i) {
			continue
		}
		for _, e := range h.next(i) {
			if h.gone(e) || !h.hidden(e.to) {
				continue
			}
			b := h.boxes[h.at(e.to).team]
			if b == nil {
				continue
			}
			if len(b.near) == 0 || b.near[len(b.near)-1] != i {
				b.near = append(b.near, i)
			}
			if h.searched.add(e.to) {
				b.hidden = append(b.hidden, e.to)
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

// left counts the neighbours of a hop that this half reached and the
// journey leaves out: each visible one, and each team without a box here.
func (h *half) left(i int32) int {
	if !h.seen.has(i) {
		return 0
	}
	n := 0
	var teams map[string]bool
	for _, e := range h.next(i) {
		switch {
		case h.gone(e):
		case !h.hidden(e.to):
			if !h.kept.has(e.to) {
				n++
			}
		default:
			if team := h.at(e.to).team; h.boxes[team] == nil && !teams[team] {
				if teams == nil {
					teams = map[string]bool{}
				}
				teams[team] = true
				n++
			}
		}
	}
	return n
}

// search returns up to most visible hops that are not kept and that the
// box's direction leads to through its team's hidden hops alone, nearest
// first and then by name. stopped says that it gave up at
// journey.MostSearched.
func (b *box) search(most int) (found []int32, stopped bool) {
	h, searched := b.half, 0
	h.searched.empty(len(h.g.slots))
	for _, i := range b.hidden {
		h.searched.add(i)
	}
	for level := b.hidden; len(level) > 0 && len(found) < most && !stopped; {
		var near, following []int32
		for _, i := range level {
			if searched == journey.MostSearched {
				stopped = true
				break
			}
			searched++
			for _, e := range h.next(i) {
				if h.expired(e) || !h.searched.add(e.to) {
					continue
				}
				if !h.hidden(e.to) {
					if !h.kept.has(e.to) {
						near = append(near, e.to)
					}
				} else if h.at(e.to).team == b.team {
					following = append(following, e.to)
				}
			}
		}
		slices.SortFunc(near, func(x, y int32) int {
			a, b := h.at(x), h.at(y)
			return cmp.Or(cmp.Compare(a.ref.Name, b.ref.Name), cmp.Compare(a.id.kind, b.id.kind), bytes.Compare(a.id.hash[:], b.id.hash[:]))
		})
		found = append(found, near...)
		level = following
	}
	return found[:min(len(found), most)], stopped
}
