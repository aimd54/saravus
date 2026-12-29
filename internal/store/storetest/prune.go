// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/merge"
)

const day = 24 * time.Hour

// Keep is how long the tests keep things when they do not say otherwise.
var Keep = store.Retention{Events: 14 * day, Runs: 90 * day, Hops: 400 * day}

var pruneTests = []struct {
	name string
	f    func(t *testing.T, s store.Store)
}{
	{"PruneRemovesWhatIsPastRetention", pruneRemovesWhatIsPastRetention},
	{"PruneRemovesRawEventsByDay", pruneRemovesRawEventsByDay},
	{"PruneNotesWhatItDeletes", pruneNotesWhatItDeletes},
	{"PruneNotesTheJobsBelowADeletedRun", pruneNotesTheJobsBelowADeletedRun},
	{"PruneKeepsTheNewestRunsOfEachJob", pruneKeepsTheNewestRunsOfEachJob},
	{"PruneKeepsARunAboveAnother", pruneKeepsARunAboveAnother},
	{"PruneKeepsAStreamThatHasNotEnded", pruneKeepsAStreamThatHasNotEnded},
	{"PruneDeletesTheSameAsInMemory", pruneDeletesTheSameAsInMemory},
}

// RunPrune runs the tests of Prune alone, their events in one group.
func RunPrune(t *testing.T, open func(t *testing.T) store.Store) {
	for _, tc := range pruneTests {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			t.Cleanup(s.Close)
			tc.f(t, sent{s, func(rs []store.Record) [][]store.Record { return [][]store.Record{rs} }})
		})
	}
}

func prune(t *testing.T, s store.Store, now time.Time, keep store.Retention) store.Pruned {
	t.Helper()
	p, err := s.Prune(ctx, now, keep)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Crowd is KeptRuns runs of a job, a second apart from at on, numbered from
// first: older ones are no longer among its newest.
func Crowd(job store.JobClaim, team string, at time.Time, first int) (rs []store.Record) {
	for i := range store.KeptRuns {
		rs = append(rs, rec(fmt.Sprint("crowd ", job.Name, " ", first+i), at.Add(time.Duration(i)*time.Second), team, job, run(first+i, lineage.Complete), nil, nil))
	}
	return rs
}

func pruneRemovesWhatIsPastRetention(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	last := At(4, 8, 30, 1)
	equal(t, "pruned at 15 days", prune(t, s, last.Add(15*day), Keep), store.Pruned{EventDays: 4})
	sn := snap(t, s)
	if len(sn.Events) != 0 || len(sn.Graph.Jobs) != 3 || len(sn.Runs[Spark.String()]) != 3 {
		t.Fatalf("after 15 days: %d events, %d jobs, %d daily runs", len(sn.Events), len(sn.Graph.Jobs), len(sn.Runs[Spark.String()]))
	}
	equal(t, "pruned past the runs' limit", prune(t, s, last.Add(Keep.Runs+day), Keep), store.Pruned{})
	equal(t, "the runs, each among its job's newest", snap(t, s).Runs, sn.Runs)
	// The daily job's edge on the 4th at 02:11 is past its limit, and the
	// dashboard's at 08:30 is not. The table the stream writes stays.
	equal(t, "pruned past the hops' limit", prune(t, s, At(4, 8, 30, 0).Add(Keep.Hops), Keep), store.Pruned{Edges: 2, Jobs: 1})
	equal(t, "pruned a second later", prune(t, s, last.Add(Keep.Hops), Keep), store.Pruned{Edges: 1, Jobs: 1, Datasets: 1})
	sn = snap(t, s)
	equal(t, "what the stream keeps", sn.Graph, store.Graph{Datasets: []store.Dataset{
		{Ref: Ingest, Team: "team-ingest", FirstSeen: At(1, 0, 0, 0), LastSeen: At(4, 2, 11, 0)}, wantDatasets[1]}, Jobs: wantJobs[:1], Edges: wantEdges[:2]})
	recordAll(t, s, []store.Record{rec("ended", At(5, 0, 0, 0), "team-ingest", flink, run(1, lineage.Complete), nil, nil)})
	equal(t, "pruned once the stream has ended", prune(t, s, At(5, 0, 0, 1).Add(Keep.Hops), Keep), store.Pruned{EventDays: 1, Edges: 2, Jobs: 1, Datasets: 2})
	if sn = snap(t, s); len(sn.Graph.Datasets)+len(sn.Graph.Jobs)+len(sn.Graph.Edges) != 0 {
		t.Fatalf("left after pruning everything: %+v", sn.Graph)
	}
}

// A day of raw events goes once all of it is past the limit, and with a limit
// of 0 every day goes, today and later included.
func pruneRemovesRawEventsByDay(t *testing.T, s store.Store) {
	at := func(key string, at time.Time) store.Record {
		r := rec(key, at, "team-sales", spark, nil, nil, nil)
		r.ReceivedAt = at
		return r
	}
	recordAll(t, s, []store.Record{at("1", At(1, 0, 0, 0)), at("2", At(1, 23, 59, 59)), at("3", At(2, 0, 0, 0)), at("4", At(3, 12, 0, 0)), at("5", At(4, 0, 0, 0))})
	keep := Keep
	keep.Events = day
	equal(t, "pruned a second early", prune(t, s, At(2, 23, 59, 59), keep), store.Pruned{})
	equal(t, "pruned at midnight", prune(t, s, At(3, 0, 0, 0), keep), store.Pruned{EventDays: 1})
	equal(t, "left", snap(t, s).Events, []string{"3", "4", "5"})
	graph := snap(t, s).Graph
	keep.Events = 0
	equal(t, "pruned with none kept", prune(t, s, At(3, 0, 0, 0), keep), store.Pruned{EventDays: 3})
	sn := snap(t, s)
	equal(t, "raw events left", len(sn.Events), 0)
	equal(t, "the graph", sn.Graph, graph)
}

// A job keeps its KeptRuns newest runs, however old. Of the others, those that
// started and ended before the limit go. Two runs of one time are told apart by
// their ID.
func pruneKeepsTheNewestRunsOfEachJob(t *testing.T, s store.Store) {
	many, few := chain(0), chain(1)
	keep := store.Retention{Events: day, Runs: 7 * day, Hops: 400 * day}
	const extra = 5
	// Runs start two at a time, so the oldest one kept and the newest one
	// deleted started together. Run 2 ends on the 20th.
	var rs []store.Record
	for i := range store.KeptRuns + extra {
		at := At(1, 0, i/2, 0)
		rs = append(rs, rec(fmt.Sprint("start", i), at, "team-sales", many, run(i, lineage.Start), nil, nil))
		if i == 2 {
			at = At(20, 0, 0, 0)
		}
		rs = append(rs, rec(fmt.Sprint("end", i), at, "team-sales", many, run(i, lineage.Complete), nil, nil))
		if i < store.KeptRuns {
			rs = append(rs, rec(fmt.Sprint("few", i), at, "team-sales", few, run(1000+i, lineage.Start), nil, nil))
		}
	}
	// A run without a time is listed last, and takes no other's place.
	rs = append(rs, rec("timeless", At(1, 0, 0, 0), "team-sales", many, run(900, lineage.Running), nil, nil))
	recordAll(t, s, rs)
	at := now(t, s)
	equal(t, "pruned before the limit", prune(t, s, At(8, 0, 0, 0), keep).Runs, int64(0))
	at = wantChanged(t, s, "before the limit", at)
	// Runs 0 to 4 are not among the newest.
	equal(t, "pruned past the limit", prune(t, s, At(9, 0, 0, 0), keep).Runs, int64(extra-1))
	at = wantChanged(t, s, "past the limit", at, jobHop(many.Ref))
	var want []string
	for i := store.KeptRuns + extra - 1; i >= extra; i-- {
		want = append(want, RunID(i))
	}
	want = append(want, RunID(2), RunID(900))
	left, err := s.Runs(ctx, many.Ref, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range left {
		got = append(got, r.ID)
	}
	equal(t, "the runs left", got, want)
	if left, err := s.Runs(ctx, few.Ref, 1000); err != nil || len(left) != store.KeptRuns {
		t.Errorf("%d runs left of a job with few, %v; want %d", len(left), err, store.KeptRuns)
	}
	equal(t, "pruned again", prune(t, s, At(9, 0, 0, 0), keep), store.Pruned{})
	wantChanged(t, s, "again", at)
}

// Each level of a chain is the only reason for the one above it to stay. Once
// the lowest is past the limit, one pass deletes them all. A parent that is
// named without its job keeps nothing, and nor does a run that names itself.
func pruneKeepsARunAboveAnother(t *testing.T, s store.Store) {
	const deepest = 3
	keep := store.Retention{Events: 400 * day, Runs: 7 * day, Hops: 400 * day}
	for i := range deepest + 1 {
		u := run(i, lineage.Start)
		if i > 0 {
			u.Parent, u.ParentJob = RunID(i-1), chain(i-1).Ref
		}
		at := At(1, 0, i, 0)
		if i == deepest {
			at = At(10, 0, 0, 0)
		}
		recordAll(t, s, []store.Record{rec(fmt.Sprint("level", i), at, "team-sales", chain(i), u, nil, nil)})
		recordAll(t, s, Crowd(chain(i), "team-sales", At(20, 0, 0, 0), 1000*(i+1)))
	}
	itself, nameless, below := run(50, lineage.Start), run(51, lineage.Start), run(52, lineage.Start)
	itself.Parent, itself.ParentJob = RunID(50), chain(0).Ref
	below.Parent = RunID(51)
	recordAll(t, s, []store.Record{
		rec("itself", At(1, 0, 0, 0), "team-sales", chain(0), itself, nil, nil),
		rec("nameless", At(1, 0, 0, 0), "team-sales", chain(0), nameless, nil, nil),
		rec("below nameless", At(20, 0, 0, 0), "team-sales", chain(4), below, nil, nil),
	})
	at := now(t, s)
	equal(t, "pruned with the lowest run young", prune(t, s, At(16, 0, 0, 0), keep), store.Pruned{Runs: 2})
	at = wantChanged(t, s, "with the lowest run young", at, jobHop(chain(0).Ref))
	equal(t, "pruned with the lowest run old", prune(t, s, At(18, 0, 0, 0), keep), store.Pruned{Runs: deepest + 1})
	at = wantChanged(t, s, "with the lowest run old", at, jobHop(chain(0).Ref), jobHop(chain(1).Ref), jobHop(chain(2).Ref), jobHop(chain(3).Ref))
	equal(t, "pruned again", prune(t, s, At(18, 0, 0, 0), keep), store.Pruned{})
	wantChanged(t, s, "again", at)
}

// A stream whose newest run has no end stays with its edges, its datasets and
// its team. Any other job goes, and its name is free.
func pruneKeepsAStreamThatHasNotEnded(t *testing.T, s store.Store) {
	job := func(name string, kind store.JobKind) store.JobClaim {
		return store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: name}, Kind: kind}
	}
	open, heard, ended, batch, never := job("open", store.Stream), job("heard", store.Stream), job("ended", store.Stream), job("batch", store.Batch), job("never", store.Stream)
	recordAll(t, s, []store.Record{
		rec("1", At(1, 0, 0, 0), "team-sales", open, run(1, lineage.Start), nil, gold),
		rec("2", At(1, 1, 0, 0), "team-sales", open, run(1, lineage.Abort), nil, nil),
		rec("3", At(2, 0, 0, 0), "team-sales", open, run(2, lineage.Start), in, nil),
		rec("4", At(2, 0, 0, 0), "team-sales", heard, run(3, lineage.Running), nil, nil),
		rec("5", At(1, 0, 0, 0), "team-sales", ended, run(4, lineage.Start), nil, []lineage.Ref{Topic}),
		rec("6", At(2, 0, 0, 0), "team-sales", ended, run(5, lineage.Start), nil, nil),
		rec("7", At(2, 1, 0, 0), "team-sales", ended, run(5, lineage.Fail), nil, nil),
		rec("8", At(2, 0, 0, 0), "team-sales", batch, run(6, lineage.Start), nil, gold),
		rec("9", At(2, 0, 0, 0), "team-sales", never, nil, nil, nil),
	})
	at := now(t, s)
	keep := store.Retention{Events: day, Runs: 35 * day, Hops: 35 * day}
	later := At(3, 0, 0, 0).Add(2 * 400 * day)
	equal(t, "pruned", prune(t, s, later, keep), store.Pruned{EventDays: 2, Edges: 2, Jobs: 3, Datasets: 1})
	wantChanged(t, s, "pruned", at, jobHop(ended.Ref), jobHop(batch.Ref), jobHop(never.Ref), datasetHop(Topic), datasetHop(Gold))
	left := snap(t, s)
	var names []string
	for _, j := range left.Graph.Jobs {
		names = append(names, j.Name)
	}
	slices.Sort(names)
	equal(t, "jobs left", names, []string{"heard", "open"})
	if len(left.Graph.Edges) != 2 || len(left.Graph.Datasets) != 2 || len(left.Runs[open.String()]) != 2 {
		t.Errorf("left %+v, want the open stream's two edges, two datasets and two runs", left)
	}
	for claim, free := range map[store.JobClaim]bool{open: false, ended: true} {
		stored, err := s.Record(ctx, rec("taken "+claim.Name, later, "team-other", claim, run(9, lineage.Start), nil, nil))
		if stored != free || (err == nil) != free {
			t.Errorf("another team's event for %s: %v, %v; want it recorded: %v", claim.Name, stored, err, free)
		}
	}
}

// longHistory is runs of a few jobs over two years, some under others, with a
// few that never end, that last for weeks, or of which only a middle is known.
func longHistory(r *rand.Rand) (rs []store.Record) {
	jobs := []store.JobClaim{{Kind: store.Batch}, {Kind: store.Batch}, {Kind: store.Stream}, {Kind: store.Stream}, {Kind: store.Dashboard}, {Kind: store.Stream}}
	for i := range jobs {
		jobs[i].Ref = lineage.Ref{Namespace: "long", Name: string("aBcDeF"[i])}
	}
	sets := []lineage.Ref{Ingest, Gold, Topic}
	const runs = 700
	of := make([]int, runs)
	for i := range runs {
		// Half of the jobs stop after some time, at different ones.
		of[i] = r.IntN(len(jobs))
		if i > runs/4 && r.IntN(3) > 0 {
			of[i] = r.IntN(2)
		}
	}
	event := func(i int, at time.Time, u store.RunUpdate) {
		u.ID = RunID(i)
		var reads []lineage.Ref
		if r.IntN(6) == 0 {
			reads = sets[r.IntN(3):]
		}
		e := rec(fmt.Sprint("long ", len(rs)), at, "team-sales", jobs[of[i]], &u, reads, nil)
		// On some forty days, since a store may hold each day apart.
		e.ReceivedAt = at.Truncate(20 * day)
		rs = append(rs, e)
	}
	for i := range runs {
		at := At(1, 0, 0, 0).Add(time.Duration(i) * day).Add(time.Duration(r.IntN(48)) * time.Hour)
		u := store.RunUpdate{Type: lineage.Start}
		if r.IntN(3) == 0 {
			p := max(0, i-1-r.IntN(200)) + r.IntN(3)/2*r.IntN(3)
			u.Parent = RunID(p)
			if r.IntN(8) > 0 && p < runs {
				u.ParentJob = jobs[of[p]].Ref
			}
		}
		switch r.IntN(12) {
		case 0:
			u.Type = lineage.Running
		case 1:
			u.Type = lineage.Complete
		}
		event(i, at, u)
		if u.Type == lineage.Start && r.IntN(8) > 0 {
			event(i, at.Add(time.Duration(r.IntN(30))*time.Hour*time.Duration(1+r.IntN(8)/7*20)), store.RunUpdate{Type: lineage.Complete})
		}
	}
	return rs
}

// everyRun is each job's runs, newest first.
func everyRun(t *testing.T, s store.Store) map[lineage.Ref][]store.Run {
	t.Helper()
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[lineage.Ref][]store.Run{}
	for _, j := range g.Jobs {
		if out[j.Ref], err = s.Runs(ctx, j.Ref, 100_000); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// checkRuns says of each run whether it had to stay: it is one of its job's
// newest, it did not start and end before the limit, or it is above a run that
// stayed.
func checkRuns(t *testing.T, before, after map[lineage.Ref][]store.Run, limit time.Time) (gone int) {
	t.Helper()
	left, above := map[merge.RunKey]bool{}, map[merge.RunKey]bool{}
	for job, rs := range after {
		for _, r := range rs {
			k, parent := merge.RunKey{ID: r.ID, Job: job}, merge.RunKey{ID: r.Parent, Job: r.ParentJob}
			left[k] = true
			if parent != k && parent.Job.Name != "" {
				above[parent] = true
			}
		}
	}
	for job := range after {
		for i, r := range before[job] {
			k := merge.RunKey{ID: r.ID, Job: job}
			young := r.Start == nil && r.End == nil || r.Start != nil && !r.Start.Before(limit) || r.End != nil && !r.End.Before(limit)
			if stay := i < store.KeptRuns || young || above[k]; stay != left[k] {
				t.Errorf("run %d of %s, %v to %v: left %v, want %v", i, job, r.Start, r.End, left[k], stay)
			}
			if !left[k] {
				gone++
			}
		}
	}
	return gone
}

// Whatever the history and the limits, a store deletes what the one in memory
// does, says that the same hops changed, and leaves each run that has a reason
// to stay.
func pruneDeletesTheSameAsInMemory(t *testing.T, s store.Store) {
	r := random(t)
	reference := memory.New()
	rs := longHistory(r)
	recordAll(t, s, rs)
	recordAll(t, sent{reference, s.(sent).groups}, rs)
	at, refAt := now(t, s), now(t, reference)
	var total store.Pruned
	for _, days := range []int{300, 500, 720, 900, 1500} {
		keep := store.Retention{Events: time.Duration(1+r.IntN(90)) * day, Runs: time.Duration(7+r.IntN(90)) * day}
		keep.Hops = keep.Runs + time.Duration(35+r.IntN(300))*day
		when := At(1, 0, 0, 0).Add(time.Duration(days) * day)
		before := everyRun(t, s)
		// A job takes its runs with it, and what they alone kept goes in the
		// next pass.
		var p store.Pruned
		for pass := 1; ; pass++ {
			got, want := prune(t, s, when, keep), prune(t, reference, when, keep)
			equal(t, fmt.Sprintf("pass %d at day %d", pass, days), got, want)
			p.Runs, p.Edges, p.Jobs = p.Runs+got.Runs, p.Edges+got.Edges, p.Jobs+got.Jobs
			if got == (store.Pruned{}) {
				break
			}
			if pass > 1 && p.Jobs == 0 {
				t.Errorf("day %d: pass %d deleted %+v", days, pass, got)
			}
		}
		after := everyRun(t, s)
		if gone := checkRuns(t, before, after, when.Add(-keep.Runs)); p.Jobs == 0 && int64(gone) != p.Runs {
			t.Errorf("day %d: %d runs are gone, and %d are said to be", days, gone, p.Runs)
		}
		equal(t, fmt.Sprintf("runs left at day %d", days), after, everyRun(t, reference))
		equal(t, fmt.Sprintf("rows left at day %d", days), snap(t, s).Graph, snap(t, reference).Graph)
		hops, next, _, err := reference.Changed(ctx, refAt)
		if err != nil {
			t.Fatal(err)
		}
		at, refAt = wantChanged(t, s, fmt.Sprintf("pruned at day %d", days), at, hops...), next
		total.Runs, total.Edges, total.Jobs = total.Runs+p.Runs, total.Edges+p.Edges, total.Jobs+p.Jobs
	}
	if total.Runs < 20 || total.Edges == 0 || total.Jobs == 0 {
		t.Errorf("pruned %+v in all, too little to say anything", total)
	}
}
