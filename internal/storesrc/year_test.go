// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package storesrc_test

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

func TestAScheduleOfAHiddenJobIsWithheldFromPostgres(t *testing.T) {
	checkSchedules(t, func(t *testing.T) store.Store {
		st, err := postgres.Open(ctx, pgtest.NewDB(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(st.Close)
		if err := st.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return st
	})
}

// chain is how many jobs feed each other in a row; a journey from the
// end of a chain at this depth reaches every one of them.
const chain = 10

// yearEnd is the last day the year of runs reaches.
var yearEnd = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

func runUUID(kind, job, day int) string {
	return fmt.Sprintf("%08x-0000-7000-%04x-%012x", job, 0x8000+kind, day)
}

func set(job int) lineage.Ref {
	return lineage.Ref{Namespace: "s3://lake", Name: fmt.Sprintf("c%03d.t%02d", job/chain, job%chain)}
}

// yearOfJob is one Airflow task a day for days days, each starting a Spark
// application of the same name, which reads the table before it in its
// chain and writes the next.
func yearOfJob(job, days int) []store.Record {
	team := "team-" + strconv.Itoa(job%7)
	ref := lineage.Ref{Namespace: "airflow", Name: fmt.Sprintf("dag%03d.task", job)}
	in, out := set(job), set(job+1)
	if job%chain == chain-1 {
		out = lineage.Ref{Namespace: "s3://lake", Name: fmt.Sprintf("c%03d.t%02d", job/chain, chain)}
	}
	sets := []store.Dataset{{Ref: in, Team: team}, {Ref: out, Team: team}}
	edges := []store.EdgeClaim{{Dataset: in, Access: store.Reads}, {Dataset: out, Access: store.Writes}}
	var rs []store.Record
	for day := range days {
		nominal := yearEnd.AddDate(0, 0, day-days+1).Add(2 * time.Hour)
		dag, app := runUUID(0, job, day), runUUID(1, job, day)
		rows := int64(1000 + day)
		at := func(n int, t time.Time, run *store.RunUpdate, withSets bool) store.Record {
			r := store.Record{Key: fmt.Sprintf("%d-%d-%d", job, day, n), ReceivedAt: t.Add(time.Second), Time: t,
				Sender: "https://issuer.internal system:serviceaccount:" + team + ":sender", Team: team, Raw: []byte(`{}`),
				Job: &store.JobClaim{Ref: ref, Kind: store.Batch, Integration: "AIRFLOW"}, Run: run}
			if withSets {
				r.Job.Integration = "SPARK"
				r.Datasets, r.Edges = sets, edges
			}
			return r
		}
		rs = append(rs,
			at(0, nominal.Add(30*time.Second), &store.RunUpdate{ID: dag, Type: lineage.Start, NominalStart: &nominal}, false),
			at(1, nominal.Add(time.Minute), &store.RunUpdate{ID: app, Type: lineage.Start, Parent: dag, ParentJob: ref}, true),
			at(2, nominal.Add(18*time.Minute), &store.RunUpdate{ID: app, Type: lineage.Complete, Parent: dag, ParentJob: ref, Rows: &rows}, true),
			at(3, nominal.Add(20*time.Minute), &store.RunUpdate{ID: dag, Type: lineage.Complete, NominalStart: &nominal}, false),
		)
	}
	return rs
}

// BenchmarkJourneyYear loads the graph from a Postgres store holding the
// most a store keeps, a year of daily runs, for a growing number of jobs,
// and for comparison a week of runs, then draws a journey from it.
// Run it with make test-postgres's database:
//
//	go test -tags postgres -run '^$' -bench JourneyYear ./internal/storesrc
func BenchmarkJourneyYear(b *testing.B) {
	for _, size := range []struct{ jobs, days int }{{20, 7}, {20, 365}, {100, 365}, {400, 365}} {
		jobs := size.jobs
		b.Run(fmt.Sprintf("%djobs/%ddays", jobs, size.days), func(b *testing.B) {
			ctx := context.Background()
			url := pgtest.NewDB(b) + "&synchronous_commit=off"
			st, err := postgres.Open(ctx, url)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(st.Close)
			if err := st.Migrate(ctx); err != nil {
				b.Fatal(err)
			}
			start := time.Now()
			var wg sync.WaitGroup
			errs := make(chan error, jobs)
			work := make(chan int)
			for range 8 {
				wg.Go(func() {
					for j := range work {
						for _, r := range yearOfJob(j, size.days) {
							if _, err := st.Record(ctx, r); err != nil {
								errs <- err
								return
							}
						}
					}
				})
			}
			for j := range jobs {
				work <- j
			}
			close(work)
			wg.Wait()
			close(errs)
			if err := <-errs; err != nil {
				b.Fatal(err)
			}
			now := yearEnd.Add(3 * time.Hour)
			if _, err := st.Prune(ctx, now, storetest.Keep); err != nil {
				b.Fatal(err)
			}
			// A store that has run for a year has its statistics.
			c, err := pgx.Connect(ctx, url)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := c.Exec(ctx, "ANALYZE"); err != nil {
				b.Fatal(err)
			}
			_ = c.Close(ctx)
			b.Logf("%d jobs, %d runs recorded in %s", jobs, jobs*size.days*2, time.Since(start).Round(time.Second))

			src := storesrc.NewLevel(st, health.Defaults(), 15*time.Second, func() time.Time { return now })
			start = time.Now()
			src.Level(ctx)
			loaded := time.Since(start)
			root := storesrc.DatasetID(lineage.Ref{Namespace: "s3://lake", Name: fmt.Sprintf("c000.t%02d", chain)})
			j, err := src.Journey(ctx, view.Everything(), root, journey.Upstream, 2*chain)
			if err != nil {
				b.Fatal(err)
			}
			if len(j.Hops) != 2*chain+1 {
				b.Fatalf("the journey has %d hops, want %d", len(j.Hops), 2*chain+1)
			}
			for _, h := range j.Hops {
				// The chain's first table has no writer, so no cadence.
				if h.State != journey.StateOK && h.Name != "c000.t00" {
					b.Fatalf("%s is %q, want ok: %s", h.Name, h.State, h.Detail.Reason)
				}
			}
			for b.Loop() {
				if _, err := src.Source.Journey(ctx, view.Everything(), root, journey.Upstream, 2*chain); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(loaded.Microseconds())/1000, "ms/load")
		})
	}
}
