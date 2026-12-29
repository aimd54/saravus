// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// Hop is a hop the viewer sees.
type Hop struct {
	ID    string
	Class view.Class // Neighbour or Full
	// Dataset or Job is set. A neighbour's dataset does not say when it was
	// seen.
	Dataset *store.Dataset
	Job     *store.Job
	// Facts are of Job, without a name.
	Facts health.Job
	// Bare is true while only the name and the team of the hop are known.
	Bare bool
	// Links are the hop's edges that may tell this viewer anything, in the
	// store's order: every one of their own hop, and only those to their own
	// jobs of a neighbour.
	Links  []Link
	Beyond journey.Beyond
}

// Ref names the hop.
func (h Hop) Ref() store.HopRef {
	if h.Job != nil {
		return jobRef(h.Job.Ref)
	}
	return datasetRef(h.Dataset.Ref)
}

// Link is an edge at a drawn hop, whether or not its other end is drawn.
type Link struct {
	// Edge holds no job when the viewer may not read its name.
	Edge store.Edge
	Team string // of the other end
	Kind store.JobKind
	// Full is false for a job whose name the viewer may not read.
	Full bool
	// Faded is true only from Graph.Hop, for a job that once wrote the hop.
	Faded bool
	// Facts are of a job that writes the hop, without a name.
	Facts health.Job

	job *lineage.Ref
}

// Ask is the job of a dataset's link, even one whose name the viewer may
// not read: it is for asking the store and the metrics API, and never for
// writing. No other function gives a hidden job's name.
func (l Link) Ask() lineage.Ref { return *l.job }

// sight is the graph as one viewer sees it at one time. The graph is locked
// for reading while it is in use.
type sight struct {
	*scratch
	g *Graph
	v view.Viewer
	// clock is now or later.
	now, clock int64
}

// scratch is working space, kept between drawings.
type scratch struct {
	classed marks
	classes []view.Class
	// used is what the answer so far follows from.
	used Consulted
	// up, down and kept are the hops an Around draws, searched those a
	// search behind a box has met, and consulted those risk can come from.
	up, down, kept, searched, consulted marks
	// place is where a kept or consulted hop is in the drawing.
	place []int32
}

// marks is a set of slots that is emptied at once.
type marks struct {
	at    []uint32
	stamp uint32
}

// empty empties the set and gives it room for n slots.
func (m *marks) empty(n int) {
	m.stamp++
	if len(m.at) < n || m.stamp == 0 {
		m.at, m.stamp = make([]uint32, n), 1
	}
}

func (m *marks) has(i int32) bool { return m.at[i] == m.stamp }

// add reports whether i was not in the set.
func (m *marks) add(i int32) bool {
	if m.has(i) {
		return false
	}
	m.at[i] = m.stamp
	return true
}

// look locks the graph for reading until done is called.
func (g *Graph) look(v view.Viewer, now, clock time.Time) (s *sight, done func()) {
	g.mu.RLock()
	w := g.work.Get().(*scratch)
	n := len(g.slots)
	for _, m := range []*marks{&w.classed, &w.up, &w.down, &w.kept, &w.consulted} {
		m.empty(n)
	}
	if len(w.classes) < n {
		w.classes, w.place = make([]view.Class, n), make([]int32, n)
	}
	w.used = Consulted{hops: newSet(n)}
	return &sight{scratch: w, g: g, v: v, now: instant(now), clock: max(instant(now), instant(clock))}, func() {
		g.work.Put(w)
		g.mu.RUnlock()
	}
}

func (s *sight) at(i int32) *slot { return &s.g.slots[i] }

// faded reports whether an edge of a hop the viewer sees is no longer drawn.
// While its job's runs are not known, one stays between two hops they see.
func (s *sight) faded(e end) bool { return s.now > e.fades && (!e.unread || s.hidden(e.to)) }

// expired reports whether an edge no longer lets anybody see its other end.
// One whose job's runs are not known does so as early as they could make it.
func (s *sight) expired(e end) bool { return s.clock > e.fades }

// gone reports whether an edge of a hop the viewer sees leads nowhere for
// them: it has faded, or has expired and leads to a hidden hop.
func (s *sight) gone(e end) bool { return s.faded(e) || s.expired(e) && s.hidden(e.to) }

// owns reports whether the viewer sees a hop of team in full.
func (s *sight) owns(team string) bool { return s.v.Admin || s.v.Owns(team) }

// class says how much of a hop the viewer sees, by the rule of
// view.Classify.
func (s *sight) class(i int32) view.Class {
	if s.classed.add(i) {
		s.used.hops.add(i)
		s.classes[i] = s.classify(s.at(i))
	}
	return s.classes[i]
}

func (s *sight) classify(h *slot) view.Class {
	if s.owns(h.team) {
		return view.Full
	}
	if h.dataset != nil {
		for _, ends := range [][]end{h.in, h.out} {
			for _, e := range ends {
				if !s.expired(e) && s.owns(s.at(e.to).team) {
					return view.Neighbour
				}
			}
		}
	}
	return view.Hidden
}

func (s *sight) hidden(i int32) bool { return s.class(i) == view.Hidden }

// find gives a hop the viewer sees.
func (s *sight) find(id string) (int32, error) {
	if key, ok := parseID(id); ok {
		if i, ok := s.g.ids[key]; ok && !s.hidden(i) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%w: %s", journey.ErrNotFound, id)
}

// first is when a hop was first seen, as far as the viewer may know: a
// neighbour's by the edges of their own jobs.
func (s *sight) first(i int32) time.Time {
	h := s.at(i)
	if s.class(i) != view.Neighbour {
		return h.first
	}
	var first time.Time
	found := false
	for _, ends := range [][]end{h.in, h.out} {
		for _, e := range ends {
			if !s.faded(e) && s.owns(s.at(e.to).team) && (!found || e.first.Before(first)) {
				first, found = e.first, true
			}
		}
	}
	return first
}

// order sorts hops by when they were first seen, then by name, so that a
// layout seeded with this order keeps old hops in place as new ones arrive.
func (s *sight) order(hops []int32) {
	type key struct {
		first time.Time
		hop   int32
	}
	keys := make([]key, len(hops))
	for k, i := range hops {
		keys[k] = key{s.first(i), i}
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := a.first.Compare(b.first); c != 0 {
			return c
		}
		x, y := s.at(a.hop).ref, s.at(b.hop).ref
		return cmp.Or(cmp.Compare(x.Namespace, y.Namespace), cmp.Compare(x.Name, y.Name), cmp.Compare(x.Kind, y.Kind))
	})
	for k := range keys {
		hops[k] = keys[k].hop
	}
}

// bad reports whether what is recorded of a visible hop makes it late or
// failed, as health.Rules judges it: a table once a job writing it is past
// due, which only one that has completed a run can be. Another team's table
// never is, nor one known by its name alone, whose other writers may not be
// known yet.
func (s *sight) bad(i int32) bool {
	h := s.at(i)
	if h.job != nil {
		return h.failed || s.now > s.judged(h).late
	}
	if h.bare || h.dataset.Topic || s.class(i) != view.Full {
		return false
	}
	rows := slices.ContainsFunc(h.in, func(e end) bool { return !s.faded(e) && s.at(e.to).rows })
	if !rows && slices.ContainsFunc(h.in, func(e end) bool { return e.unread }) {
		return false
	}
	return slices.ContainsFunc(h.in, func(e end) bool {
		w := s.at(e.to)
		return !s.faded(e) && (w.rows || !rows) && s.now > s.judged(w).due
	})
}

// hop copies out a hop the viewer sees. With faded, a dataset's links hold
// every job that wrote it.
func (s *sight) hop(i int32, faded bool) Hop {
	n, class := s.at(i), s.class(i)
	h := Hop{ID: n.id.String(), Class: class, Bare: n.bare}
	if n.job != nil {
		j := *n.job
		h.Job, h.Facts = &j, s.facts(n)
	} else {
		d := *n.dataset
		if class == view.Neighbour {
			d.FirstSeen, d.LastSeen = time.Time{}, time.Time{}
		}
		h.Dataset = &d
	}
	h.Links = s.links(i, faded)
	return h
}

// links merges the two sides of a hop in the store's order.
func (s *sight) links(i int32, faded bool) []Link {
	n := s.at(i)
	reads, writes := n.out, n.in
	if n.job != nil {
		reads, writes, faded = n.in, n.out, false
	}
	count := func(e end) bool {
		if n.job != nil {
			return !s.gone(e)
		}
		return s.class(i) == view.Full || s.owns(s.at(e.to).team)
	}
	out := make([]Link, 0, len(reads)+len(writes))
	for len(reads) > 0 || len(writes) > 0 {
		access, from := store.Reads, &reads
		if len(reads) == 0 || len(writes) > 0 && s.g.compare(writes[0], reads[0]) < 0 {
			access, from = store.Writes, &writes
		}
		e := (*from)[0]
		*from = (*from)[1:]
		// A job may have written the viewer's dataset at any time, as the
		// dataset's history says, so an unread one always counts.
		if old := s.faded(e) && (!e.unread || n.job != nil || access == store.Reads); count(e) && (!old || faded && access == store.Writes) {
			l := s.link(n, e, access)
			l.Faded = old
			out = append(out, l)
		}
	}
	return out
}

// link is the edge e of n as the viewer may read it. Every Link is made
// here.
func (s *sight) link(n *slot, e end, access store.Access) Link {
	o := s.at(e.to)
	l := Link{Team: o.team, Full: true, Edge: store.Edge{Access: access, FirstSeen: e.first, LastSeen: e.last}}
	if n.job != nil {
		l.Edge.Job, l.Edge.Dataset, l.job = n.ref.Ref, o.ref.Ref, &n.ref.Ref
		return l
	}
	l.Edge.Dataset, l.Kind, l.job = n.ref.Ref, o.job.Kind, &o.ref.Ref
	if l.Full = s.owns(o.team); l.Full {
		l.Edge.Job = o.ref.Ref
	}
	if access == store.Writes {
		l.Facts = s.facts(o)
	}
	return l
}

// judged is what the viewer may know of a job. A schedule taken from other
// jobs counts when each is one whose name they may read, or is of the job's
// own team, whose runs already say when it runs. It must have come from the
// team that has the other job.
func (s *sight) judged(n *slot) *judged {
	if s.v.Admin {
		return &n.judged
	}
	for _, by := range n.schedulers {
		o := s.source(n, by.job, by.team)
		if o == nil || !s.v.Owns(o.team) && (o.team == owner.Unowned || o.team != n.team) {
			return n.alone
		}
	}
	return &n.judged
}

// source is the job that a run of n took a reason or a schedule from, which
// team owned when that was read. It is nil when it is not held, or held of
// another team. A job nobody owned then may have gained a team since, which is
// so when it was read after n.
func (s *sight) source(n *slot, job lineage.Ref, team string) *slot {
	i, ok := s.g.refs[jobRef(job)]
	if !ok {
		s.used.absent = append(s.used.absent, jobRef(job))
		return nil
	}
	s.used.hops.add(i)
	if o := s.at(i); o.team == team || team == owner.Unowned && o.held > n.held {
		return o
	}
	return nil
}

// facts are a copy of what is known of a job, without what the viewer may
// not read: the run IDs, the engine's own among them, errors and rows of a hidden job, and the error and
// the schedule a run takes from one.
func (s *sight) facts(n *slot) health.Job {
	job, full := s.judged(n).facts, s.owns(n.team)
	secret := func(r health.RunFacts) bool {
		return !full || r.Reason != "" && !s.reads(n, r)
	}
	job.Facts = job.Facts.Clone()
	for _, r := range []*health.RunFacts{&job.Facts.Newest, &job.Facts.Ended} {
		if secret(*r) {
			r.Reason, r.ReasonJob = "", lineage.Ref{}
		}
		r.ReasonTeam = "" // which may be the one of an earlier read
		if !full {
			r.ID, r.EngineID, r.Rows = "", "", nil
		}
	}
	return job
}

// reads reports whether the viewer may read the reason that a run of n has.
// The job that gave it must be theirs, and have been when it was read, unless
// nobody owned it then.
func (s *sight) reads(n *slot, r health.RunFacts) bool {
	if s.v.Admin {
		return true
	}
	o := s.source(n, r.ReasonJob, r.ReasonTeam)
	return o != nil && s.v.Owns(o.team)
}
