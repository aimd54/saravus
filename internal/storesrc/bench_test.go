// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// held is a store that answers at once and never changes, so that drawing
// alone is timed.
type held struct {
	store.Store
	graph store.Graph
	runs  map[lineage.Ref][]store.JobRun
}

func (h held) Graph(context.Context) (store.Graph, error) { return h.graph, nil }
func (h held) AllJobRuns(context.Context, int) (map[lineage.Ref][]store.JobRun, error) {
	return h.runs, nil
}

func (h held) Changed(_ context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	return nil, "read", since == "", nil
}

func (h held) Owners(context.Context) (map[store.HopRef]string, error) {
	owners := map[store.HopRef]string{}
	for _, d := range h.graph.Datasets {
		owners[store.HopRef{Kind: store.DatasetHop, Ref: d.Ref}] = d.Team
	}
	for _, j := range h.graph.Jobs {
		owners[store.HopRef{Kind: store.JobHop, Ref: j.Ref}] = j.Team
	}
	return owners, nil
}

func (h held) Hops(_ context.Context, refs []store.HopRef, _ int) (store.Hops, error) {
	named := map[store.HopRef]bool{}
	for _, r := range refs {
		named[r] = true
	}
	out := store.Hops{Runs: map[lineage.Ref][]store.JobRun{}}
	for _, d := range h.graph.Datasets {
		if named[store.HopRef{Kind: store.DatasetHop, Ref: d.Ref}] {
			out.Datasets = append(out.Datasets, d)
		}
	}
	for _, j := range h.graph.Jobs {
		if named[store.HopRef{Kind: store.JobHop, Ref: j.Ref}] {
			out.Jobs = append(out.Jobs, j)
			out.Runs[j.Ref] = h.runs[j.Ref]
		}
	}
	for _, e := range h.graph.Edges {
		if named[store.HopRef{Kind: store.JobHop, Ref: e.Job}] || named[store.HopRef{Kind: store.DatasetHop, Ref: e.Dataset}] {
			out.Edges = append(out.Edges, e)
		}
	}
	return out, nil
}

// chains is a store of jobs in rows of ten, each reading the table of the
// one before it and writing its own, with 42 daily runs a job.
func chains(jobs int) held {
	h := held{runs: map[lineage.Ref][]store.JobRun{}}
	first := boardNow.Add(-200 * 24 * time.Hour)
	for i := range jobs + jobs/10 {
		h.graph.Datasets = append(h.graph.Datasets, store.Dataset{Ref: tableRef(fmt.Sprintf("t%05d.%02d", i/11, i%11)), Team: fmt.Sprintf("team-%d", i/11%7), FirstSeen: first, LastSeen: boardNow})
	}
	for i := range jobs {
		j := jobRef(fmt.Sprintf("team-%d", i/10%7), fmt.Sprintf("job%05d", i))
		h.graph.Jobs = append(h.graph.Jobs, store.Job{Ref: j, Team: j.Namespace, Kind: store.Batch, FirstSeen: first, LastSeen: boardNow})
		for k, access := range []store.Access{store.Reads, store.Writes} {
			h.graph.Edges = append(h.graph.Edges, store.Edge{Job: j, Dataset: tableRef(fmt.Sprintf("t%05d.%02d", i/10, i%10+k)), Access: access, FirstSeen: first, LastSeen: boardNow})
		}
		for d := range 42 {
			start := boardNow.Add(-time.Duration(d)*24*time.Hour - 2*time.Hour)
			end := start.Add(10 * time.Minute)
			h.runs[j] = append(h.runs[j], store.JobRun{Run: store.Run{ID: fmt.Sprintf("run-%d-%d", i, d), Job: j, Start: &start, End: &end, Outcome: store.Completed}, Scheduled: &start})
		}
	}
	return h
}

// BenchmarkDraw times drawing from the graph held, beside the reference,
// which reads the whole store.
func BenchmarkDraw(b *testing.B) {
	type drawer interface {
		Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error)
		Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error)
	}
	for _, jobs := range []int{100, 1000, 5000} {
		src := storesrc.NewLevel(chains(jobs), health.Defaults(), time.Hour, func() time.Time { return boardNow })
		src.Level(ctx)
		for _, with := range []struct {
			name string
			drawer
		}{{"index", src.Source}, {"reference", storesrc.Reference{Source: src.Source}}} {
			b.Run(fmt.Sprintf("journey/%d/%s", jobs, with.name), func(b *testing.B) {
				root := storesrc.DatasetID(tableRef("t00000.10"))
				for b.Loop() {
					if j, err := with.Journey(ctx, view.Everything(), root, journey.Upstream, 20); err != nil || len(j.Hops) != 21 {
						b.Fatal(len(j.Hops), err)
					}
				}
			})
			b.Run(fmt.Sprintf("list/%d/%s", jobs, with.name), func(b *testing.B) {
				for b.Loop() {
					if s, err := with.Summaries(ctx, view.Everything()); err != nil || len(s.Journeys) != jobs/10 {
						b.Fatal(len(s.Journeys), err)
					}
				}
			})
		}
	}
}

// busy is held with a run of one job more each time it is asked what changed.
type busy struct {
	held
	n     int
	noted []store.HopRef
}

func (s *busy) Changed(_ context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	noted := s.noted
	s.noted = nil
	return noted, "read", since == "", nil
}

// run records a run of the i-th job, which ended a while ago.
func (s *busy) run(i int) {
	s.n++
	j := s.graph.Jobs[i].Ref
	start := boardNow.Add(-time.Hour + time.Duration(s.n)*time.Microsecond)
	end := start.Add(time.Minute)
	last := store.JobRun{Run: store.Run{ID: fmt.Sprintf("more-%d", s.n), Job: j, Start: &start, End: &end, Outcome: store.Completed}, Scheduled: &start}
	s.runs[j] = append([]store.JobRun{last}, s.runs[j][:41]...)
	s.noted = append(s.noted, store.HopRef{Kind: store.JobHop, Ref: j})
}

// BenchmarkOpenJourneys times what 300 open journeys cost, one after the other:
// 3 people at each of 100 journeys of 21 hops. An event is a run of one job,
// read and applied, and a refresh draws every journey at another instant.
func BenchmarkOpenJourneys(b *testing.B) {
	for _, jobs := range []int{1000, 5000} {
		st := &busy{held: chains(jobs)}
		at := boardNow
		src := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return at })
		src.Level(ctx)
		var pages []*page
		for i := range 300 {
			p := &page{s: src.Source, v: view.Everything(), root: storesrc.DatasetID(tableRef(fmt.Sprintf("t%05d.10", i%100))), dir: journey.Upstream, depth: 20}
			p.open()
			defer p.stop()
			pages = append(pages, p)
		}
		all := func(b *testing.B) (sent int) {
			for _, p := range pages {
				select {
				case <-p.told:
				default:
					continue
				}
				j, ok, err := p.next(ctx, p.v)
				if err != nil || ok && len(j.Hops) != 21 {
					b.Fatal(len(j.Hops), err)
				}
				if ok {
					sent++
				}
			}
			return sent
		}
		for _, p := range pages {
			if _, _, err := p.next(ctx, p.v); err != nil {
				b.Fatal(err)
			}
		}
		all(b)
		b.Run(fmt.Sprintf("event/%d", jobs), func(b *testing.B) {
			for i := 0; b.Loop(); i++ {
				st.run(i * 7 % 1000)
				src.Level(ctx)
				if n := all(b); n != 3 {
					b.Fatalf("%d sent, want 3", n)
				}
			}
		})
		b.Run(fmt.Sprintf("refresh/%d", jobs), func(b *testing.B) {
			for b.Loop() {
				at = at.Add(time.Millisecond)
				src.Level(ctx)
				src.Refresh()
				if n := all(b); n != 300 {
					b.Fatalf("%d sent, want 300", n)
				}
			}
		})
	}
}
