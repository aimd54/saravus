// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/store"
)

// portion is how many jobs a load reads at a time.
const portion = 1000

// rows are jobs in rows of ten, each reading the table of the one before it
// and writing its own, with 42 daily runs a job, as a load reads them.
func rows(jobs int) (refs [][]store.HopRef, answers []store.Hops) {
	l := newLake()
	first := noon.Add(-200 * 24 * time.Hour)
	add := func(hops []store.HopRef) { refs = append(refs, hops) }
	var sets []store.HopRef
	for i := range jobs + jobs/10 {
		sets = append(sets, datasetRef(l.table(fmt.Sprintf("team-%d", i/11%7), fmt.Sprintf("table %07d of a lake", i), first)))
	}
	add(sets)
	var some []store.HopRef
	for i := range jobs {
		r := l.job(fmt.Sprintf("team-%d", i/10%7), fmt.Sprintf("job %07d of a team", i), store.Completed)
		l.runs[r] = nil
		for d := range 42 {
			start := noon.Add(-time.Duration(d)*24*time.Hour - 2*time.Hour)
			end, n := start.Add(10*time.Minute), int64(d)
			l.runs[r] = append(l.runs[r], store.JobRun{Scheduled: &start,
				Run: store.Run{ID: fmt.Sprintf("%08d-0000-7000-8000-%012d", i, d), Job: r, Start: &start, End: &end, Outcome: store.Completed, Rows: &n}})
		}
		at := i/10*11 + i%10
		l.join(r, store.Reads, sets[at].Ref, noon)
		l.join(r, store.Writes, sets[at+1].Ref, noon)
		if some = append(some, jobRef(r)); len(some) == portion || i == jobs-1 {
			add(some)
			some = nil
		}
	}
	for _, r := range refs {
		answers = append(answers, l.hops(r))
	}
	return refs, answers
}

func heap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// BenchmarkLoad times making a graph of what a store answered, and reports
// the memory it holds for each job, its tables, edges and facts included.
func BenchmarkLoad(b *testing.B) {
	for _, jobs := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprint(jobs), func(b *testing.B) {
			before := heap()
			refs, answers := rows(jobs)
			load := func() *Graph {
				g := New(health.Defaults())
				for i := range refs {
					g.Apply(refs[i], answers[i])
				}
				return g
			}
			for b.Loop() {
				load()
			}
			// The names in the graph are those of the answers, which go.
			g := load()
			refs, answers = nil, nil
			held := float64(heap()) - float64(before)
			runtime.KeepAlive(g)
			b.ReportMetric(held/float64(jobs), "B/job")
		})
	}
}

// BenchmarkApply times one event of a job that reads a table and writes
// another.
func BenchmarkApply(b *testing.B) {
	for _, jobs := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprint(jobs), func(b *testing.B) {
			refs, answers := rows(jobs)
			g := New(health.Defaults())
			for i := range refs {
				g.Apply(refs[i], answers[i])
			}
			noted := []store.HopRef{refs[0][0], refs[0][1], refs[1][0]}
			h := store.Hops{Runs: answers[1].Runs}
			for _, d := range answers[0].Datasets {
				if slices.Contains(noted, datasetRef(d.Ref)) {
					h.Datasets = append(h.Datasets, d)
				}
			}
			for _, j := range answers[1].Jobs {
				if slices.Contains(noted, jobRef(j.Ref)) {
					h.Jobs = append(h.Jobs, j)
				}
			}
			for _, e := range answers[0].Edges {
				if slices.Contains(noted, jobRef(e.Job)) || slices.Contains(noted, datasetRef(e.Dataset)) {
					h.Edges = append(h.Edges, e)
				}
			}
			for b.Loop() {
				g.Apply(noted, h)
			}
		})
	}
}
