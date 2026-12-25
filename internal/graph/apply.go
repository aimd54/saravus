// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
// brings it when it is applied.
func (g *Graph) Apply(refs []store.HopRef, h store.Hops) {
	nodes := make([]*node, 0, len(h.Datasets)+len(h.Jobs))
	for i := range h.Datasets {
		nodes = append(nodes, datasetNode(h.Datasets[i]))
	}
	for i := range h.Jobs {
		nodes = append(nodes, jobNode(g.rules, h.Jobs[i], h.Runs[h.Jobs[i].Ref]))
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.applied++
	named := make([]int32, 0, len(refs))
	for _, r := range refs {
		if i, ok := g.refs[r]; ok && g.slots[i].named != g.applied {
			g.slots[i].named = g.applied
			named = append(named, i)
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
	g.attach(h.Edges)
}

func datasetNode(d store.Dataset) *node {
	r := datasetRef(d.Ref)
	return &node{id: idOf(r), ref: r, team: d.Team, first: d.FirstSeen, dataset: &d, judged: judged{late: never, due: never}}
}

func jobNode(rules health.Rules, j store.Job, runs []store.JobRun) *node {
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
		if !slices.Contains(n.schedulers, run.ScheduledJob) {
			n.schedulers = append(n.schedulers, run.ScheduledJob)
		}
	}
	if own != nil {
		alone := judge(rules, j.Kind, own)
		n.alone = &alone
	}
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
}

func (g *Graph) remove(i int32) {
	n := g.slots[i].node
	delete(g.refs, n.ref)
	delete(g.ids, n.id)
	g.slots[i] = slot{}
	g.free = append(g.free, i)
}

// attach adds the edges with an end named by this Apply to both their ends.
func (g *Graph) attach(edges []store.Edge) {
	type pair struct{ from, to int32 }
	pairs := make([]pair, 0, len(edges))
	kept := make([]store.Edge, 0, len(edges))
	var grown []int32
	count := func(i int32) *slot {
		s := &g.slots[i]
		if s.moreIn == 0 && s.moreOut == 0 {
			grown = append(grown, i)
		}
		return s
	}
	for _, e := range edges {
		j, held := g.refs[jobRef(e.Job)]
		d, known := g.refs[datasetRef(e.Dataset)]
		if !held || !known || g.slots[j].named != g.applied && g.slots[d].named != g.applied {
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
		edge := end{fades: after(g.rules.FadesAfter(g.slots[job].unscheduled().facts, e.LastSeen)), first: e.FirstSeen, last: e.LastSeen}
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
