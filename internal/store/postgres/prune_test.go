// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// counted is how many rows there are of each kind that Prune deletes.
func counted(t *testing.T, s *Store) (p store.Pruned) {
	t.Helper()
	if err := s.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM events) + (SELECT count(*) FROM raw_events), (SELECT count(*) FROM runs), (SELECT count(*) FROM edges),
  (SELECT count(*) FROM jobs), (SELECT count(*) FROM datasets)`).Scan(&p.OldEvents, &p.Runs, &p.Edges, &p.Jobs, &p.Datasets); err != nil {
		t.Fatal(err)
	}
	return p
}

// backlog records, with raw events in the table before, for each of some jobs, runs a second apart from
// at on, with a table each. The names sort as the numbers do.
func backlog(t *testing.T, s *Store, jobs, runs int, at time.Time) {
	t.Helper()
	for _, sql := range []string{
		`INSERT INTO datasets SELECT 'ns', 'd' || lpad(j::text, 6, '0'), 'team-sales', false, $3, $3 FROM generate_series(1, $1) j WHERE $2 > 0`,
		`INSERT INTO jobs SELECT 'ns', 'j' || lpad(j::text, 6, '0'), 'team-sales', 'batch', '', $3, $3 FROM generate_series(1, $1) j WHERE $2 > 0`,
		`INSERT INTO edges SELECT 'ns', 'j' || lpad(j::text, 6, '0'), 'ns', 'd' || lpad(j::text, 6, '0'), 'writes', $3, $3 FROM generate_series(1, $1) j WHERE $2 > 0`,
		`INSERT INTO runs (id, job_namespace, job_name, started_at, ended_at, outcome)
SELECT gen_random_uuid(), 'ns', 'j' || lpad(j::text, 6, '0'), $3::timestamptz + i * interval '1 second', $3::timestamptz + i * interval '1 second', 'complete' FROM generate_series(1, $1) j, generate_series(1, $2) i`,
		`INSERT INTO events SELECT j || ' ' || i, $3, $3, 's', 'team-sales', '{}' FROM generate_series(1, $1) j, generate_series(1, $2) i`,
	} {
		exec(t, s.pool, sql, jobs, runs, at)
	}
}

// Each kind is larger than a transaction may delete, and so are the runs that
// each job has beside those it keeps until it goes.
func TestABacklogLargerThanATransactionIsPruned(t *testing.T) {
	s := roomy(t, "")
	s.limits.pruneJobs, s.limits.pruneRows = 3, 7
	at := storetest.At(1, 0, 0, 0)
	backlog(t, s, 10, store.KeptRuns+20, at)
	mustRecord(t, s, reading("new", "new", at.Add(48*time.Hour), started(1), hop("new")))
	had := counted(t, s)
	p, err := s.Prune(context.Background(), at.Add(storetest.Keep.Hops+time.Hour), storetest.Keep)
	if err != nil {
		t.Fatal(err)
	}
	if want := (store.Pruned{EventDays: 1, OldEvents: 10 * (store.KeptRuns + 20), Runs: 200, Edges: 10, Jobs: 10, Datasets: 10}); p != want {
		t.Errorf("pruned %+v, want %+v", p, want)
	}
	if left, want := counted(t, s), (store.Pruned{Runs: 1, Edges: 1, Jobs: 1, Datasets: 1}); left != want {
		t.Errorf("left %+v of %+v, want %+v", left, had, want)
	}
}

// One run in the middle cannot be locked, so its transaction ends without it.
// Those before it stay done, and so does what follows for the other kinds.
func TestATransactionThatFailsUndoesNoOther(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	s.limits.pruneJobs, s.limits.pruneRows, s.limits.pruneFor = 2, 50, 300*time.Millisecond
	at := storetest.At(1, 0, 0, 0)
	const runs = store.KeptRuns + 5
	backlog(t, s, 10, runs, at)
	release := hold(t, s, "SELECT FROM runs WHERE job_name = 'j000006' FOR UPDATE")
	later := at.Add(storetest.Keep.Hops + time.Hour)
	p, err := s.Prune(ctx, later, storetest.Keep)
	if err == nil {
		t.Error("nothing says that some runs could not be deleted")
	}
	// The sixth job cannot go either, for the same rows.
	if want := (store.Pruned{OldEvents: 10 * runs, Runs: 20, Edges: 10, Jobs: 4, Datasets: 10}); p != want {
		t.Errorf("pruned %+v, want %+v", p, want)
	}
	if left := counted(t, s); left.Runs != 6*runs {
		t.Errorf("%d runs left, want %d", left.Runs, 6*runs)
	}
	release()
	if _, err := s.Prune(ctx, later, storetest.Keep); err != nil {
		t.Fatal(err)
	}
	if left := counted(t, s); left != (store.Pruned{}) {
		t.Errorf("left %+v after another pass", left)
	}
}

// While one process prunes, another is told so and deletes nothing, and
// events are recorded.
func TestOneProcessPrunesAtATime(t *testing.T) {
	ctx, url := context.Background(), newDB(t)
	s, other := open(t, url), open(t, url)
	defer s.Close()
	defer other.Close()
	at := storetest.At(1, 0, 0, 0)
	backlog(t, s, 10, 5, at)
	later := at.Add(storetest.Keep.Hops + time.Hour)
	release := hold(t, s, "SELECT FROM runs WHERE job_name = 'j000001' FOR UPDATE")
	pruned := make(chan error, 1)
	go func() { _, err := s.Prune(ctx, later, storetest.Keep); pruned <- err }()
	waiting(t, s, 1)
	if p, err := other.Prune(ctx, later, storetest.Keep); !errors.Is(err, store.ErrPruning) || p != (store.Pruned{}) {
		t.Errorf("beside another: %+v, %v", p, err)
	}
	mustRecord(t, other, reading("new", "new", later, started(1), hop("new")))
	release()
	if err := <-pruned; err != nil {
		t.Fatal(err)
	}
	if left, want := counted(t, s), (store.Pruned{OldEvents: 1, Runs: 1, Edges: 1, Jobs: 1, Datasets: 1}); left != want {
		t.Errorf("left %+v, want %+v", left, want)
	}
	if p, err := other.Prune(ctx, later, storetest.Keep); err != nil || p != (store.Pruned{}) {
		t.Errorf("after the other: %+v, %v", p, err)
	}
}

// Two processes prune again and again while events name what they prune.
// Every event is recorded, and what the last ones name is there at the end.
func TestPruningBesideEventsLosesNone(t *testing.T) {
	ctx, url := context.Background(), newDB(t)
	at := storetest.At(1, 0, 0, 0)
	later := at.Add(storetest.Keep.Hops + time.Hour)
	const jobs, rounds = 40, 8
	var stores []*Store
	for range 2 {
		s := open(t, url+"&pool_max_conns=6")
		s.limits.pruneJobs, s.limits.pruneRows = 7, 40
		stores = append(stores, s)
	}
	var total store.Pruned
	var mu sync.Mutex
	for round := range rounds {
		backlog(t, stores[0], jobs, store.KeptRuns+4, at)
		var wg sync.WaitGroup
		for w, s := range stores {
			wg.Go(func() {
				p, err := s.Prune(ctx, later, storetest.Keep)
				if err != nil && !errors.Is(err, store.ErrPruning) {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				total.Runs += p.Runs
			})
			wg.Go(func() {
				var group []store.Record
				for j := range jobs {
					name := fmt.Sprintf("%06d", 1+(j*7+w)%jobs)
					r := reading(fmt.Sprint(round, w, " ", j), "j"+name, later, started(round*100+j), hop("d"+name))
					r.Edges[0].Access = store.Writes
					group = append(group, r)
				}
				for i, o := range s.RecordAll(ctx, group) {
					if o.Err != nil || !o.Stored {
						t.Errorf("event %s: %v, %v", group[i].Key, o.Stored, o.Err)
					}
				}
			})
		}
		wg.Wait()
		if _, err := stores[0].Prune(ctx, later, storetest.Keep); err != nil {
			t.Fatal(err)
		}
		if left := counted(t, stores[0]); left.Edges != jobs || left.Jobs != jobs || left.Datasets != jobs || left.OldEvents != int64(2*jobs*(round+1)) {
			t.Fatalf("round %d: left %+v", round, left)
		}
		exec(t, stores[0].pool, "DELETE FROM jobs")
		exec(t, stores[0].pool, "DELETE FROM datasets")
	}
	if total.Runs == 0 {
		t.Error("no run was pruned beside events")
	}
	for _, s := range stores {
		s.Close()
	}
	if n := deadlocks(t, url); n != 0 {
		t.Errorf("Postgres ended %d deadlocks, want none", n)
	}
}

// A pass reads the runs that each job keeps and those it deletes, and not all
// the others. The planner may look at a few more.
func TestAPassReadsTheRunsItDeletes(t *testing.T) {
	s := open(t, newDB(t)+"&pool_max_conns=1")
	defer s.Close()
	at := storetest.At(1, 0, 0, 0)
	backlog(t, s, 5, 1000, at)
	exec(t, s.pool, "ANALYZE runs")
	const kept = 5 * store.KeptRuns
	var p store.Pruned
	pass := func() (err error) {
		p, err = s.Prune(context.Background(), at.Add(storetest.Keep.Runs), storetest.Keep)
		return err
	}
	if n := runsRead(t, s, pass); n > kept+50 || p.Runs != 0 {
		t.Errorf("%d runs read of 5000 to delete %d, want about %d", n, p.Runs, kept)
	}
	exec(t, s.pool, "UPDATE runs SET started_at = $1, ended_at = $1 WHERE job_name = 'j000003' AND ended_at <= $2", at.Add(-time.Hour), at.Add(10*time.Second))
	// The jobs are looked at again until there is nothing to delete.
	if n := runsRead(t, s, pass); n > 2*kept+150 || p.Runs != 10 {
		t.Errorf("%d runs read of 5000 to delete %d, want about %d", n, p.Runs, 2*kept)
	}
}

// With transactions of a few rows, the same goes and the same stays.
func TestPruneInSmallSteps(t *testing.T) {
	storetest.RunPrune(t, func(t *testing.T) store.Store {
		s := open(t, newDB(t))
		s.limits.pruneJobs, s.limits.pruneRows = 2, 3
		return s
	})
}
