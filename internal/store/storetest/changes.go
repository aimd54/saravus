// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

func jobHop(r lineage.Ref) store.HopRef     { return store.HopRef{Kind: store.JobHop, Ref: r} }
func datasetHop(r lineage.Ref) store.HopRef { return store.HopRef{Kind: store.DatasetHop, Ref: r} }

// now is the cursor after everything recorded so far.
func now(t *testing.T, s store.Store) store.Cursor {
	t.Helper()
	hops, next, whole, err := s.Changed(ctx, "")
	if err != nil || !whole || len(hops) != 0 || next == "" {
		t.Fatalf("from the zero cursor: %v, %q, whole %v, %v; want whole, no hop and a cursor", hops, next, whole, err)
	}
	return next
}

// wantChanged reads the list from since, wants exactly these hops, and
// returns the next cursor.
func wantChanged(t *testing.T, s store.Store, what string, since store.Cursor, want ...store.HopRef) store.Cursor {
	t.Helper()
	got, next, whole, err := s.Changed(ctx, since)
	if err != nil || whole {
		t.Fatalf("%s: whole %v, %v", what, whole, err)
	}
	slices.SortFunc(got, store.CompareHops)
	slices.SortFunc(want, store.CompareHops)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: changed %v, want %v", what, got, want)
	}
	return next
}

func anEventNotesItsHops(t *testing.T, s store.Store) {
	rs := Sales()
	recordAll(t, s, rs[:1])
	at := now(t, s)
	at = wantChanged(t, s, "nothing recorded", at)
	recordAll(t, s, rs[1:2])
	at = wantChanged(t, s, "the stream job's second event", at, jobHop(Flink), datasetHop(Topic), datasetHop(Ingest))
	at = wantChanged(t, s, "read already", at)
	recordAll(t, s, rs[2:])
	at = wantChanged(t, s, "nine events", at, jobHop(Spark), jobHop(Dash), datasetHop(Ingest), datasetHop(Gold))
	alone := store.Record{Key: "alone", ReceivedAt: At(5, 0, 0, 0), Time: At(5, 0, 0, 0), Sender: "s", Team: "team-sales", Raw: []byte("{}"),
		Datasets: []store.Dataset{{Ref: Gold, Team: "team-sales"}}}
	recordAll(t, s, []store.Record{alone})
	wantChanged(t, s, "a dataset's event", at, datasetHop(Gold))
}

func aRefusedOrRepeatedEventNotesNothing(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	at := now(t, s)
	if n := recordAll(t, s, Sales()); n != 0 {
		t.Fatalf("%d repeats recorded", n)
	}
	claimed := Sales()[0]
	claimed.Key, claimed.Team = "claimed", "team-sales"
	if _, err := s.Record(ctx, claimed); !errors.Is(err, store.ErrClaimed) {
		t.Fatalf("err %v, want ErrClaimed", err)
	}
	wantChanged(t, s, "refused and repeated events", at)
}

// chain is the job of the run n levels below the top one.
func chain(n int) store.JobClaim {
	return store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: fmt.Sprintf("level-%02d", n)}, Kind: store.Batch}
}

// recordChain records a run of chain(0) and one below it at each level down
// to deepest, all started on day.
func recordChain(t *testing.T, s store.Store, day, deepest int) {
	t.Helper()
	for i := range deepest + 1 {
		u := run(i, lineage.Start)
		if i > 0 {
			u.Parent, u.ParentJob = RunID(i-1), chain(i-1).Ref
		}
		recordAll(t, s, []store.Record{rec("level"+RunID(i), At(day, 0, i, 0), "team-sales", chain(i), u, nil, nil)})
	}
}

// What a run says is read by the runs up to MaxParents below it, and no
// further.
func aRunNotesTheJobsBelowIt(t *testing.T, s store.Store) {
	recordChain(t, s, 2, store.MaxParents+2)
	at := now(t, s)
	failed := run(1, lineage.Fail)
	failed.Error = "no space left"
	recordAll(t, s, []store.Record{rec("failed", At(2, 1, 0, 0), "team-sales", chain(1), failed, nil, nil)})
	var want []store.HopRef
	for i := 1; i <= store.MaxParents+1; i++ {
		want = append(want, jobHop(chain(i).Ref))
	}
	at = wantChanged(t, s, "the run at the second level", at, want...)
	// A run that is its own parent, and two that are each other's.
	for i, parent := range map[int]int{50: 50, 51: 52, 52: 51} {
		u := run(i, lineage.Start)
		u.Parent, u.ParentJob = RunID(parent), Spark
		recordAll(t, s, []store.Record{rec("cycle"+RunID(i), At(3, 0, 0, 0), "team-sales", spark, u, nil, nil)})
	}
	wantChanged(t, s, "cycles", at, jobHop(Spark))
}

func pruneNotesWhatItDeletes(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	at := now(t, s)
	prune := func(day, h, m, sec int) {
		t.Helper()
		if _, err := s.Prune(ctx, At(day, h, m, sec).Add(store.RunRetention)); err != nil {
			t.Fatal(err)
		}
	}
	// Raw events are no part of a hop.
	if p, err := s.Prune(ctx, At(4, 8, 30, 1).Add(store.RawRetention)); err != nil || p.Events == 0 {
		t.Fatalf("pruned %+v, %v; want events", p, err)
	}
	at = wantChanged(t, s, "raw events", at)
	prune(3, 12, 0, 0)
	at = wantChanged(t, s, "runs of two jobs", at, jobHop(Flink), jobHop(Spark))
	// The stream job's edges, last seen the 3rd at 12:00, and with them the
	// job and the topic. The table it wrote stays, read by the daily job.
	prune(3, 12, 0, 1)
	at = wantChanged(t, s, "the stream job", at, jobHop(Flink), datasetHop(Topic), datasetHop(Ingest))
	prune(5, 0, 0, 0)
	at = wantChanged(t, s, "everything left", at, jobHop(Spark), jobHop(Dash), datasetHop(Ingest), datasetHop(Gold))
	prune(5, 0, 0, 0)
	wantChanged(t, s, "nothing left", at)
}

// A run takes its schedule from above, so one whose parent is deleted reads
// otherwise. A run with no time goes with its job.
func pruneNotesTheJobsBelowADeletedRun(t *testing.T, s store.Store) {
	for i, job := range []store.JobClaim{chain(0), chain(1)} {
		u := run(i, lineage.Running)
		if i == 1 {
			u.Type = lineage.Start
		}
		below := run(10+i, lineage.Start)
		below.Parent, below.ParentJob = RunID(i), job.Ref
		recordAll(t, s, []store.Record{
			rec("above"+RunID(i), At(1, 0, 0, 0), "team-sales", job, u, nil, nil),
			rec("below"+RunID(i), At(9, 0, 0, 0), "team-sales", chain(2+i), below, nil, nil),
		})
	}
	at := now(t, s)
	p, err := s.Prune(ctx, At(5, 0, 0, 0).Add(store.RunRetention))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "pruned", p, store.Pruned{Events: 4, Runs: 1, Jobs: 2})
	wantChanged(t, s, "two deleted runs", at, jobHop(chain(0).Ref), jobHop(chain(1).Ref), jobHop(chain(2).Ref), jobHop(chain(3).Ref))
}

// Reading changes nothing: a cursor kept by a reader that failed, or by a
// second one, gives the same again.
func aCursorIsReadAgain(t *testing.T, s store.Store) {
	at := now(t, s)
	rs := Sales()
	recordAll(t, s, rs[:1])
	first := []store.HopRef{jobHop(Flink), datasetHop(Topic), datasetHop(Ingest)}
	wantChanged(t, s, "the first read", at, first...)
	wantChanged(t, s, "the same read again", at, first...)
	recordAll(t, s, rs[2:3])
	wantChanged(t, s, "a later read from the same cursor", at, append(first, jobHop(Spark), datasetHop(Gold))...)
}

func hopsReadsTheSameAsEverything(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	night(t, s, 1, 2, lineage.Complete)
	night(t, s, 2, 3, lineage.Fail)
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unknown, schedulers := lineage.Ref{Namespace: "team-sales", Name: "nothing"}, 0
	// The dataset named like a job is not that job.
	for name, refs := range map[string][]store.HopRef{
		"none":              {},
		"a job":             {jobHop(Spark)},
		"a dataset":         {datasetHop(Ingest)},
		"named twice":       {jobHop(Spark), datasetHop(Gold), jobHop(Spark), datasetHop(Gold)},
		"not recorded":      {jobHop(unknown), datasetHop(unknown), datasetHop(Spark), jobHop(Gold)},
		"parts of a run":    {jobHop(dagJob.Ref), jobHop(appendJob.Ref)},
		"both ends of some": {jobHop(Flink), datasetHop(Topic), datasetHop(Gold), jobHop(Dash)},
	} {
		for _, limit := range []int{1, 10} {
			all, err := s.AllJobRuns(ctx, limit)
			if err != nil {
				t.Fatal(err)
			}
			want := store.Hops{Graph: store.Graph{Datasets: []store.Dataset{}, Jobs: []store.Job{}, Edges: []store.Edge{}}, Runs: map[lineage.Ref][]store.JobRun{}, Teams: map[store.HopRef]string{}}
			teams := map[store.HopRef]string{}
			for _, d := range g.Datasets {
				teams[datasetHop(d.Ref)] = d.Team
				if slices.Contains(refs, datasetHop(d.Ref)) {
					want.Datasets = append(want.Datasets, d)
				}
			}
			for _, j := range g.Jobs {
				teams[jobHop(j.Ref)] = j.Team
				if slices.Contains(refs, jobHop(j.Ref)) {
					want.Jobs = append(want.Jobs, j)
					if rs := all[j.Ref]; rs != nil {
						want.Runs[j.Ref] = rs
					}
				}
			}
			for _, e := range g.Edges {
				if slices.Contains(refs, jobHop(e.Job)) || slices.Contains(refs, datasetHop(e.Dataset)) {
					want.Edges = append(want.Edges, e)
					want.Teams[jobHop(e.Job)], want.Teams[datasetHop(e.Dataset)] = teams[jobHop(e.Job)], teams[datasetHop(e.Dataset)]
				}
			}
			for _, rs := range want.Runs {
				for _, r := range rs {
					if by := jobHop(r.ScheduledJob); r.Scheduled != nil {
						want.Teams[by] = teams[by]
						schedulers++
					}
				}
			}
			owners, err := s.Teams(ctx, refs)
			if err != nil {
				t.Fatal(err)
			}
			for r := range teams {
				if !slices.Contains(refs, r) {
					delete(teams, r)
				}
			}
			equal(t, name+", the teams", owners, teams)
			got, err := s.Hops(ctx, refs, limit)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, name, got, want)
		}
	}
	if schedulers == 0 {
		t.Error("no run has a schedule")
	}
	if got, err := s.Hops(ctx, []store.HopRef{datasetHop(Ingest)}, 1); err != nil || len(got.Edges) != 2 {
		t.Fatalf("the edges of a table one job writes and one reads: %+v, %v", got.Edges, err)
	}
	runs, err := s.AllJobRuns(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []store.HopRef
	for job := range runs {
		jobs = append(jobs, jobHop(job))
	}
	with, err := s.Hops(ctx, jobs, 1)
	if err != nil {
		t.Fatal(err)
	}
	without, err := s.Hops(ctx, jobs, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(with.Runs) != len(jobs) || len(without.Jobs) != len(jobs) || len(without.Edges) == 0 {
		t.Fatalf("%d jobs with runs, and %d with %d edges without, of %d", len(with.Runs), len(without.Jobs), len(without.Edges), len(jobs))
	}
	equal(t, "without runs, the edges", without.Edges, with.Edges)
	for job, runs := range without.Runs {
		if len(runs) > 0 {
			t.Errorf("%d runs of %v with a limit of 0", len(runs), job)
		}
	}
}

// ownersNameEveryHop wants Owners to give the hops of Graph and their teams.
func ownersNameEveryHop(t *testing.T, s store.Store) {
	same := func(what string, hops int) {
		t.Helper()
		g, err := s.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := map[store.HopRef]string{}
		for _, d := range g.Datasets {
			want[datasetHop(d.Ref)] = d.Team
		}
		for _, j := range g.Jobs {
			want[jobHop(j.Ref)] = j.Team
		}
		got, err := s.Owners(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) != hops || !maps.Equal(got, want) {
			t.Fatalf("%s: %v, want the %d of %v", what, got, hops, want)
		}
	}
	same("nothing recorded", 0)
	recordAll(t, s, Sales())
	// A job and a dataset of one name are two hops.
	twin := store.Record{Key: "twin", ReceivedAt: At(5, 0, 0, 0), Time: At(5, 0, 0, 0), Sender: "s", Team: "team-sales", Raw: []byte("{}"),
		Datasets: []store.Dataset{{Ref: Spark, Team: "team-elsewhere"}}}
	recordAll(t, s, []store.Record{twin})
	same("a small history", 7)
	if _, err := s.Prune(ctx, At(3, 12, 0, 1).Add(store.RunRetention)); err != nil {
		t.Fatal(err)
	}
	same("the stream job pruned", 5)
}

// aReadSeesOneMoment records an event between two reads of one Read.
func aReadSeesOneMoment(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	late := rec("late", At(9, 1, 0, 0), "team-sales", spark, run(77, lineage.Complete), nil, nil)
	done := make(chan error, 1)
	ref := []store.HopRef{jobHop(Spark)}
	count := func(ctx context.Context, r store.Reader) (hops, runs int) {
		h, err := r.Hops(ctx, ref, 100)
		if err != nil {
			t.Error(err)
		}
		rs, err := r.JobRuns(ctx, Spark, 100)
		if err != nil {
			t.Error(err)
		}
		teams, err := r.Teams(ctx, ref)
		if err != nil || teams[ref[0]] != "team-sales" {
			t.Errorf("teams %v, %v", teams, err)
		}
		return len(h.Runs[Spark]), len(rs)
	}
	var before, after [2]int
	if err := s.Read(ctx, func(ctx context.Context, r store.Reader) error {
		before[0], before[1] = count(ctx, r)
		go func() { _, err := s.Record(context.WithoutCancel(ctx), late); done <- err }()
		select {
		case err := <-done:
			done <- err
		case <-time.After(200 * time.Millisecond): // the store may hold it back
		}
		after[0], after[1] = count(ctx, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Errorf("one Read saw %v runs, then %v", before, after)
	}
	if _, runs := count(ctx, s); runs != before[1]+1 {
		t.Errorf("%d runs afterwards, want one more than %d", runs, before[1])
	}
	stop := errors.New("stop")
	if err := s.Read(ctx, func(context.Context, store.Reader) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("the error of f: %v", err)
	}
}
