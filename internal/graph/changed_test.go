// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// A drawing that a change does not meet is the same after it, whatever
// changed: rows, runs, edges, owners, and hops that come and go.
func TestADrawingThatNoChangeMeetsStaysTheSame(t *testing.T) {
	type asked struct {
		q     Query
		drawn *Drawing
	}
	met, unmet, differ := 0, 0, 0
	for seed := range uint64(250) {
		r := rand.New(rand.NewPCG(seed, 17))
		l := randomLake(r)
		g := l.graph()
		for range 6 {
			var before []asked
			g.TakeChanged()
			for _, ref := range l.all() {
				for _, v := range viewers {
					now := noon.Add(time.Duration(r.IntN(9*24)) * time.Hour)
					q := Query{Viewer: v, Now: now, Clock: now.Add(time.Duration(r.IntN(48)) * time.Hour), Root: ID(ref), Depth: 1 + r.IntN(4),
						Direction: []journey.Direction{journey.Upstream, journey.Downstream, journey.Both}[r.IntN(3)]}
					for _, side := range []journey.Direction{journey.Upstream, journey.Downstream} {
						for _, team := range teams {
							if r.IntN(3) == 0 {
								q.Through = append(q.Through, journey.Through{Side: side, Team: team})
							}
						}
					}
					if d, err := g.Around(q); err == nil {
						before = append(before, asked{q, d})
					}
				}
			}
			var noted []store.HopRef
			switch all := l.all(); r.IntN(4) {
			case 0:
				if len(all) > 0 {
					noted = l.remove(all[r.IntN(len(all))])
				}
			case 1:
				for ref := range l.jobs {
					noted = append(l.hand(ref, teams[r.IntN(len(teams))]), jobRef(ref))
					break
				}
			default:
				noted = l.change(r, r.IntN(20))
			}
			switch h := l.hops(noted); r.IntN(8) {
			case 0:
				g.Remove(noted)
			case 1:
				h.Runs = nil
				g.Outline(noted, h)
			default:
				g.Apply(noted, h)
			}
			c := g.TakeChanged()
			for _, a := range before {
				after, err := g.Around(a.q)
				same := err == nil
				if same {
					x, y := *a.drawn, *after
					x.Consulted, y.Consulted = Consulted{}, Consulted{}
					x.Applied, y.Applied = 0, 0
					same = reflect.DeepEqual(x, y)
				}
				switch {
				case c.Meets(a.drawn.Consulted):
					met++
				case !same:
					t.Fatalf("seed %d: %v changes a drawing of %s for %v it does not meet: %v", seed, noted, a.q.Root, a.q.Viewer.Teams, err)
				default:
					unmet++
				}
				if !same {
					differ++
				}
			}
		}
	}
	if met < 2000 || unmet < 2000 || differ < 1000 {
		t.Errorf("%d drawings met, %d not, and %d differ: too few to say anything", met, unmet, differ)
	}
	t.Logf("%d drawings met, %d not, and %d differ", met, unmet, differ)
}

// What changed is given once, and a load's hops go with it.
func TestWhatChangedIsTakenOnce(t *testing.T) {
	l := newLake()
	a := l.table("team-a", "a", noon)
	g := l.graph()
	d, err := g.Around(Query{Viewer: view.Everything(), Now: noon, Root: ID(datasetRef(a)), Direction: journey.Both, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !g.TakeChanged().Meets(d.Consulted) {
		t.Error("the change that brought a hop does not meet its drawing")
	}
	if g.TakeChanged().Meets(d.Consulted) {
		t.Error("a change is given twice")
	}
}

// A job whose schedule comes from one that is not held is drawn otherwise once
// that one is, though no edge joins them.
func TestAJobAskedForByNameIsConsulted(t *testing.T) {
	l := newLake()
	mine, above := l.job("team-a", "mine", store.Completed), l.job("team-a", "above", store.Completed)
	last := l.runs[mine][0]
	l.runs[mine] = nil
	for d := range 8 {
		end, nominal := last.End.Add(-time.Duration(d)*24*time.Hour), noon.Add(-time.Duration(d)*60*24*time.Hour)
		last.End, last.Scheduled, last.ScheduledJob = &end, &nominal, above
		l.runs[mine] = append(l.runs[mine], last)
	}
	refs := []store.HopRef{jobRef(mine)}
	h := l.hops(refs)
	g := New(health.Defaults())
	g.Apply(refs, h)
	g.TakeChanged()
	q := Query{Viewer: teamA, Now: noon, Root: ID(jobRef(mine)), Direction: journey.Both, Depth: 1}
	before, err := g.Around(q)
	if err != nil {
		t.Fatal(err)
	}
	refs = []store.HopRef{jobRef(above)}
	g.Apply(refs, l.hops(refs))
	if after, err := g.Around(q); err != nil || reflect.DeepEqual(after.Hops, before.Hops) {
		t.Fatalf("the job is drawn the same: the test shows nothing (%v)", err)
	}
	if !g.TakeChanged().Meets(before.Consulted) {
		t.Error("the job that gives the schedule was not consulted")
	}
}

// A job that schedules another is consulted when no edge joins the two, and it
// is drawn nowhere.
func TestASchedulerHeldApartIsConsulted(t *testing.T) {
	l := newLake()
	mine, above := l.job("team-a", "mine", store.Completed), l.job("team-a", "above", store.Completed)
	last := l.runs[mine][0]
	l.runs[mine] = nil
	for d := range 8 {
		end, nominal := last.End.Add(-time.Duration(d)*24*time.Hour), noon.Add(-time.Duration(d)*60*24*time.Hour)
		last.End, last.Scheduled, last.ScheduledJob = &end, &nominal, above
		l.runs[mine] = append(l.runs[mine], last)
	}
	g, refs := New(health.Defaults()), []store.HopRef{jobRef(mine), jobRef(above)}
	h := l.hops(refs)
	h.Teams = map[store.HopRef]string{jobRef(mine): "team-a", jobRef(above): "team-a"}
	g.Apply(refs, h)
	g.TakeChanged()
	q := Query{Viewer: teamA, Now: noon, Root: ID(jobRef(mine)), Direction: journey.Both, Depth: 1}
	before, err := g.Around(q)
	if err != nil {
		t.Fatal(err)
	}
	g.Remove([]store.HopRef{jobRef(above)})
	if after, err := g.Around(q); err != nil || reflect.DeepEqual(after.Hops, before.Hops) {
		t.Fatalf("without its scheduler the job is drawn the same, so the test shows nothing: %v", err)
	}
	if !g.TakeChanged().Meets(before.Consulted) {
		t.Error("a change to the scheduler does not meet the drawing")
	}
}
