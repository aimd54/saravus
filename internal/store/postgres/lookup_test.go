// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// runsRead is how many rows of runs f reads.
func runsRead(t *testing.T, s *Store, f func() error) int {
	t.Helper()
	return rowsRead(t, s, "runs", f)
}

// rowsRead is how many rows of a table f reads, whatever plan it reads them by.
// s has one connection, which writes its counts out after each statement.
func rowsRead(t *testing.T, s *Store, table string, f func() error) int {
	t.Helper()
	ctx := context.Background()
	count := func() (n int) {
		t.Helper()
		exec(t, s.pool, "SELECT pg_stat_force_next_flush()")
		if err := s.pool.QueryRow(ctx, "SELECT seq_tup_read + idx_tup_fetch FROM pg_stat_user_tables WHERE relname = $1", table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	if err := f(); err != nil {
		t.Fatal(err)
	}
	return count() - before
}

// shapes are ways to record runs 0 to many, whose lookups cost too much when
// they are not made by the whole key of a run. Each row is a run, its job and
// the run above it.
var shapes = map[string]string{
	"each run below the last": `SELECT i, 'j' || i, i - 1, 'j' || (i - 1) FROM generate_series(0, $1) i`,
	"one ID for them all":     `SELECT 0, 'j' || i, 0, 'j' || (i - 1) FROM generate_series(0, $1) i`,
	"all below one run":       `SELECT i, 'j' || i, 0, 'j0' FROM generate_series(0, $1) i`,
	"of one job":              `SELECT i, 'j0', NULL, '' FROM generate_series(1, $1) i UNION ALL SELECT i + $1, 'j1', i, 'j0' FROM generate_series(1, $1) i`,
}

// recordMany records the runs of a shape, and says that each changed. The
// planner's statistics are taken of them, or of earlier ones they are unlike,
// or never.
func recordMany(t *testing.T, s *Store, shape, statistics string, many int) (before store.Cursor) {
	t.Helper()
	exec(t, s.pool, `CREATE FUNCTION id(n int) RETURNS uuid LANGUAGE sql IMMUTABLE AS $$ SELECT ('01970000-0000-7000-8000-' || lpad(n::text, 12, '0'))::uuid $$`)
	// The table is not analyzed behind the test's back.
	exec(t, s.pool, "ALTER TABLE runs SET (autovacuum_enabled = off)")
	jobs := `INSERT INTO jobs SELECT $1, 'j' || i, 'team-sales', 'batch', '', now(), now() FROM generate_series(0, $2) i`
	if statistics == "of others" {
		exec(t, s.pool, jobs, "old", 5000)
		exec(t, s.pool, "INSERT INTO runs (id, job_namespace, job_name) SELECT gen_random_uuid(), namespace, name FROM jobs")
		exec(t, s.pool, "ANALYZE runs")
	}
	_, before, _, err := s.Changed(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s.pool, jobs, "ns", many)
	exec(t, s.pool, `INSERT INTO runs (id, job_namespace, job_name, started_at, outcome, parent, parent_namespace, parent_name)
SELECT id(r.run), 'ns', r.job, now(), 'fail', CASE WHEN above >= 0 AND (above, above_job) <> (run, job) THEN id(above)::text ELSE '' END,
  'ns', above_job FROM (`+shapes[shape]+`) r(run, job, above, above_job)`, many)
	exec(t, s.pool, "INSERT INTO changes (part, kind, namespace, name, run) SELECT 1, 'job', job_namespace, job_name, id FROM runs WHERE job_namespace = 'ns'")
	if statistics == "of these" {
		exec(t, s.pool, "ANALYZE runs, changes")
	}
	return before
}

// Runs are looked up by their whole key, or by all of their parent's, one row
// for each step up or down. What a sender records must not make the planner
// read every run of one ID, of one job or of one parent at each step.
func TestALookupReadsOneRun(t *testing.T) {
	const many = 600
	ctx := context.Background()
	for shape := range shapes {
		for _, statistics := range []string{"of these", "of others", "never taken"} {
			t.Run(shape+", statistics "+statistics, func(t *testing.T) {
				s := open(t, newDB(t)+"&pool_max_conns=1")
				defer s.Close()
				before := recordMany(t, s, shape, statistics, many)
				var held, ofOne int
				if err := s.pool.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE job_name = 'j1' AND job_namespace = 'ns') FROM runs").Scan(&held, &ofOne); err != nil || held < many || ofOne == 0 {
					t.Fatal(held, ofOne, err)
				}
				hops := 0
				// Each run is read, then at most each of the MaxParents above
				// or below it.
				most := (store.MaxParents + 1) * held
				for _, q := range []struct {
					name string
					most int
					read func() error
				}{
					{"AllJobRuns", most, func() error {
						all, err := s.AllJobRuns(ctx, 42)
						if err == nil && len(all[hop("j1")]) == 0 {
							err = fmt.Errorf("no run of j1")
						}
						return err
					}},
					{"Hops", most, func() error {
						refs := make([]store.HopRef, 0, many+1)
						for i := range many + 1 {
							refs = append(refs, store.HopRef{Kind: store.JobHop, Ref: hop(fmt.Sprintf("j%d", i))})
						}
						h, err := s.Hops(ctx, refs, 42)
						if err == nil && len(h.Runs[hop("j1")]) == 0 {
							err = fmt.Errorf("no run of j1")
						}
						return err
					}},
					{"Hops of nine jobs", (store.MaxParents + 1) * (8 + ofOne), func() error {
						refs := make([]store.HopRef, 0, 9)
						for i := range 9 {
							refs = append(refs, store.HopRef{Kind: store.JobHop, Ref: hop(fmt.Sprintf("j%d", i+1))})
						}
						h, err := s.Hops(ctx, refs, 42)
						if err == nil && len(h.Runs[hop("j1")]) == 0 {
							err = fmt.Errorf("no run of j1")
						}
						return err
					}},
					{"JobRuns", (store.MaxParents + 1) * ofOne, func() error { _, err := s.JobRuns(ctx, hop("j1"), many); return err }},
					{"Changed", most, func() (err error) {
						read, _, whole, err := s.Changed(ctx, before)
						if whole {
							err = fmt.Errorf("the reader is told to read everything")
						}
						hops = len(read)
						return err
					}},
					{"Record", 10, recording(s, event("j0", 1, lineage.Start))},
				} {
					if got := runsRead(t, s, q.read); got > q.most {
						t.Errorf("%s read %d rows of %d runs, want at most %d", q.name, got, held, q.most)
					} else {
						t.Logf("%s read %d rows", q.name, got)
					}
				}
				if hops == 0 {
					t.Error("no change was read")
				}
			})
		}
	}
}

// The team that owns a reason's job is looked up by the job's key, for each
// run that has a reason.
func TestAReasonsTeamIsLookedUpByKey(t *testing.T) {
	const many = 600
	for _, statistics := range []string{"of these", "of others", "never taken"} {
		t.Run(statistics, func(t *testing.T) {
			s := open(t, newDB(t)+"&pool_max_conns=1")
			defer s.Close()
			recordMany(t, s, "all below one run", statistics, many)
			exec(t, s.pool, "UPDATE runs SET error = 'disk full' WHERE job_name = 'j0'")
			refs := make([]store.HopRef, 0, many+1)
			for i := range many + 1 {
				refs = append(refs, store.HopRef{Kind: store.JobHop, Ref: hop(fmt.Sprintf("j%d", i))})
			}
			teams := func(rs []store.JobRun) error {
				if len(rs) != 1 || rs[0].Reason != "disk full" || rs[0].ReasonTeam != "team-sales" {
					return fmt.Errorf("runs of j9: %+v", rs)
				}
				return nil
			}
			// All jobs may be read for each statement, and not for each run.
			var held int
			if err := s.pool.QueryRow(context.Background(), "SELECT count(*) FROM jobs").Scan(&held); err != nil || held <= many {
				t.Fatal(held, err)
			}
			if got := rowsRead(t, s, "jobs", func() error {
				h, err := s.Hops(context.Background(), refs, 42)
				if err != nil {
					return err
				}
				return teams(h.Runs[hop("j9")])
			}); got > 5*held {
				t.Errorf("Hops read %d jobs of %d", got, held)
			}
			if got := rowsRead(t, s, "jobs", func() error {
				rs, err := s.JobRuns(context.Background(), hop("j9"), 42)
				if err != nil {
					return err
				}
				return teams(rs)
			}); got > 1 {
				t.Errorf("JobRuns read %d jobs for one run", got)
			}
		})
	}
}

// A reader who is to read everything stops at the run that says so.
func TestAClimbDownStopsAtItsLimit(t *testing.T) {
	s := open(t, newDB(t)+"&pool_max_conns=1")
	defer s.Close()
	before := recordMany(t, s, "each run below the last", "of these", 600)
	s.limits.below = 50
	var whole bool
	got := runsRead(t, s, func() (err error) { _, _, whole, err = s.Changed(context.Background(), before); return err })
	if !whole || got > 100 {
		t.Errorf("whole %v after %d rows, want it after 51 or so", whole, got)
	}
}

// How a read has its rows looked up ends with it: a statement that uses the
// connection next is planned as any other.
func TestALookupLeavesItsConnectionAsItWas(t *testing.T) {
	ctx := context.Background()
	s := open(t, newDB(t)+"&pool_max_conns=1")
	defer s.Close()
	for name, read := range map[string]func() error{
		"AllJobRuns": func() error { _, err := s.AllJobRuns(ctx, 42); return err },
		"Changed":    func() error { _, _, _, err := s.Changed(ctx, ""); return err },
	} {
		if err := read(); err != nil {
			t.Fatal(name, err)
		}
		var set string
		if err := s.pool.QueryRow(ctx, "SHOW enable_seqscan").Scan(&set); err != nil || set != "on" {
			t.Errorf("after %s, enable_seqscan is %q (%v), want on", name, set, err)
		}
	}
}
