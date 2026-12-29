// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// shortest is the least time that anything may be kept, but for hops, which a
// monthly job needs for longer.
var shortest = store.Retention{Events: 24 * time.Hour, Runs: 7 * 24 * time.Hour, Hops: 400 * 24 * time.Hour}

// checkShortLimits records over a year of jobs of every rhythm on st, which is
// pruned all along, and on a store that is never pruned. Both draw every job
// alike.
func checkShortLimits(t *testing.T, st store.Store) {
	const day = 24 * time.Hour
	now := (&clock{}).now()
	whole := memory.New()
	var all []store.Record
	id := 0
	event := func(job string, kind store.JobKind, at time.Time, u store.RunUpdate) string {
		if u.ID == "" {
			id++
			u.ID = storetest.RunID(id)
		}
		d := store.Dataset{Ref: tableRef(job), Team: "team-a"}
		r := store.Record{Key: fmt.Sprint(len(all)), ReceivedAt: at, Time: at, Sender: "s", Team: "team-a", Raw: []byte("{}"),
			Job: &store.JobClaim{Ref: jobRef("team-a", job), Kind: kind, Integration: "SPARK"}, Run: &u}
		// As Flink does, a stream names its datasets at its start only.
		if kind != store.Stream || u.Type == lineage.Start {
			r.Datasets, r.Edges = []store.Dataset{d}, []store.EdgeClaim{{Dataset: d.Ref, Access: store.Writes}}
		}
		all = append(all, r)
		return u.ID
	}
	// every records a job's runs, the last one some time ago, the first over
	// a year before. fails says which end badly, counted from the last.
	every := func(job string, interval, ago time.Duration, fails ...int) {
		for n := 0; ; n++ {
			start := now.Add(-ago - time.Duration(n)*interval)
			if now.Sub(start) > 430*day {
				return
			}
			run := event(job, store.Batch, start, store.RunUpdate{Type: lineage.Start})
			typ := lineage.Complete
			if slices.Contains(fails, n) {
				typ = lineage.Fail
			}
			event(job, store.Batch, start.Add(10*time.Minute), store.RunUpdate{ID: run, Type: typ})
		}
	}
	every("daily", day, time.Hour)
	every("daily, stopped 4 days ago", day, 4*day)
	every("daily, stopped 9 days ago", day, 9*day)
	every("daily, 3 of the last 7 failed", day, time.Hour, 1, 3, 6)
	every("weekly", 7*day, 2*day)
	every("weekly, a day late", 7*day, 8*day)
	every("every 30 days", 30*day, 29*day)
	every("every 30 days, 5 days late", 30*day, 35*day)
	// The weekly task takes its schedule from the DAG's run above it.
	for hour := range 60 * 24 {
		start := now.Add(-time.Duration(hour)*time.Hour - 30*time.Minute)
		nominal := start.Truncate(time.Minute)
		dag := event("dag", store.Batch, start, store.RunUpdate{Type: lineage.Start, NominalStart: &nominal})
		event("dag", store.Batch, start.Add(5*time.Minute), store.RunUpdate{ID: dag, Type: lineage.Complete})
		if hour%(7*24) == 50 {
			task := store.RunUpdate{Type: lineage.Start, Parent: dag, ParentJob: jobRef("team-a", "dag")}
			task.ID = event("weekly task of an hourly DAG", store.Batch, start.Add(time.Minute), task)
			task.Type = lineage.Complete
			event("weekly task of an hourly DAG", store.Batch, start.Add(2*time.Minute), task)
		}
	}
	event("stream, silent for 20 days", store.Stream, now.Add(-20*day), store.RunUpdate{Type: lineage.Start})
	event("stream, silent for 420 days", store.Stream, now.Add(-420*day), store.RunUpdate{Type: lineage.Start})
	long := event("batch, running for 10 days", store.Batch, now.Add(-20*day), store.RunUpdate{Type: lineage.Start})
	event("batch, running for 10 days", store.Batch, now.Add(-19*day), store.RunUpdate{ID: long, Type: lineage.Complete})
	event("batch, running for 10 days", store.Batch, now.Add(-10*day), store.RunUpdate{Type: lineage.Start})

	slices.SortStableFunc(all, func(a, b store.Record) int { return a.Time.Compare(b.Time) })
	var gone store.Pruned
	pruned := func(at time.Time) {
		p, err := st.Prune(ctx, at, shortest)
		if err != nil {
			t.Fatal(err)
		}
		gone.Runs, gone.Edges, gone.Jobs = gone.Runs+p.Runs, gone.Edges+p.Edges, gone.Jobs+p.Jobs
	}
	next := all[0].Time.Add(9 * day)
	for len(all) > 0 {
		n := slices.IndexFunc(all, func(r store.Record) bool { return r.Time.After(next) })
		if n < 0 {
			n = len(all)
		}
		for _, s := range []store.Store{st, whole} {
			for _, o := range s.RecordAll(ctx, all[:n]) {
				if o.Err != nil || !o.Stored {
					t.Fatal(o)
				}
			}
		}
		all = all[n:]
		if next.Before(now) {
			pruned(next)
		}
		next = next.Add(9 * day)
	}
	pruned(now)
	if gone.Runs < 1000 || gone.Jobs != 0 || gone.Edges != 0 {
		t.Errorf("pruned %+v, want many runs and nothing else", gone)
	}

	draw := func(st store.Store) *storesrc.Source {
		l := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now)
		l.Level(ctx)
		return l.Source
	}
	short, unpruned := draw(st), draw(whole)
	for job, want := range map[string]journey.State{
		"daily":                         journey.StateOK,
		"daily, stopped 4 days ago":     journey.StateLate,
		"daily, stopped 9 days ago":     journey.StateLate,
		"daily, 3 of the last 7 failed": journey.StateUnknown,
		"weekly":                        journey.StateOK,
		"weekly, a day late":            journey.StateLate,
		"every 30 days":                 journey.StateOK,
		"every 30 days, 5 days late":    journey.StateLate,
		"weekly task of an hourly DAG":  journey.StateOK,
		"stream, silent for 20 days":    journey.StateUnknown,
		"stream, silent for 420 days":   journey.StateUnknown,
		"batch, running for 10 days":    journey.StateUnknown,
	} {
		root := storesrc.JobID(jobRef("team-a", job))
		a, err := short.Journey(ctx, view.Everything(), root, journey.Both, 2)
		got := text(t, a, err)
		if i := slices.IndexFunc(a.Hops, func(h journey.Hop) bool { return h.ID == root }); i < 0 || a.Hops[i].State != want {
			t.Errorf("%s is %+v, want it %q", job, a.Hops, want)
		}
		b, err := unpruned.Journey(ctx, view.Everything(), root, journey.Both, 2)
		if want := text(t, b, err); got != want {
			t.Errorf("%s is drawn\n     %s\nwant %s", job, got, want)
		}
		if (strings.HasPrefix(job, "stream") || strings.HasPrefix(job, "every")) && len(a.Hops) != 2 {
			t.Errorf("%s is drawn with %d hops, want it and its table", job, len(a.Hops))
		}
	}
	// Its team keeps the name of a job between two runs.
	r := store.Record{Key: "taken", ReceivedAt: now, Time: now, Sender: "s", Team: "team-b", Raw: []byte("{}"),
		Job: &store.JobClaim{Ref: jobRef("team-a", "every 30 days"), Kind: store.Batch}}
	if ok, err := st.Record(ctx, r); ok || err == nil {
		t.Error("another team has taken the name of a monthly job")
	}
}

func TestAShortLimitChangesNoState(t *testing.T) { checkShortLimits(t, memory.New()) }

// What Prune leaves of a job is counted from what a cadence is learned from.
func TestAStateIsReadFromRunsThatStay(t *testing.T) {
	if store.JudgedRuns != 3*health.Window || store.KeptRuns != 2*store.JudgedRuns {
		t.Errorf("%d runs are read and %d kept, with a cadence learned from %d", store.JudgedRuns, store.KeptRuns, health.Window)
	}
}
