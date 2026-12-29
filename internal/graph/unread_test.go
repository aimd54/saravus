// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// partly is l as a load leaves it that read some hops whole, some without
// runs, and of the others only the owner.
func (l *lake) partly(read, outlined []store.HopRef) *Graph {
	g := New(health.Defaults())
	owners := map[store.HopRef]string{}
	for r, d := range l.datasets {
		owners[datasetRef(r)] = d.Team
	}
	for r, j := range l.jobs {
		owners[jobRef(r)] = j.Team
	}
	g.Name(owners, store.TopicByName)
	g.Apply(read, l.hops(read))
	h := l.hops(outlined)
	h.Runs = nil
	g.Outline(outlined, h)
	return g
}

// Whatever of a graph is not read yet, nobody sees a hop that they would not
// see once it is, and no answer names one.
func TestHopsNotReadYetRevealNothing(t *testing.T) {
	seen, less, unread := 0, 0, 0
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 11))
		l := randomLake(r)
		whole := l.graph()
		var read, outlined []store.HopRef
		for _, ref := range l.all() {
			switch r.IntN(3) {
			case 0:
				read = append(read, ref)
			case 1:
				outlined = append(outlined, ref)
			}
		}
		g := l.partly(read, outlined)
		sound(t, g)
		for _, clock := range []time.Time{noon, noon.Add(6*24*time.Hour + 20*time.Hour), noon.Add(8 * 24 * time.Hour)} {
			for _, v := range viewers {
				var parts []any
				hidden := []store.HopRef{}
				for _, ref := range l.all() {
					_, before := whole.Hop(v, clock, clock, ID(ref))
					hop, err := g.Hop(v, clock, clock, ID(ref))
					if before != nil {
						hidden = append(hidden, ref)
						if err == nil {
							t.Fatalf("seed %d: %v sees %v, which is hidden once read", seed, v.Teams, ref)
						}
						continue
					}
					if err != nil {
						less++
						continue
					}
					seen++
					if hop.Hops[0].Bare || hop.Hops[0].Facts.Unread {
						unread++
					}
					j, err := g.Around(Query{Viewer: v, Now: clock, Clock: clock, Root: ID(ref), Direction: journey.Both, Depth: 4})
					if err != nil {
						t.Fatal(err)
					}
					parts = append(parts, hop.Hops, j.Hops, j.Edges, j.Boxes)
				}
				body, err := json.Marshal(append(parts, g.Ends(v, clock, clock).Hops))
				if err != nil {
					t.Fatal(err)
				}
				for _, ref := range hidden {
					if strings.Contains(string(body), ref.Name) || strings.Contains(string(body), ID(ref)) {
						t.Fatalf("seed %d: an answer to %v holds %v", seed, v.Teams, ref)
					}
				}
			}
		}
	}
	if seen < 2000 || less < 50 || unread < 500 {
		t.Errorf("%d hops seen, %d of them unread, and %d not seen yet: too few to say anything", seen, unread, less)
	}
}

// The edge of a stream that began long ago stays, since the stream may run
// on. It shows nobody a hop they do not see otherwise.
func TestAnOldEdgeOfAnUnreadStream(t *testing.T) {
	l := newLake()
	long := noon.Add(-60 * 24 * time.Hour)
	mine, theirs := l.table("team-a", "mine", long), l.table("team-b", "theirs", long)
	stream, other := l.job("team-a", "stream", store.Running), l.job("team-b", "other", store.Running)
	l.join(l.job("team-b", "reader", store.Running), store.Reads, mine, long)
	for _, r := range []store.HopRef{jobRef(stream), jobRef(other)} {
		j := l.jobs[r.Ref]
		j.Kind = store.Stream
		l.jobs[r.Ref] = j
		l.runs[r.Ref][0].End = nil
		l.join(r.Ref, store.Writes, mine, long)
	}
	l.join(stream, store.Reads, theirs, long)
	sets := []store.HopRef{datasetRef(mine), datasetRef(theirs)}
	for what, g := range map[string]*Graph{
		"outlined":      l.partly(sets, []store.HopRef{jobRef(stream), jobRef(other), jobRef(job("team-b", "reader"))}),
		"named by both": l.partly(sets, nil),
	} {
		if got := names(around(t, g, teamA, noon, datasetRef(mine), 3)); !slices.Equal(got, []string{"mine", "stream"}) && !slices.Equal(got, []string{"stream", "mine"}) {
			t.Errorf("%s: the journey of mine holds %v, want it and its stream", what, got)
		}
		d, err := g.Hop(teamA, noon, noon, ID(datasetRef(mine)))
		if err != nil {
			t.Fatal(err)
		}
		writers := 0
		for _, link := range d.Hops[0].Links {
			if !link.Facts.Unread || link.Faded || link.Full != (link.Team == "team-a") {
				t.Errorf("%s: a writer of mine is %+v", what, link)
			}
			writers++
		}
		if writers != 2 {
			t.Errorf("%s: %d jobs told of at mine, want its two writers and no reader", what, writers)
		}
		if _, err := g.Hop(teamA, noon, noon, ID(datasetRef(theirs))); err == nil {
			t.Errorf("%s: an old edge shows another team's table", what)
		}
		if d := around(t, g, view.Everything(), noon, datasetRef(mine), 3); len(d.Hops) != 4 {
			t.Errorf("%s: an admin is drawn %v", what, names(d))
		}
	}
}

// A table is late by a job past due only when no unread job could have
// written it since.
func TestATableOfAnUnreadJobPutsNothingAtRisk(t *testing.T) {
	for _, unread := range []bool{false, true} {
		l := newLake()
		first := noon.Add(-30 * 24 * time.Hour)
		from, to := l.table("team-a", "from", first), l.table("team-a", "to", first)
		due, other, next := l.job("team-a", "due", store.Completed), l.job("team-a", "other", store.Completed), l.job("team-a", "next", store.Completed)
		l.runs[due], l.runs[other] = nil, nil
		for d := range 14 {
			start := noon.Add(-time.Duration(d+2) * 24 * time.Hour)
			end := start.Add(time.Minute)
			l.runs[due] = append(l.runs[due], store.JobRun{Run: store.Run{ID: "due", Job: due, Start: &start, End: &end, Outcome: store.Completed}})
		}
		l.join(due, store.Writes, from, noon)
		l.join(other, store.Writes, from, noon)
		l.join(next, store.Reads, from, noon)
		l.join(next, store.Writes, to, noon)
		read, outlined := l.all(), []store.HopRef(nil)
		if unread {
			read, outlined = slices.DeleteFunc(read, func(r store.HopRef) bool { return r == jobRef(other) }), []store.HopRef{jobRef(other)}
		}
		g := l.partly(read, outlined)
		s, done := g.look(view.Everything(), noon, noon)
		bad := s.bad(g.refs[datasetRef(from)])
		done()
		if bad == unread {
			t.Errorf("with an unread writer %v, the table counts as late %v", unread, bad)
		}
	}
}
