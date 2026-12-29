// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// story makes up what happens to a store, one event at a time.
type story struct {
	r    *rand.Rand
	c    *clock
	n    int
	past []store.Record
	// due are the events of nights still to come.
	due []store.Record
}

const (
	storyJobs   = 7
	storyTables = 8
	storyRuns   = 30
)

func storyJob(i int) (lineage.Ref, string) {
	team := []string{"team-a", "team-b", "team-c", owner.Unowned}[i%4]
	return jobRef(team, fmt.Sprintf("job%d", i)), team
}

// event is about any of a few jobs, tables and runs, now or up to a month
// ago. Its run may be below one not recorded yet, or never.
func (s *story) event() store.Record {
	r := s.r
	if len(s.past) > 0 && r.IntN(12) == 0 {
		return s.past[r.IntN(len(s.past))]
	}
	s.n++
	at := s.c.now().Add(-time.Duration(r.IntN(3600)) * time.Second)
	if r.IntN(4) == 0 {
		at = at.Add(-time.Duration(r.IntN(30*24)) * time.Hour)
	}
	e := store.Record{Key: fmt.Sprint(s.n), ReceivedAt: s.c.now(), Time: at, Sender: "relay", Listed: true, Raw: []byte("{}")}
	table := func(i int) store.Dataset {
		return store.Dataset{Ref: tableRef(fmt.Sprintf("t%d", i)), Team: []string{"team-a", "team-b", "team-c", owner.Unowned}[r.IntN(40)/13%4], Topic: r.IntN(6) == 0}
	}
	if r.IntN(10) == 0 {
		e.Team, e.Datasets = "team-a", []store.Dataset{table(r.IntN(storyTables))}
		s.past = append(s.past, e)
		return e
	}
	// Now and then two jobs have a run of one ID.
	run := r.IntN(storyRuns)
	i := (run + r.IntN(5)/4) % storyJobs
	job, team := storyJob(i)
	if team == owner.Unowned && r.IntN(20) == 0 {
		team = "team-b"
	}
	e.Team = team
	e.Job = &store.JobClaim{Ref: job, Kind: []store.JobKind{store.Batch, store.Batch, store.Batch, store.Stream, store.Dashboard, ""}[r.IntN(6)], Integration: []string{"SPARK", "FLINK"}[r.IntN(2)]}
	u := &store.RunUpdate{ID: storetest.RunID(run), Type: []lineage.Type{lineage.Start, lineage.Running, lineage.Complete, lineage.Complete, lineage.Fail, lineage.Abort}[r.IntN(6)]}
	if u.Type == lineage.Fail {
		u.Error = fmt.Sprintf("failure %d", s.n)
	}
	if r.IntN(3) == 0 {
		above := r.IntN(storyRuns + 2)
		u.Parent = storetest.RunID(above)
		if r.IntN(10) > 0 {
			u.ParentJob, _ = storyJob((above + r.IntN(5)/4) % storyJobs)
		}
	}
	if r.IntN(3) == 0 {
		nominal := at.Truncate(time.Hour)
		u.NominalStart = &nominal
	}
	if rows := int64(r.IntN(1000)); r.IntN(3) == 0 {
		u.Rows = &rows
	}
	e.Run = u
	for t := range storyTables {
		if r.IntN(4) == 0 {
			d := table(t)
			e.Datasets = append(e.Datasets, d)
			e.Edges = append(e.Edges, store.EdgeClaim{Dataset: d.Ref, Access: []store.Access{store.Reads, store.Writes}[r.IntN(2)]})
		}
	}
	s.past = append(s.past, e)
	return e
}

// nights are a job's runs of a week, which take their schedule from the runs
// of another. By that schedule the job runs every two months, so that a table
// it wrote once is drawn for longer than by its own runs. Some runs are
// recorded before the one above them.
func (s *story) nights() (out []store.Record) {
	r := s.r
	k := r.IntN(storyJobs)
	job, team := storyJob(k)
	above, aboveTeam := storyJob((k + 1 + r.IntN(storyJobs-1)) % storyJobs)
	event := func(at time.Time, job lineage.Ref, team string, u store.RunUpdate) *store.Record {
		s.n++
		out = append(out, store.Record{Key: fmt.Sprint(s.n), ReceivedAt: s.c.now(), Time: at, Sender: "relay", Listed: true, Raw: []byte("{}"),
			Team: team, Job: &store.JobClaim{Ref: job, Kind: store.Batch, Integration: "SPARK"}, Run: &u})
		return &out[len(out)-1]
	}
	const day = 24 * time.Hour
	now := s.c.now()
	d := store.Dataset{Ref: tableRef(fmt.Sprintf("t%d", r.IntN(storyTables))), Team: "team-a"}
	once := event(now.Add(-10*day), job, team, store.RunUpdate{ID: storetest.RunID(1000 + s.n), Type: lineage.Complete})
	once.Datasets, once.Edges = []store.Dataset{d}, []store.EdgeClaim{{Dataset: d.Ref, Access: store.Writes}}
	for i := range 8 {
		at, nominal := now.Add(-time.Duration(7-i)*day), now.Add(-time.Duration(7-i)*60*day).Truncate(time.Second)
		parent := storetest.RunID(1000 + s.n)
		event(at, above, aboveTeam, store.RunUpdate{ID: parent, Type: lineage.Start, NominalStart: &nominal})
		event(at, job, team, store.RunUpdate{ID: storetest.RunID(1000 + s.n), Type: lineage.Complete, Parent: parent, ParentJob: above})
		if n := len(out); r.IntN(3) == 0 {
			out[n-1], out[n-2] = out[n-2], out[n-1]
		}
	}
	return out
}

// step records some events, prunes, or lets time pass.
func (s *story) step(t *testing.T, st store.Store) string {
	t.Helper()
	switch k := s.r.IntN(20); {
	case k == 0:
		s.c.add(time.Duration(s.r.IntN(300*24)) * time.Hour)
		return "months later"
	case k <= 3:
		s.c.add(time.Duration(s.r.IntN(36*60)) * time.Minute)
		return "later"
	case k <= 6:
		keep := storetest.Keep
		if s.r.IntN(2) == 0 {
			keep = store.Retention{Events: 24 * time.Hour, Runs: 7 * 24 * time.Hour, Hops: 35 * 24 * time.Hour}
		}
		p, err := st.Prune(ctx, s.c.now(), keep)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("pruned %+v", p)
	case k == 7 && len(s.due) == 0:
		s.due = s.nights()
	}
	some := min(len(s.due), 1+s.r.IntN(8))
	for _, e := range s.due[:some] {
		if _, err := st.Record(ctx, e); err != nil && !errors.Is(err, store.ErrClaimed) {
			t.Fatal(err)
		}
	}
	s.due = s.due[some:]
	n := 1 + s.r.IntN(4)
	for range n {
		_, err := st.Record(ctx, s.event())
		if err != nil && !errors.Is(err, store.ErrClaimed) {
			t.Fatal(err)
		}
	}
	return fmt.Sprintf("%d events, %d of nights", n, some)
}

// sameAsReference compares every list, history and journey with the
// reference's, which reads the store anew.
func sameAsReference(t *testing.T, what string, s *storesrc.Level, viewers ...view.Viewer) (drawn int) {
	t.Helper()
	ref := storesrc.Reference{Source: s.Source}
	s.Level(ctx)
	for _, v := range viewers {
		what := fmt.Sprintf("%s, seen by %v", what, v.Teams)
		got, gotErr := s.Source.Summaries(ctx, v)
		want, wantErr := ref.Summaries(ctx, v)
		same(t, what+", the list", got, gotErr, want, wantErr)
		var ids []string
		for i := range storyJobs {
			job, _ := storyJob(i)
			ids = append(ids, storesrc.JobID(job))
		}
		for i := range storyTables {
			ids = append(ids, storesrc.DatasetID(tableRef(fmt.Sprintf("t%d", i))))
		}
		for k, id := range ids {
			var through []journey.Through
			if k%2 == 0 {
				through = everyThrough()
			}
			dir := []journey.Direction{journey.Both, journey.Upstream, journey.Downstream}[k%3]
			got, gotErr := s.Source.Journey(ctx, v, id, dir, 4, through...)
			want, wantErr := ref.Journey(ctx, v, id, dir, 4, through...)
			same(t, what+", journey "+id, got, gotErr, want, wantErr)
			hist, gotErr := s.Source.History(ctx, v, id)
			old, wantErr := ref.History(ctx, v, id)
			same(t, what+", history "+id, hist, gotErr, old, wantErr)
			if gotErr == nil {
				drawn++
			}
		}
	}
	return drawn
}

// tell follows a story on st, and wants a graph kept level with it to draw
// what one read anew does.
func tell(t *testing.T, st store.Store, seed uint64, steps int) (drawn int) {
	t.Helper()
	c := &clock{}
	s := &story{r: rand.New(rand.NewPCG(seed, 9)), c: c}
	kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	what := fmt.Sprintf("story %d", seed)
	for i := range steps {
		did := s.step(t, st)
		drawn += sameAsReference(t, fmt.Sprintf("%s, step %d: %s", what, i, did), kept, viewers[i%len(viewers)])
		if i%8 == 0 {
			if differ, err := kept.Differing(ctx); err != nil || len(differ) > 0 {
				t.Fatalf("%s, step %d: %s: %v are not held as recorded: %v", what, i, did, differ, err)
			}
		}
	}
	return drawn
}

func TestAGraphKeptLevelIsTheOneLoaded(t *testing.T) {
	drawn := 0
	for seed := range uint64(25) {
		drawn += tell(t, memory.New(), seed, 50)
	}
	if drawn < 5000 {
		t.Errorf("%d hops drawn, too few to say anything", drawn)
	}
}
