// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"cmp"
	"slices"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// Apply replaces each hop named by refs, its edges and what is known of its
// runs by what h, the store's answer for refs, holds of it. A hop absent
// from h is removed. An edge to a hop not held yet is dropped: that hop
// brings it when it is applied. So is an edge to a hop that h gives to
// another team than the one held: what is held of that hop is old, and would
// let the wrong people see the edge.
func (g *Graph) Apply(refs []store.HopRef, h store.Hops) {
	nodes := make([]*node, 0, len(h.Datasets)+len(h.Jobs))
	for i := range h.Datasets {
		nodes = append(nodes, datasetNode(h.Datasets[i]))
	}
	for i := range h.Jobs {
		nodes = append(nodes, jobNode(g.rules, h.Jobs[i], h.Runs[h.Jobs[i].Ref], h.Teams))
	}
	g.replace(refs, nodes, h.Edges, h.Teams)
}

// Name holds each hop of owners by its name and its team alone, until it is
// applied. topic tells by a dataset's name whether it is one. Edges reach a
// hop from the hops applied before it.
func (g *Graph) Name(owners map[store.HopRef]string, topic func(lineage.Ref) bool) {
	refs, nodes := make([]store.HopRef, 0, len(owners)), make([]*node, 0, len(owners))
	for r, team := range owners {
		var n *node
		if r.Kind == store.JobHop {
			n = unreadNode(g.rules, store.Job{Ref: r.Ref, Team: team})
		} else {
			n = datasetNode(store.Dataset{Ref: r.Ref, Team: team, Topic: topic(r.Ref)})
		}
		n.bare = true
		refs, nodes = append(refs, r), append(nodes, n)
	}
	g.replace(refs, nodes, nil, nil)
}

// Outline is Apply for an answer read without the runs of its jobs.
func (g *Graph) Outline(refs []store.HopRef, h store.Hops) {
	nodes := make([]*node, 0, len(h.Datasets)+len(h.Jobs))
	for _, d := range h.Datasets {
		nodes = append(nodes, datasetNode(d))
	}
	for _, j := range h.Jobs {
		nodes = append(nodes, unreadNode(g.rules, j))
	}
	g.replace(refs, nodes, h.Edges, h.Teams)
}

// Copy takes the hops named by refs, with their edges, from another graph.
// One that g holds already, or that from does not, is left alone.
func (g *Graph) Copy(from *Graph, refs []store.HopRef) {
	var missing []store.HopRef
	g.mu.RLock()
	for _, r := range refs {
		if _, ok := g.refs[r]; !ok {
			missing = append(missing, r)
		}
	}
	g.mu.RUnlock()
	var nodes []*node
	var edges []store.Edge
	teams := map[store.HopRef]string{}
	seen := map[pair]bool{}
	from.mu.RLock()
	for _, r := range missing {
		i, ok := from.refs[r]
		if !ok {
			continue
		}
		nodes = append(nodes, from.slots[i].node)
		for p, e := range from.edges(i) {
			if !seen[p] {
				seen[p] = true
				edges = append(edges, e)
				for _, k := range [2]int32{p.from, p.to} {
					teams[from.slots[k].ref] = from.slots[k].team
				}
			}
		}
	}
	from.mu.RUnlock()
	g.replace(missing, nodes, edges, teams)
}

// pair is an edge by its two ends, each one's place among the slots.
type pair struct{ from, to int32 }

// edges are those of the hop at i, as the store gives them.
func (g *Graph) edges(i int32) map[pair]store.Edge {
	s := &g.slots[i]
	out := make(map[pair]store.Edge, len(s.in)+len(s.out))
	add := func(from, to int32, e end) {
		edge := store.Edge{Job: g.slots[to].ref.Ref, Dataset: g.slots[from].ref.Ref, Access: store.Reads, FirstSeen: e.first, LastSeen: e.last}
		if g.slots[from].job != nil {
			edge.Job, edge.Dataset, edge.Access = edge.Dataset, edge.Job, store.Writes
		}
		out[pair{from, to}] = edge
	}
	for _, e := range s.in {
		add(e.to, i, e)
	}
	for _, e := range s.out {
		add(i, e.to, e)
	}
	return out
}

// replace puts nodes and edges in the place of the hops named by refs. teams
// are the owners of the edges' ends when they were read.
func (g *Graph) replace(refs []store.HopRef, nodes []*node, edges []store.Edge, teams map[store.HopRef]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.applied++
	g.changed.names = append(g.changed.names, refs...)
	named := make([]int32, 0, len(refs))
	for _, r := range refs {
		if i, ok := g.refs[r]; ok && g.slots[i].named != g.applied {
			g.slots[i].named = g.applied
			named = append(named, i)
			g.changed.add(i)
		}
	}
	g.detach(named)
	for _, n := range nodes {
		g.hold(n)
	}
	for _, i := range named {
		if g.slots[i].held != g.applied {
			g.remove(i)
		}
	}
	g.attach(edges, teams)
}

// NotOf returns the hops held that owners does not name, or gives another
// team.
func (g *Graph) NotOf(owners map[store.HopRef]string) []store.HopRef {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var refs []store.HopRef
	for r, i := range g.refs {
		if team, ok := owners[r]; !ok || team != g.slots[i].team {
			refs = append(refs, r)
		}
	}
	return refs
}

// Remove removes the hops named, and reports whether one was held.
func (g *Graph) Remove(refs []store.HopRef) bool {
	g.mu.RLock()
	held := slices.ContainsFunc(refs, func(r store.HopRef) bool { _, ok := g.refs[r]; return ok })
	g.mu.RUnlock()
	if held {
		g.Apply(refs, store.Hops{})
	}
	return held
}

func datasetNode(d store.Dataset) *node {
	r := datasetRef(d.Ref)
	return &node{id: idOf(r), ref: r, team: d.Team, first: d.FirstSeen, dataset: &d, judged: judged{late: never, due: never}}
}

func jobNode(rules health.Rules, j store.Job, runs []store.JobRun, teams map[store.HopRef]string) *node {
	r := jobRef(j.Ref)
	n := &node{id: idOf(r), ref: r, team: j.Team, first: j.FirstSeen, job: &j, judged: judge(rules, j.Kind, runs)}
	var own []store.JobRun
	for i, run := range runs {
		if run.Scheduled == nil || run.ScheduledJob == j.Ref {
			continue
		}
		if own == nil {
			own = slices.Clone(runs)
		}
		own[i].Scheduled, own[i].ScheduledJob = nil, lineage.Ref{}
		if by := (scheduler{run.ScheduledJob, teams[jobRef(run.ScheduledJob)]}); !slices.Contains(n.schedulers, by) {
			n.schedulers = append(n.schedulers, by)
		}
	}
	if own != nil {
		alone := judge(rules, j.Kind, own)
		n.alone = &alone
	}
	return n
}

// unreadNode is a job whose runs are not known.
func unreadNode(rules health.Rules, j store.Job) *node {
	n := jobNode(rules, j, nil, nil)
	n.facts.Unread = true
	return n
}

func judge(rules health.Rules, kind store.JobKind, runs []store.JobRun) judged {
	job := rules.NewJob("", kind, runs)
	k := judged{facts: job, failed: job.Failed(), rows: job.Facts.Rows, late: after(rules.LateAfter(job)), due: never}
	if kind == store.Batch {
		k.due = after(job.Facts.Due.Add(job.Cadence.Tolerance), job.Facts.HasDue)
	}
	return k
}

// unscheduled is what the runs of a job say by themselves.
func (n *node) unscheduled() *judged {
	if n.alone != nil {
		return n.alone
	}
	return &n.judged
}

// detach takes the edges of the hops named from both their ends.
func (g *Graph) detach(named []int32) {
	gone := func(e end) bool { return g.slots[e.to].named == g.applied }
	cleared := map[int32]bool{}
	for _, i := range named {
		s := &g.slots[i]
		for _, e := range slices.Concat(s.in, s.out) {
			if o := &g.slots[e.to]; o.named != g.applied && !cleared[e.to] {
				cleared[e.to] = true
				g.changed.add(e.to)
				o.in, o.out = slices.DeleteFunc(o.in, gone), slices.DeleteFunc(o.out, gone)
			}
		}
		s.in, s.out = nil, nil
	}
}

// hold puts n in the slot of its hop, or in a free one.
func (g *Graph) hold(n *node) {
	i, ok := g.refs[n.ref]
	if !ok {
		if last := len(g.free) - 1; last >= 0 {
			i, g.free = g.free[last], g.free[:last]
		} else {
			i = int32(len(g.slots)) //nolint:gosec // G115: a graph has far fewer hops than an int32 counts
			g.slots = append(g.slots, slot{})
		}
		g.refs[n.ref], g.ids[n.id] = i, i
	}
	s := &g.slots[i]
	s.node, s.named, s.held = n, g.applied, g.applied
	g.changed.add(i)
}

func (g *Graph) remove(i int32) {
	n := g.slots[i].node
	delete(g.refs, n.ref)
	delete(g.ids, n.id)
	g.slots[i] = slot{}
	g.free = append(g.free, i)
}

// attach adds the edges with an end named by this Apply to both their ends.
func (g *Graph) attach(edges []store.Edge, teams map[store.HopRef]string) {
	other := func(i int32) bool {
		team, known := teams[g.slots[i].ref]
		return known && team != g.slots[i].team
	}
	pairs := make([]pair, 0, len(edges))
	kept := make([]store.Edge, 0, len(edges))
	var grown []int32
	count := func(i int32) *slot {
		s := &g.slots[i]
		if s.moreIn == 0 && s.moreOut == 0 {
			grown = append(grown, i)
			g.changed.add(i)
		}
		return s
	}
	for _, e := range edges {
		j, held := g.refs[jobRef(e.Job)]
		d, known := g.refs[datasetRef(e.Dataset)]
		if !held || !known || g.slots[j].named != g.applied && g.slots[d].named != g.applied || other(j) || other(d) {
			continue
		}
		p := pair{d, j}
		if e.Access == store.Writes {
			p = pair{j, d}
		}
		count(p.from).moreOut++
		count(p.to).moreIn++
		pairs, kept = append(pairs, p), append(kept, e)
	}
	for _, i := range grown {
		s := &g.slots[i]
		s.in, s.out = room(s.in, s.moreIn), room(s.out, s.moreOut)
		s.moreIn, s.moreOut = 0, 0
	}
	for k, e := range kept {
		p, job := pairs[k], pairs[k].to
		if e.Access == store.Writes {
			job = p.from
		}
		// One edge is drawn to every viewer, so a schedule that one of them
		// may not know does not say for how long.
		edge := end{fades: after(g.rules.FadesAfter(g.slots[job].unscheduled().facts, e.LastSeen)), first: e.FirstSeen, last: e.LastSeen,
			unread: g.slots[job].facts.Unread}
		from, to := &g.slots[p.from], &g.slots[p.to]
		edge.to = p.to
		from.out = append(from.out, edge)
		edge.to = p.from
		to.in = append(to.in, edge)
	}
	for _, i := range grown {
		g.sort(g.slots[i].in)
		g.sort(g.slots[i].out)
	}
}

// room is ends with room for n more.
func room(ends []end, n int) []end {
	if n == 0 || cap(ends)-len(ends) >= n {
		return ends
	}
	return append(make([]end, 0, len(ends)+n), ends...)
}

// compare orders two edges of one hop, on the same side of it, as
// store.CompareEdges does.
func (g *Graph) compare(a, b end) int {
	return cmp.Or(a.first.Compare(b.first), store.CompareText(g.slots[a.to].ref.Ref, g.slots[b.to].ref.Ref))
}

func (g *Graph) sort(ends []end) {
	if !slices.IsSortedFunc(ends, g.compare) {
		slices.SortStableFunc(ends, g.compare)
	}
}
