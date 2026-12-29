// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

var teamA = view.Viewer{Teams: []string{"team-a"}}

// around draws upstream of root for v.
func around(t *testing.T, g *Graph, v view.Viewer, now time.Time, root store.HopRef, depth int) *Drawing {
	t.Helper()
	d, err := g.Around(Query{Viewer: v, Now: now, Root: ID(root), Direction: journey.Upstream, Depth: depth})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func names(d *Drawing) []string {
	var out []string
	for _, h := range d.Hops {
		if h.Job != nil {
			out = append(out, h.Job.Name)
		} else {
			out = append(out, h.Dataset.Name)
		}
	}
	return out
}

// Another team's table is seen by an edge to the viewer's job until the
// instant after that edge fades, and is hidden from then on.
func TestANeighbourIsHiddenOnceItsEdgeFades(t *testing.T) {
	l := newLake()
	theirs, seen := l.table("team-b", "theirs", noon.Add(-time.Hour)), noon.Add(-time.Hour)
	l.join(l.job("team-a", "mine", store.Completed), store.Reads, theirs, seen)
	g := l.graph()
	fades := seen.Add(health.Defaults().FadeAfter)
	d, err := g.Hop(teamA, fades, fades, ID(datasetRef(theirs)))
	if err != nil || d.Hops[0].Class != view.Neighbour || len(d.Hops[0].Links) != 1 {
		t.Fatalf("at the instant it fades: %v %+v", err, d)
	}
	if got := names(around(t, g, teamA, fades, jobRef(job("team-a", "mine")), 1)); len(got) != 2 {
		t.Errorf("at the instant it fades the journey holds %v", got)
	}
	fades = fades.Add(1)
	if _, err := g.Hop(teamA, fades, fades, ID(datasetRef(theirs))); !errors.Is(err, journey.ErrNotFound) {
		t.Errorf("a nanosecond later: %v, want ErrNotFound", err)
	}
	if got := names(around(t, g, teamA, fades, jobRef(job("team-a", "mine")), 1)); len(got) != 1 {
		t.Errorf("a nanosecond later the journey holds %v", got)
	}
	if got := names(g.Ends(teamA, fades, fades)); got != nil {
		t.Errorf("a nanosecond later the list holds %v", got)
	}
}

// Judged at noon while the clock runs on, a drawing shows no hop that one
// judged by the clock hides, and none that one judged at noon hides.
func TestTheClockOnlyTakesAway(t *testing.T) {
	taken, kept := 0, 0
	clock := noon.Add(health.Defaults().FadeAfter - time.Hour)
	for seed := range uint64(150) {
		l := randomLake(rand.New(rand.NewPCG(seed, 6)))
		g := l.graph()
		for _, v := range viewers {
			sees := func(now, clock time.Time) map[store.HopRef]bool {
				out := map[store.HopRef]bool{}
				for _, r := range l.all() {
					_, err := g.Hop(v, now, clock, ID(r))
					out[r] = err == nil
				}
				return out
			}
			before, after, got := sees(noon, noon), sees(clock, clock), sees(noon, clock)
			var parts []any
			for r, seen := range got {
				if want := before[r] && after[r]; seen != want {
					t.Fatalf("seed %d: %v is seen %v by %v, want %v", seed, r, seen, v.Teams, want)
				}
				if !seen {
					if before[r] {
						taken++
					}
					continue
				}
				kept++
				d, err := g.Around(Query{Viewer: v, Now: noon, Clock: clock, Root: ID(r), Direction: journey.Both, Depth: 3})
				if err != nil {
					t.Fatal(err)
				}
				hop, err := g.Hop(v, noon, clock, ID(r))
				if err != nil {
					t.Fatal(err)
				}
				parts = append(parts, d.Hops, d.Edges, d.Boxes, hop.Hops)
			}
			parts = append(parts, g.Ends(v, noon, clock).Hops)
			body, err := json.Marshal(parts)
			if err != nil {
				t.Fatal(err)
			}
			for r, seen := range got {
				if !seen && (strings.Contains(string(body), r.Name) || strings.Contains(string(body), ID(r))) {
					t.Fatalf("seed %d: a drawing for %v holds %v", seed, v.Teams, r)
				}
			}
		}
	}
	if taken < 50 || kept < 1000 {
		t.Errorf("%d hops taken away, %d kept: too few to say anything", taken, kept)
	}
}

// Behind a box, the hops of the viewer's own that hidden ones lead to are
// looked for along the edges the clock leaves.
func TestTheSearchBehindABoxFollowsTheClock(t *testing.T) {
	l := newLake()
	fresh, old := noon.Add(-time.Hour), noon.Add(-48*time.Hour)
	shared, private, far := l.table("team-b", "shared", fresh), l.table("team-b", "private", fresh), l.table("team-a", "far", fresh)
	mine, near, away := l.job("team-a", "mine", store.Completed), l.job("team-b", "near", store.Completed), l.job("team-b", "away", store.Completed)
	l.join(mine, store.Reads, shared, fresh)
	l.join(near, store.Writes, shared, fresh)
	l.join(near, store.Reads, private, old)
	l.join(away, store.Writes, private, fresh)
	l.join(away, store.Reads, far, fresh)
	g := l.graph()
	for clock, want := range map[time.Time]bool{noon: true, old.Add(health.Defaults().FadeAfter + time.Second): false} {
		d, err := g.Around(Query{Viewer: teamA, Now: noon, Clock: clock, Root: ID(jobRef(mine)), Direction: journey.Upstream, Depth: 9,
			Through: []journey.Through{{Side: journey.Upstream, Team: "team-b"}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(names(d), "far"); got != want || len(d.Boxes) != 1 {
			t.Errorf("at %v: %v with %d boxes, far drawn %v, want %v", clock, names(d), len(d.Boxes), got, want)
		}
	}
}

// A faded edge of a job names no table, and one of a table names its old
// writer to Hop alone.
func TestFadedLinks(t *testing.T) {
	l := newLake()
	long := noon.Add(-100 * 24 * time.Hour)
	mine, theirs := l.table("team-a", "mine", noon), l.table("team-b", "theirs", noon)
	load, hidden := l.job("team-a", "load", store.Completed), l.job("team-b", "hidden", store.Completed)
	l.join(load, store.Writes, theirs, long)
	l.join(load, store.Writes, mine, long)
	l.join(load, store.Reads, mine, long)
	l.join(hidden, store.Writes, mine, long)
	g := l.graph()
	d, err := g.Hop(teamA, noon, noon, ID(jobRef(load)))
	if err != nil || len(d.Hops[0].Links) != 0 {
		t.Errorf("load, whose edges have all faded: %v %+v", err, d.Hops)
	}
	d, err = g.Hop(teamA, noon, noon, ID(datasetRef(mine)))
	if err != nil || len(d.Hops[0].Links) != 2 {
		t.Fatalf("mine: %v %+v", err, d.Hops)
	}
	for _, l := range d.Hops[0].Links {
		if !l.Faded || l.Edge.Access != store.Writes || l.Full != (l.Ask() == load) {
			t.Errorf("a link of mine: %+v", l)
		}
	}
	if d := around(t, g, teamA, noon, datasetRef(mine), 1); len(d.Hops[0].Links) != 0 {
		t.Errorf("the journey of mine links %+v", d.Hops[0].Links)
	}
}

// A table that only a hidden job reads is no end, and does not say so.
func TestAHiddenReaderCounts(t *testing.T) {
	l := newLake()
	read, end := l.table("team-a", "read", noon), l.table("team-a", "end", noon)
	l.join(l.job("team-b", "hidden", store.Completed), store.Reads, read, noon)
	l.join(l.job("team-a", "load", store.Completed), store.Writes, end, noon)
	equal(t, "the ends", names(l.graph().Ends(teamA, noon, noon)), []string{"end"})
}

// risky judges the jobs drawn by their runs, and other hops by states.
func risky(d *Drawing, states map[string]journey.State) map[string]string {
	all := make([]journey.State, len(d.Hops))
	name := map[string]string{}
	for i, n := range names(d) {
		name[d.Hops[i].ID] = n
		if all[i] = states[n]; d.Hops[i].Job != nil {
			all[i] = health.Defaults().Job(d.Hops[i].Facts, noon).State
		}
	}
	out := map[string]string{}
	for i, cause := range d.Risk(all) {
		if cause != "" {
			if name[cause] == "" {
				name[cause] = cause
			}
			out[names(d)[i]] = name[cause]
		}
	}
	return out
}

// Risk comes from hops that are not drawn, by any drawn hop, and through
// none that is hidden.
func TestRiskFromUpstreamOfAnyDrawnHop(t *testing.T) {
	l := newLake()
	at := noon.Add(-time.Hour)
	root, side, far := l.table("team-a", "root", at), l.table("team-a", "side", at), l.table("team-a", "far", at)
	broken := l.job("team-a", "broken", store.Failed)
	reader := l.job("team-a", "reader", store.Completed)
	l.join(reader, store.Reads, root, at)
	l.join(reader, store.Reads, side, at)
	l.join(broken, store.Writes, side, at)
	// A hidden job stands between far, below another failure, and root.
	hidden := l.job("team-b", "hidden", store.Completed)
	l.join(hidden, store.Reads, far, at)
	l.join(hidden, store.Writes, root, at)
	l.join(l.job("team-a", "worse", store.Failed), store.Writes, far, at)
	d, err := l.graph().Around(Query{Viewer: teamA, Now: noon, Root: ID(datasetRef(root)), Direction: journey.Downstream, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "drawn", names(d), []string{"reader", "root"})
	equal(t, "at risk", risky(d, nil), map[string]string{"reader": ID(jobRef(broken))})
}

// Another team's table is late only once the catalog says so. Of two hops
// as near, the first in the order is the cause, and a neighbour's place is
// when the viewer's own job first named it, not another's.
func TestANeighbourAsACause(t *testing.T) {
	l := newLake()
	at := noon.Add(-2 * time.Hour)
	theirs, mine := l.table("team-b", "theirs", noon.Add(-90*24*time.Hour)), l.table("team-a", "mine", at)
	reader := l.job("team-a", "reader", store.Completed)
	l.join(reader, store.Reads, mine, at)
	l.join(reader, store.Reads, theirs, noon.Add(-time.Hour))
	l.join(l.job("team-b", "hidden", store.Failed), store.Writes, theirs, noon.Add(-90*24*time.Hour))
	d := around(t, l.graph(), teamA, noon, jobRef(reader), 1)
	equal(t, "drawn", names(d), []string{"reader", "mine", "theirs"})
	equal(t, "by the runs", risky(d, nil), map[string]string{})
	equal(t, "by the catalog", risky(d, map[string]journey.State{"theirs": journey.StateLate}), map[string]string{"reader": "theirs"})
	equal(t, "both late", risky(d, map[string]journey.State{"theirs": journey.StateLate, "mine": journey.StateLate}), map[string]string{"reader": "mine"})
	if first := d.Hops[2].Dataset; !first.FirstSeen.IsZero() || !first.LastSeen.IsZero() {
		t.Errorf("another team's table says when it was seen: %+v", first)
	}
}

// The job a reason came from has another team where it is held than it had
// when the reason was read.
func TestAReasonNeedsItsJobToHaveTheTeamItCameWith(t *testing.T) {
	above, hidden, at := job("team-a", "above"), job("team-b", "hidden"), noon.Add(-2*time.Hour)
	for what, schedule := range map[string]func(*lake, *store.JobRun){
		"no schedule": func(*lake, *store.JobRun) {},
		"a hidden job's schedule": func(l *lake, run *store.JobRun) {
			l.job("team-b", "hidden", store.Completed)
			run.Scheduled, run.ScheduledJob = &at, hidden
		},
	} {
		t.Run(what, func(t *testing.T) {
			for _, tc := range []struct {
				held, then string
				reason     string
			}{
				{"team-a", "team-a", "disk full"},
				{"team-a", "unowned", ""},
				{"team-a", "team-b", ""},
				{"team-b", "team-a", ""},
				{"unowned", "team-a", ""},
			} {
				l := newLake()
				mine := l.job("team-a", "mine", store.Failed)
				l.job("team-a", "above", store.Failed)
				held := l.jobs[above]
				held.Team = tc.held
				l.jobs[above] = held
				run := &l.runs[mine][0]
				run.Reason, run.ReasonJob, run.ReasonTeam = "disk full", above, tc.then
				schedule(l, run)
				g := l.graph()
				if d, err := g.Hop(teamA, noon, noon, ID(jobRef(mine))); err != nil || d.Hops[0].Facts.Facts.Newest.Reason != tc.reason {
					t.Errorf("held of %s, read of %s: %+v, %v", tc.held, tc.then, d, err)
				}
				if d, err := g.Hop(view.Everything(), noon, noon, ID(jobRef(mine))); err != nil || d.Hops[0].Facts.Facts.Newest.Reason != "disk full" {
					t.Errorf("held of %s, read of %s, by an admin: %+v, %v", tc.held, tc.then, d, err)
				}
			}
			// The job gains its team afterwards: the reason is its own still.
			l := newLake()
			mine := l.job("team-a", "mine", store.Failed)
			run := &l.runs[mine][0]
			run.Reason, run.ReasonJob, run.ReasonTeam = "disk full", above, "unowned"
			schedule(l, run)
			g := l.graph()
			l.job("team-a", "above", store.Failed)
			g.Apply([]store.HopRef{jobRef(above)}, l.hops([]store.HopRef{jobRef(above)}))
			if d, err := g.Hop(teamA, noon, noon, ID(jobRef(mine))); err != nil || d.Hops[0].Facts.Facts.Newest.Reason != "disk full" {
				t.Errorf("once the job above is owned: %+v, %v", d, err)
			}
			run.ReasonTeam = "team-a"
			if differ := g.Differing(l.all(), l.hops(l.all()), none); len(differ) > 0 {
				t.Errorf("%v differ", differ)
			}
		})
	}
}

// So is a schedule read when nobody owned the job that gave it, once a team
// does in the graph.
func TestAScheduleReadOfAnotherOwnerIsWithheld(t *testing.T) {
	by, at := job("team-a", "by"), noon.Add(-2*time.Hour)
	for then, want := range map[string]bool{"team-a": true, "unowned": false, "team-b": false} {
		l := newLake()
		mine := l.job("team-a", "mine", store.Completed)
		l.job("team-a", "by", store.Completed)
		run := &l.runs[mine][0]
		run.Scheduled, run.ScheduledJob = &at, by
		g := l.graph()
		h := l.hops([]store.HopRef{jobRef(mine)})
		h.Teams[jobRef(by)] = then
		g.Apply([]store.HopRef{jobRef(mine)}, h)
		i := g.refs[jobRef(mine)]
		s, done := g.look(teamA, noon, noon)
		if got := s.judged(&g.slots[i]) == &g.slots[i].judged; got != want {
			t.Errorf("read of %s: counts %v, want %v", then, got, want)
		}
		done()
	}
}

// Facts are shared, so what a viewer may not read is taken from a copy.
func TestFactsWithheld(t *testing.T) {
	mine, theirs := job("team-a", "mine"), job("team-b", "theirs")
	for _, tc := range []struct {
		name           string
		job, reasonJob lineage.Ref
		id, reason     string
	}{
		{"its own error", mine, mine, "run of mine", "disk full"},
		{"the error of a hidden job", mine, theirs, "run of mine", ""},
		{"the error of a job not held", mine, job("team-a", "gone"), "run of mine", ""},
		{"a hidden job", theirs, theirs, "", ""},
		{"a hidden job with a visible one's error", theirs, mine, "", ""},
	} {
		l := newLake()
		d := l.table("team-a", "d", noon)
		l.job("team-a", "mine", store.Failed)
		l.job("team-b", "theirs", store.Failed)
		l.runs[tc.job][0].Reason, l.runs[tc.job][0].ReasonJob = "disk full", tc.reasonJob
		l.join(tc.job, store.Writes, d, noon)
		g := l.graph()
		for range 2 {
			hop, err := g.Hop(teamA, noon, noon, ID(datasetRef(d)))
			if err != nil {
				t.Fatal(err)
			}
			facts := hop.Hops[0].Links[0].Facts
			for _, r := range []health.RunFacts{facts.Facts.Newest, facts.Facts.Ended} {
				if r.ID != tc.id || r.Reason != tc.reason || (r.ReasonJob == lineage.Ref{}) != (tc.reason == "") || !facts.Failed() {
					t.Errorf("%s: %+v", tc.name, r)
				}
			}
			hop, err = g.Hop(view.Everything(), noon, noon, ID(datasetRef(d)))
			if r := hop.Hops[0].Links[0].Facts.Facts.Newest; err != nil || r.Reason != "disk full" || r.ID == "" {
				t.Errorf("%s: an admin reads %+v, %v", tc.name, r, err)
			}
		}
	}
}

// A schedule taken from another job counts for those who may read that job's
// name as the graph stands, and could when it was read, and for how long an edge is drawn it counts for
// nobody.
func TestASchedulersTeamIsReadWhenDrawn(t *testing.T) {
	l := newLake()
	d := l.table("team-a", "d", noon)
	mine, theirs := l.job("team-a", "mine", store.Completed), l.job("team-b", "theirs", store.Completed)
	l.runs[mine] = nil
	for i := range 8 {
		// One run a day, each for a night two months before the last one's.
		end, scheduled := noon.Add(-time.Duration(i)*24*time.Hour), noon.Add(-time.Duration(i)*60*24*time.Hour)
		l.runs[mine] = append(l.runs[mine], store.JobRun{Run: store.Run{Job: mine, End: &end, Outcome: store.Completed}, Scheduled: &scheduled, ScheduledJob: theirs})
	}
	l.join(mine, store.Writes, d, noon.Add(-10*24*time.Hour))
	g := l.graph()
	every := func(what string, v view.Viewer, want time.Duration) {
		t.Helper()
		hop, err := g.Hop(v, noon, noon, ID(jobRef(mine)))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, what, hop.Hops[0].Facts.Cadence.Every, want)
		if len(hop.Hops[0].Links) != 0 {
			t.Errorf("%s: an edge unseen for ten days is drawn: %+v", what, hop.Hops[0].Links)
		}
	}
	const day = 24 * time.Hour
	every("a hidden job's schedule", teamA, day)
	every("a schedule an admin reads", view.Everything(), 60*day)
	// Only theirs is applied again: mine is not told.
	hand := func(team string) {
		j := l.jobs[theirs]
		j.Team = team
		l.jobs[theirs] = j
		refs := []store.HopRef{jobRef(theirs)}
		g.Apply(refs, l.hops(refs))
	}
	hand("team-a")
	every("once the job is theirs, by what was read before", teamA, day)
	g.Apply([]store.HopRef{jobRef(mine)}, l.hops([]store.HopRef{jobRef(mine)}))
	every("once the job is theirs", teamA, 60*day)
	hand("team-c")
	every("once it is another team's", teamA, day)
	delete(l.jobs, theirs)
	refs := []store.HopRef{jobRef(theirs)}
	g.Apply(refs, l.hops(refs))
	every("once it is gone", teamA, day)
}

func TestQueriesRefused(t *testing.T) {
	l := newLake()
	a := ID(datasetRef(l.table("team-a", "a", noon)))
	g := l.graph()
	for _, tc := range []struct {
		root  string
		dir   journey.Direction
		depth int
		want  string
	}{
		{"d-none", journey.Both, 1, "no such hop: d-none"},
		{a, journey.Both, 0, "depth 0: must be at least 1"},
		{a, "sideways", 1, `unknown direction "sideways"`},
	} {
		if _, err := g.Around(Query{Viewer: teamA, Now: noon, Root: tc.root, Direction: tc.dir, Depth: tc.depth}); err == nil || err.Error() != tc.want {
			t.Errorf("%+v: %v, want %s", tc, err, tc.want)
		}
	}
}

// sees is the rule for what v sees, by definition.
func (l *lake) sees(v view.Viewer) map[store.HopRef]bool {
	mine := func(team string) bool { return v.Admin || team != "unowned" && slices.Contains(v.Teams, team) }
	out := map[store.HopRef]bool{}
	for r, d := range l.datasets {
		out[datasetRef(r)] = mine(d.Team)
	}
	for r, j := range l.jobs {
		out[jobRef(r)] = mine(j.Team)
	}
	for _, e := range l.edges {
		// An edge fades by what the job's own runs say.
		runs := slices.Clone(l.runs[e.Job])
		for i := range runs {
			if runs[i].ScheduledJob != e.Job {
				runs[i].Scheduled = nil
			}
		}
		facts := health.Defaults().NewJob("", l.jobs[e.Job].Kind, runs)
		if mine(l.jobs[e.Job].Team) && !health.Defaults().Faded(facts, e.LastSeen, noon) {
			out[datasetRef(e.Dataset)] = true
		}
	}
	return out
}

// No drawing holds the name, the ID, a run ID or a reason of a hop the
// viewer does not see, in any field, its causes of risk included. Ask alone
// names the hidden jobs of a dataset.
func TestNothingHiddenIsDrawn(t *testing.T) {
	hidden, asked, withheld, engines := 0, 0, 0, 0
	for seed := range uint64(150) {
		r := rand.New(rand.NewPCG(seed, 4))
		l := randomLake(r)
		g := l.graph()
		var through []journey.Through
		for _, team := range teams {
			through = append(through, journey.Through{Side: journey.Upstream, Team: team}, journey.Through{Side: journey.Downstream, Team: team})
		}
		for _, v := range viewers {
			sees := l.sees(v)
			parts := drawings(t, g, nil, v, through)
			for ref, seen := range sees {
				_, err := g.Around(Query{Viewer: v, Now: noon, Root: ID(ref), Direction: journey.Both, Depth: 3, Through: through})
				if errors.Is(err, journey.ErrNotFound) == seen {
					t.Fatalf("seed %d: %v, seen %v by %v, gives %v", seed, ref, seen, v.Teams, err)
				}
				if seen {
					parts = append(parts, drawings(t, g, []store.HopRef{ref}, v, through)...)
				}
			}
			body, err := json.Marshal(parts)
			if err != nil {
				t.Fatal(err)
			}
			text := string(body) + fmt.Sprintf("%+v", parts)
			for ref, seen := range sees {
				if seen {
					continue
				}
				hidden++
				if strings.Contains(text, ref.Name) || strings.Contains(text, ID(ref)) {
					t.Fatalf("seed %d: a drawing for %v holds hidden %v", seed, v.Teams, ref)
				}
			}
			for _, p := range parts {
				hops, _ := p.([]Hop)
				for _, h := range hops {
					for _, link := range h.Links {
						if link.Full != sees[jobRef(link.Ask())] {
							t.Fatalf("seed %d: a link to %v says full %v", seed, link.Ask(), link.Full)
						}
						if !link.Full {
							asked++
							if f := link.Facts.Facts; f != nil {
								if f.Newest.ID != "" || f.Newest.EngineID != "" || f.Ended.EngineID != "" || f.Newest.Rows != nil || f.Ended.Rows != nil {
									t.Fatalf("seed %d: a link tells of a run of %v: %+v", seed, link.Ask(), f)
								}
								// The run's engine ID is there to match, and not to read.
								if link.Facts.Ran("engine of " + strings.ToUpper(link.Ask().Name)) {
									engines++
								}
							}
							if link.Edge.Job != (lineage.Ref{}) {
								t.Fatalf("seed %d: a link names %v", seed, link.Edge.Job)
							}
							if link.Facts.Facts != nil && link.Facts.Failed() {
								withheld++
							}
						}
					}
				}
			}
		}
	}
	if hidden < 1000 || asked < 1000 || withheld < 1000 || engines < 1000 {
		t.Errorf("%d hidden hops, %d hidden jobs asked about, %d of them failed, %d known by an engine ID: too few to say anything", hidden, asked, withheld, engines)
	}
}

// Drawings are made while changes are applied, and one made before a
// change keeps what it held.
func TestDrawingsBesideChanges(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 6))
	l := randomLake(r)
	for i := range 16 {
		l.change(r, i)
	}
	g := l.graph()
	refs := l.all()
	kept := drawings(t, g, refs, view.Everything(), nil)
	before, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var drawn atomic.Int64
	for _, v := range viewers {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = json.Marshal(drawings(t, g, refs, v, nil))
					drawn.Add(1)
				}
			}
		})
	}
	for range 300 {
		noted := l.change(r, r.IntN(20))
		if all := l.all(); r.IntN(3) == 0 {
			noted = append(noted, l.remove(all[r.IntN(len(all))])...)
		}
		g.Apply(noted, l.hops(noted))
	}
	for drawn.Load() < 10 {
		time.Sleep(time.Millisecond)
	}
	close(stop)
	wg.Wait()
	sound(t, g)
	if after, err := json.Marshal(kept); err != nil || string(after) != string(before) {
		t.Errorf("a drawing changed after it was made: %v", err)
	}
}

// A hop is late or failed exactly when the rules judge it so, at the
// instants where that changes as well.
func TestBadAsTheRulesJudge(t *testing.T) {
	rules := health.Defaults()
	seen := map[string]int{}
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 7))
		l := newLake()
		d := l.table("team-a", "d", noon)
		var jobs []health.Job
		var lasts, times []time.Time
		for i := range 1 + r.IntN(4) {
			j := l.job("team-a", fmt.Sprint("job", i), store.Completed)
			rec := l.jobs[j]
			rec.Kind = []store.JobKind{store.Batch, store.Batch, store.Batch, store.Stream, store.Dashboard}[r.IntN(5)]
			l.jobs[j] = rec
			l.runs[j] = nil
			ended, written := noon.Add(-time.Duration(r.IntN(48))*time.Hour), r.IntN(3) == 0
			for k := range r.IntN(9) {
				start := ended.Add(-time.Duration(k) * 24 * time.Hour)
				end := start.Add(10 * time.Minute)
				run := store.JobRun{Run: store.Run{ID: fmt.Sprint(i, k), Job: j, Start: &start, End: &end, Outcome: store.Completed}}
				if k == 0 && r.IntN(3) == 0 {
					run.End, run.Outcome = nil, store.Running
				} else if r.IntN(8) == 0 {
					run.Outcome = store.Failed
				}
				if written {
					rows := int64(1)
					run.Rows = &rows
				}
				l.runs[j] = append(l.runs[j], run)
			}
			last := ended.Add(-time.Duration(r.IntN(12)) * 24 * time.Hour)
			l.join(j, store.Writes, d, last)
			job := rules.NewJob("", rec.Kind, l.runs[j])
			jobs, lasts = append(jobs, job), append(lasts, last)
			times = append(times, ended.Add(time.Duration(r.IntN(100))*time.Hour))
			if job.Facts.HasDue {
				times = append(times, job.Facts.Due.Add(job.Cadence.Tolerance))
			}
			if at, ok := rules.LateAfter(job); ok {
				times = append(times, at)
			}
		}
		g := l.graph()
		for _, at := range times {
			for _, now := range []time.Time{at, at.Add(1)} {
				s, done := g.look(teamA, now, now)
				var writers []health.Job
				for i, job := range jobs {
					if !rules.Faded(job, lasts[i], now) {
						writers = append(writers, job)
					}
					want := rules.Job(job, now).State
					seen["job "+string(want)]++
					if got := s.bad(g.refs[jobRef(l.edges[i].Job)]); got != (want == journey.StateLate || want == journey.StateFailed) {
						t.Fatalf("seed %d at %v: job %d is bad %v, judged %s", seed, now, i, got, want)
					}
				}
				want := rules.Table(writers, now).State
				seen["table "+string(want)]++
				if got := s.bad(g.refs[datasetRef(d)]); got != (want == journey.StateLate) {
					t.Fatalf("seed %d at %v: the table is bad %v, judged %s", seed, now, got, want)
				}
				done()
			}
		}
	}
	for _, what := range []string{"job ok", "job late", "job failed", "job unknown", "table ok", "table late", "table unknown"} {
		if seen[what] < 500 {
			t.Errorf("%s was compared %d times, too few to say anything", what, seen[what])
		}
	}
}

// scribble writes over everything v leads to that can be written, but for
// what it holds unexported.
func scribble(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			scribble(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			scribble(v.Index(i))
		}
	case reflect.Struct:
		if at, ok := v.Addr().Interface().(*time.Time); ok {
			*at = noon.Add(-1000 * time.Hour)
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				scribble(v.Field(i))
			}
		}
	case reflect.String:
		v.SetString("scribbled")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		v.SetInt(v.Int() + 1000)
	}
}

// Whatever is written into a drawing, the graph draws the same again.
func TestADrawingSharesNothingWithTheGraph(t *testing.T) {
	for seed := range uint64(40) {
		l := randomLake(rand.New(rand.NewPCG(seed, 8)))
		// Of another lake, so that the two graphs share nothing either.
		g, untouched := l.graph(), randomLake(rand.New(rand.NewPCG(seed, 8))).graph()
		for _, v := range viewers {
			for ref := range l.sees(v) {
				if d, err := g.Around(Query{Viewer: v, Now: noon, Root: ID(ref), Direction: journey.Both, Depth: 5}); err == nil {
					scribble(reflect.ValueOf(d))
				}
				if d, err := g.Hop(v, noon, noon, ID(ref)); err == nil {
					scribble(reflect.ValueOf(d))
				}
			}
			scribble(reflect.ValueOf(g.Ends(v, noon, noon)))
			got, want := drawings(t, g, l.all(), view.Everything(), nil), drawings(t, untouched, l.all(), view.Everything(), nil)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d: written over by %v:\n got %+v\nwant %+v", seed, v.Teams, got, want)
			}
		}
	}
}

// A job and a dataset of one name, first seen at once, are drawn in one
// order, whichever the walk starts from.
func TestHopsOfOneName(t *testing.T) {
	l := newLake()
	at := noon.Add(-24 * time.Hour)
	both := l.job("team-a", "both", store.Completed)
	l.datasets[both] = store.Dataset{Ref: both, Team: "team-a", FirstSeen: at, LastSeen: at}
	l.join(both, store.Writes, both, at)
	g := l.graph()
	for _, root := range []store.HopRef{jobRef(both), datasetRef(both)} {
		d, err := g.Around(Query{Viewer: view.Everything(), Now: noon, Root: ID(root), Direction: journey.Both, Depth: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Hops) != 2 || d.Hops[0].Dataset == nil || d.Hops[1].Job == nil {
			t.Errorf("from the %s: drawn %v, want the dataset, then the job", root.Kind, names(d))
		}
	}
}
