// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package graph

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

var noon = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

// lake is what a store holds, to be changed by hand.
type lake struct {
	datasets map[lineage.Ref]store.Dataset
	jobs     map[lineage.Ref]store.Job
	edges    []store.Edge
	runs     map[lineage.Ref][]store.JobRun
}

func newLake() *lake {
	return &lake{datasets: map[lineage.Ref]store.Dataset{}, jobs: map[lineage.Ref]store.Job{}, runs: map[lineage.Ref][]store.JobRun{}}
}

// table and job name a hop by its team and its name.
func table(name string) lineage.Ref     { return lineage.Ref{Namespace: "lake", Name: name} }
func job(team, name string) lineage.Ref { return lineage.Ref{Namespace: team, Name: name} }

func (l *lake) table(team, name string, first time.Time) lineage.Ref {
	r := table(name)
	l.datasets[r] = store.Dataset{Ref: r, Team: team, FirstSeen: first, LastSeen: first}
	return r
}

// job is a batch job whose only run ended an hour before noon.
func (l *lake) job(team, name string, outcome store.Outcome) lineage.Ref {
	r, end := job(team, name), noon.Add(-time.Hour)
	start, rows := end.Add(-time.Minute), int64(7)
	l.jobs[r] = store.Job{Ref: r, Team: team, Kind: store.Batch, FirstSeen: noon.Add(-24 * time.Hour), LastSeen: end}
	l.runs[r] = []store.JobRun{{Run: store.Run{ID: "run of " + name, EngineID: "engine of " + name, Job: r, Start: &start, End: &end, Rows: &rows, Outcome: outcome}}}
	return r
}

// join records an edge seen first and last at at.
func (l *lake) join(j lineage.Ref, access store.Access, d lineage.Ref, at time.Time) {
	l.edges = append(l.edges, store.Edge{Job: j, Dataset: d, Access: access, FirstSeen: at, LastSeen: at})
}

// hops is what store.Hops answers for refs.
func (l *lake) hops(refs []store.HopRef) store.Hops {
	named := map[store.HopRef]bool{}
	for _, r := range refs {
		named[r] = true
	}
	h := store.Hops{Runs: map[lineage.Ref][]store.JobRun{}}
	for _, d := range l.datasets {
		if named[datasetRef(d.Ref)] {
			h.Datasets = append(h.Datasets, d)
		}
	}
	for _, j := range l.jobs {
		if named[jobRef(j.Ref)] {
			h.Jobs = append(h.Jobs, j)
			h.Runs[j.Ref] = l.runs[j.Ref]
		}
	}
	for _, e := range l.edges {
		if named[jobRef(e.Job)] || named[datasetRef(e.Dataset)] {
			h.Edges = append(h.Edges, e)
		}
	}
	slices.SortFunc(h.Edges, store.CompareEdges)
	return h
}

func (l *lake) all() []store.HopRef {
	var refs []store.HopRef
	for r := range l.datasets {
		refs = append(refs, datasetRef(r))
	}
	for r := range l.jobs {
		refs = append(refs, jobRef(r))
	}
	slices.SortFunc(refs, store.CompareHops)
	return refs
}

func (l *lake) graph() *Graph {
	g := New(health.Defaults())
	refs := l.all()
	g.Apply(refs, l.hops(refs))
	return g
}

// sound fails the test unless both indexes name live slots, every edge is
// held by both its ends, and each list is in the store's order.
func sound(t *testing.T, g *Graph) {
	t.Helper()
	live := 0
	for k := range g.slots {
		i, s := int32(k), &g.slots[k]
		if s.node == nil {
			if len(s.in)+len(s.out) > 0 || !slices.Contains(g.free, i) {
				t.Fatalf("slot %d without a hop has edges, or is not free", i)
			}
			continue
		}
		live++
		if g.refs[s.ref] != i || g.ids[s.id] != i {
			t.Fatalf("the indexes do not name slot %d for %v", i, s.ref)
		}
		if s.moreIn != 0 || s.moreOut != 0 {
			t.Fatalf("%v is left waiting for edges", s.ref)
		}
		for _, side := range []struct{ here, there func(*slot) []end }{
			{func(s *slot) []end { return s.in }, func(s *slot) []end { return s.out }},
			{func(s *slot) []end { return s.out }, func(s *slot) []end { return s.in }},
		} {
			ends := side.here(s)
			if !slices.IsSortedFunc(ends, g.compare) {
				t.Fatalf("the edges of %v are out of order", s.ref)
			}
			for _, e := range ends {
				back := e
				back.to = i
				n := 0
				for _, o := range side.there(&g.slots[e.to]) {
					if o == back {
						n++
					}
				}
				if g.slots[e.to].node == nil || n != 1 {
					t.Fatalf("an edge of %v is held %d times by its other end", s.ref, n)
				}
			}
		}
	}
	if live != len(g.refs) || live != len(g.ids) || live+len(g.free) != len(g.slots) {
		t.Fatalf("%d hops, %d and %d in the indexes, %d free of %d slots", live, len(g.refs), len(g.ids), len(g.free), len(g.slots))
	}
}

// joined lists a hop's edges as an admin sees them.
func joined(t *testing.T, g *Graph, r store.HopRef) []string {
	t.Helper()
	d, err := g.Hop(view.Everything(), noon, ID(r))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range d.Hops[0].Links {
		out = append(out, fmt.Sprintf("%s %s %s", l.Edge.Job.Name, l.Edge.Access, l.Edge.Dataset.Name))
	}
	return out
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

func TestApplyReplacesWhatItNames(t *testing.T) {
	l := newLake()
	a, b := l.table("team-a", "a", noon), l.table("team-a", "b", noon)
	load, copied := l.job("team-a", "load", store.Completed), l.job("team-a", "copy", store.Completed)
	at := noon.Add(-time.Hour)
	l.join(load, store.Writes, a, at)
	l.join(copied, store.Reads, a, at)
	l.join(copied, store.Writes, b, at)
	l.join(copied, store.Writes, a, at) // it reads and writes one table
	g := l.graph()
	sound(t, g)
	equal(t, "a", joined(t, g, datasetRef(a)), []string{"copy reads a", "copy writes a", "load writes a"})
	equal(t, "copy", joined(t, g, jobRef(copied)), []string{"copy reads a", "copy writes a", "copy writes b"})

	// A hop takes another row and loses an edge, at both ends.
	d := l.datasets[a]
	d.Team = "team-b"
	l.datasets[a] = d
	l.edges = slices.DeleteFunc(l.edges, func(e store.Edge) bool { return e.Job == copied && e.Dataset == a && e.Access == store.Reads })
	g.Apply([]store.HopRef{datasetRef(a)}, l.hops([]store.HopRef{datasetRef(a)}))
	sound(t, g)
	equal(t, "a", joined(t, g, datasetRef(a)), []string{"copy writes a", "load writes a"})
	equal(t, "copy", joined(t, g, jobRef(copied)), []string{"copy writes a", "copy writes b"})
	if h, err := g.Hop(view.Everything(), noon, ID(datasetRef(a))); err != nil || h.Hops[0].Dataset.Team != "team-b" {
		t.Errorf("a keeps its old team: %v", err)
	}

	// A hop is removed, and another takes its slot.
	slot := g.refs[jobRef(copied)]
	delete(l.jobs, copied)
	l.edges = slices.DeleteFunc(l.edges, func(e store.Edge) bool { return e.Job == copied })
	g.Apply([]store.HopRef{jobRef(copied)}, l.hops([]store.HopRef{jobRef(copied)}))
	sound(t, g)
	if _, err := g.Hop(view.Everything(), noon, ID(jobRef(copied))); err == nil {
		t.Error("copy is still held")
	}
	equal(t, "b", joined(t, g, datasetRef(b)), []string(nil))
	next := l.job("team-a", "next", store.Failed)
	l.join(next, store.Writes, b, at)
	g.Apply([]store.HopRef{jobRef(next)}, l.hops([]store.HopRef{jobRef(next)}))
	sound(t, g)
	if g.refs[jobRef(next)] != slot {
		t.Errorf("next is in slot %d, and %d was free", g.refs[jobRef(next)], slot)
	}
	equal(t, "b", joined(t, g, datasetRef(b)), []string{"next writes b"})
}

func TestAnEdgeWaitsForBothItsHops(t *testing.T) {
	l := newLake()
	a, load := l.table("team-a", "a", noon), l.job("team-a", "load", store.Completed)
	l.join(load, store.Writes, a, noon.Add(-time.Hour))
	g := New(health.Defaults())
	first := []store.HopRef{datasetRef(a)}
	g.Apply(first, l.hops(first))
	sound(t, g)
	equal(t, "a alone", joined(t, g, datasetRef(a)), []string(nil))
	second := []store.HopRef{jobRef(load)}
	g.Apply(second, l.hops(second))
	sound(t, g)
	equal(t, "a", joined(t, g, datasetRef(a)), []string{"load writes a"})
}

// The text of two names is compared, so a slash in a namespace counts.
func TestEdgesFollowTheStoresOrder(t *testing.T) {
	l := newLake()
	a := l.table("team-a", "a", noon)
	one, two := lineage.Ref{Namespace: "x", Name: "z"}, lineage.Ref{Namespace: "x!", Name: "a"}
	for _, r := range []lineage.Ref{one, two} {
		l.jobs[r] = store.Job{Ref: r, Team: "team-a", Kind: store.Batch, FirstSeen: noon}
		l.join(r, store.Reads, a, noon)
	}
	g := l.graph()
	sound(t, g)
	// "x!/a" comes before "x/z", though "x" comes before "x!".
	equal(t, "a", joined(t, g, datasetRef(a)), []string{"a reads a", "z reads a"})
}

func TestIDs(t *testing.T) {
	id := ID(jobRef(job("team-a", "load")))
	if id != "j-70a9dfdab25a4bc4805d721f98124f40" {
		t.Errorf("the ID is %s", id)
	}
	if got, ok := parseID(id); !ok || got.String() != id {
		t.Errorf("%s reads as %v, %v", id, got, ok)
	}
	for _, s := range []string{"", "j-", id[1:], id + "0", "J" + id[1:], "x" + id[1:], id[:2] + "70A9" + id[6:], id[:2] + "zz" + id[4:], "j+" + id[2:]} {
		if got, ok := parseID(s); ok {
			t.Errorf("%q reads as %v", s, got)
		}
		if _, err := New(health.Defaults()).Hop(view.Everything(), noon, s); err == nil {
			t.Errorf("%q names a hop", s)
		}
	}
}

// randomLake has cycles, faded edges, ties, and hidden and visible hops. A
// hop's name starts with its team's.
func randomLake(r *rand.Rand) *lake {
	l := newLake()
	for i := range 4 + r.IntN(14) {
		l.change(r, i)
	}
	return l
}

var teams = []string{"team-a", "team-b", "team-c", "unowned"}

// change adds hop i, or puts it anew with other edges, and gives the hops
// that a store would note.
func (l *lake) change(r *rand.Rand, i int) []store.HopRef {
	team := teams[i%len(teams)]
	name := fmt.Sprintf("%s canary%03d", team, i)
	if i%2 == i/len(teams)%2 {
		ref := l.table(team, name, noon.Add(-time.Duration(r.IntN(5))*time.Hour))
		d := l.datasets[ref]
		d.Topic = r.IntN(8) == 0
		l.datasets[ref] = d
		return []store.HopRef{datasetRef(ref)}
	}
	ref := job(team, name)
	noted := []store.HopRef{jobRef(ref)}
	for _, e := range l.edges {
		if e.Job == ref {
			noted = append(noted, datasetRef(e.Dataset))
		}
	}
	l.edges = slices.DeleteFunc(l.edges, func(e store.Edge) bool { return e.Job == ref })
	outcome := []store.Outcome{store.Completed, store.Failed, store.Aborted, store.Running}[r.IntN(4)]
	l.job(team, name, outcome)
	run := &l.runs[ref][0]
	switch outcome {
	case store.Running:
		run.End = nil
	case store.Failed, store.Aborted:
		above := job(team, name)
		if others := slices.SortedFunc(maps.Keys(l.jobs), store.CompareText); r.IntN(2) == 0 {
			above = others[r.IntN(len(others))]
		}
		run.Reason, run.ReasonJob = "reason of "+above.Name, above
	}
	if r.IntN(3) == 0 {
		rows := int64(3)
		run.Rows = &rows
	}
	j := l.jobs[ref]
	j.Kind = []store.JobKind{store.Batch, store.Batch, store.Stream, store.Dashboard}[r.IntN(4)]
	l.jobs[ref] = j
	tables := slices.SortedFunc(maps.Keys(l.datasets), store.CompareText)
	for k := 0; k < 1+r.IntN(4) && len(tables) > 0; k++ {
		e := store.Edge{Job: ref, Dataset: tables[r.IntN(len(tables))], Access: []store.Access{store.Reads, store.Writes}[r.IntN(2)]}
		if slices.ContainsFunc(l.edges, func(o store.Edge) bool {
			return o.Job == e.Job && o.Dataset == e.Dataset && o.Access == e.Access
		}) {
			continue
		}
		e.FirstSeen = noon.Add(-time.Duration(r.IntN(3)) * time.Hour)
		e.LastSeen = e.FirstSeen
		if r.IntN(5) == 0 {
			e.FirstSeen = e.FirstSeen.Add(-100 * 24 * time.Hour)
			e.LastSeen = e.FirstSeen
		}
		l.edges = append(l.edges, e)
		noted = append(noted, datasetRef(e.Dataset))
	}
	return noted
}

func (l *lake) remove(ref store.HopRef) []store.HopRef {
	noted := []store.HopRef{ref}
	l.edges = slices.DeleteFunc(l.edges, func(e store.Edge) bool {
		switch ref {
		case jobRef(e.Job):
			noted = append(noted, datasetRef(e.Dataset))
		case datasetRef(e.Dataset):
			noted = append(noted, jobRef(e.Job))
		default:
			return false
		}
		return true
	})
	if ref.Kind == store.JobHop {
		delete(l.jobs, ref.Ref)
	} else {
		delete(l.datasets, ref.Ref)
	}
	return noted
}

var viewers = []view.Viewer{{}, {Teams: []string{"team-a"}}, {Teams: []string{"team-b", "unowned"}}, {Teams: []string{"team-a", "team-c"}}, {Admin: true}}

// drawings is everything g draws for v, with the causes of risk.
func drawings(t *testing.T, g *Graph, refs []store.HopRef, v view.Viewer, through []journey.Through) []any {
	t.Helper()
	var out []any
	add := func(d *Drawing) {
		states := make([]journey.State, len(d.Hops))
		for i, h := range d.Hops {
			if h.Job != nil {
				states[i] = health.Defaults().Job(h.Facts, noon).State
			}
		}
		out = append(out, d.Hops, d.Edges, d.Boxes, d.Risk(states))
	}
	add(g.Ends(v, noon))
	for _, r := range refs {
		d, err := g.Hop(v, noon, ID(r))
		if out = append(out, fmt.Sprint(err)); err == nil {
			add(d)
		}
		d, err = g.Around(Query{Viewer: v, Now: noon, Root: ID(r), Direction: journey.Both, Depth: 3, Through: through})
		if out = append(out, fmt.Sprint(err)); err == nil {
			add(d)
		}
	}
	return out
}

// A graph brought level change by change draws what one made at once does.
func TestAGraphKeptUpEqualsOneMadeAtOnce(t *testing.T) {
	removed := 0
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 3))
		l := randomLake(r)
		g := l.graph()
		for step := range 8 {
			var noted []store.HopRef
			for range 1 + r.IntN(3) {
				if all := l.all(); r.IntN(4) == 0 && len(all) > 0 {
					noted = append(noted, l.remove(all[r.IntN(len(all))])...)
					removed++
				} else {
					noted = append(noted, l.change(r, r.IntN(20))...)
				}
			}
			g.Apply(noted, l.hops(noted))
			sound(t, g)
			fresh := l.graph()
			for _, v := range viewers {
				got, want := drawings(t, g, l.all(), v, nil), drawings(t, fresh, l.all(), v, nil)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("seed %d, step %d, seen by %v:\n got %+v\nwant %+v", seed, step, v.Teams, got, want)
				}
			}
		}
	}
	if removed < 100 {
		t.Errorf("only %d hops removed", removed)
	}
}

func TestInstantsTooFarToWrite(t *testing.T) {
	far := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	got := []int64{instant(time.Time{}), instant(noon), instant(far), after(noon, false)}
	if !slices.IsSortedFunc(got, cmp.Compare[int64]) || got[1] != noon.UnixNano() || got[2] != never {
		t.Errorf("instants %v", got)
	}
}
