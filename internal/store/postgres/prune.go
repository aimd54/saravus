// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// pruneKey is the advisory lock of the process that prunes: "saravus" in
// ASCII, then a one byte.
const pruneKey int64 = lockKey + 1

// Prune works in short transactions, each of which stays done, for as long as
// there is something to remove. One process does it at a time.
func (s *Store) Prune(ctx context.Context, now time.Time, keep store.Retention) (p store.Pruned, err error) {
	c, err := s.pool.Acquire(ctx)
	if err != nil {
		return p, classify(err)
	}
	defer c.Release()
	var held bool
	if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", pruneKey).Scan(&held); err != nil {
		return p, classify(err)
	}
	if !held {
		return p, store.ErrPruning
	}
	defer func() {
		// A closed session holds no lock.
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		if _, err := c.Exec(bg, "SELECT pg_advisory_unlock($1)", pruneKey); err != nil {
			_ = c.Conn().Close(bg)
		}
	}()
	w := pruning{limits: s.limits, c: c}
	hops := now.Add(-keep.Hops)
	from, none := keep.EventsFrom(now)
	var errs []error
	for _, k := range []struct {
		what string
		n    *int64
		do   func(context.Context, *int64) error
	}{
		{"raw events", &p.EventDays, w.dropParts(from, none)},
		{"parts for the days ahead", new(int64), func(ctx context.Context, _ *int64) error {
			if none {
				return nil
			}
			return addPartsAhead(ctx, c, now)
		}},
		{"raw events of the table before", &p.OldEvents, w.eventsBefore(from, none)},
		{"runs", &p.Runs, w.runs(now.Add(-keep.Runs))},
		{"edges", &p.Edges, w.all(edgesGone, hops, w.pruneRows)},
		{"jobs", &p.Jobs, w.all(jobsGone, hops, w.pruneJobs)},
		{"datasets", &p.Datasets, w.all(datasetsGone, hops, w.pruneRows)},
	} {
		if err := k.do(ctx, k.n); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.what, classify(err)))
		}
		if c.Conn().IsClosed() {
			break
		}
	}
	return p, errors.Join(errs...)
}

// noting is a statement that deletes rows, notes hops read from them, and
// returns how many it deleted.
func noting(deletion, hops string) string {
	return `WITH gone AS (` + deletion + `), noted AS (
  INSERT INTO changes (part, kind, namespace, name, run)
  SELECT p.part, n.* FROM (` + hops + `) n, change_parts p WHERE p.closed_by IS NULL
) SELECT count(*) FROM gone`
}

// Each statement deletes at most $2 rows last seen before $1, locking them in
// the order that write does. A row is judged again once it is locked, since an
// event may have seen it meanwhile.
var (
	eventsGone = `WITH gone AS (DELETE FROM events WHERE key IN (
  SELECT l.key FROM (SELECT key FROM (SELECT key FROM events WHERE received_at < $1 ORDER BY received_at LIMIT $2) o ORDER BY key COLLATE "C") o
  CROSS JOIN LATERAL (SELECT key FROM events WHERE key = o.key FOR UPDATE OFFSET 0) l)
RETURNING 1) SELECT count(*) FROM gone`
	// openStream says whether a job is a stream whose newest run has no end.
	openStream = func(namespace, name string) string {
		return fmt.Sprintf(`EXISTS (SELECT 1 FROM jobs s CROSS JOIN LATERAL (
        SELECT ended_at FROM runs WHERE job_namespace = s.namespace AND job_name = s.name
        ORDER BY coalesce(started_at, ended_at) DESC NULLS LAST, id DESC LIMIT 1) newest
      WHERE s.namespace = %s AND s.name = %s AND s.kind = 'stream' AND newest.ended_at IS NULL)`, namespace, name)
	}
	edgesGone = noting(`DELETE FROM edges WHERE (job_namespace, job_name, dataset_namespace, dataset_name, access) IN (
  SELECT l.* FROM (SELECT * FROM (SELECT * FROM edges h WHERE last_seen < $1 AND NOT `+openStream("h.job_namespace", "h.job_name")+` LIMIT $2) o
    ORDER BY job_namespace COLLATE "C", job_name COLLATE "C", dataset_namespace COLLATE "C", dataset_name COLLATE "C", access COLLATE "C") o
  CROSS JOIN LATERAL (SELECT job_namespace, job_name, dataset_namespace, dataset_name, access FROM edges e
    WHERE (job_namespace, job_name, dataset_namespace, dataset_name, access) =
      (o.job_namespace, o.job_name, o.dataset_namespace, o.dataset_name, o.access) AND last_seen < $1 FOR UPDATE OFFSET 0) l)
RETURNING job_namespace, job_name, dataset_namespace, dataset_name`,
		`SELECT 'job', job_namespace, job_name, NULL::uuid FROM gone UNION SELECT 'dataset', dataset_namespace, dataset_name, NULL FROM gone`)
	// The runs deleted with a job are those this statement still sees.
	jobsGone = noting(hopsGone("jobs", "job_namespace", "job_name", " AND NOT "+openStream("h.namespace", "h.name")),
		`SELECT 'job', g.namespace, g.name, r.id FROM gone g LEFT JOIN runs r ON r.job_namespace = g.namespace AND r.job_name = g.name`)
	datasetsGone = noting(hopsGone("datasets", "dataset_namespace", "dataset_name", ""), `SELECT 'dataset', namespace, name, NULL::uuid FROM gone`)
	// runsGone looks at the runs of the jobs in $3 and $4 that are older than
	// the newest $5 of their job. No index has the time a run goes by, so it
	// looks for them by the time they are listed by, which is never later. A
	// deleted run has none below it, so its job alone is noted. It returns how
	// many of the deleted runs had a parent of each job.
	runsGone = `WITH gone AS (DELETE FROM runs WHERE (id, job_namespace, job_name) IN (
  SELECT l.* FROM (SELECT * FROM (
    SELECT r.* FROM unnest($3::text[], $4::text[]) AS j(namespace, name) CROSS JOIN LATERAL (
      SELECT coalesce(started_at, ended_at) AS at, id FROM runs WHERE job_namespace = j.namespace AND job_name = j.name
      ORDER BY coalesce(started_at, ended_at) DESC NULLS LAST, id DESC OFFSET $5 - 1 LIMIT 1) kept CROSS JOIN LATERAL (
      SELECT id, job_namespace, job_name FROM runs a WHERE job_namespace = j.namespace AND job_name = j.name
        AND coalesce(started_at, ended_at) <= kept.at AND (coalesce(started_at, ended_at), id) < (kept.at, kept.id)
        AND coalesce(started_at, ended_at) < $1 AND greatest(started_at, ended_at) < $1
        AND NOT EXISTS (SELECT 1 FROM runs b
          WHERE ARRAY[b.parent, b.parent_namespace, b.parent_name] = ARRAY[a.id::text, a.job_namespace, a.job_name] AND b.parent <> '' AND b.parent_name <> ''
            AND (b.id, b.job_namespace, b.job_name) <> (a.id, a.job_namespace, a.job_name))
      LIMIT $2) r LIMIT $2) o
    ORDER BY id, job_namespace COLLATE "C", job_name COLLATE "C") o
  CROSS JOIN LATERAL (SELECT id, job_namespace, job_name FROM runs
    WHERE (id, job_namespace, job_name) = (o.id, o.job_namespace, o.job_name) AND greatest(started_at, ended_at) < $1 FOR UPDATE OFFSET 0) l)
RETURNING job_namespace, job_name, parent_namespace, parent_name), noted AS (
  INSERT INTO changes (part, kind, namespace, name)
  SELECT p.part, 'job', n.* FROM (SELECT DISTINCT job_namespace, job_name FROM gone) n, change_parts p WHERE p.closed_by IS NULL
) SELECT parent_namespace, parent_name, count(*) FROM gone GROUP BY parent_namespace, parent_name`
)

// hopsGone deletes jobs, or datasets, that no edge names in its columns
// namespace and name, and for which more holds.
func hopsGone(table, namespace, name, more string) string {
	return fmt.Sprintf(`DELETE FROM %[1]s WHERE (namespace, name) IN (
  SELECT l.* FROM (SELECT * FROM (SELECT namespace, name FROM %[1]s h WHERE last_seen < $1 AND NOT EXISTS (
      SELECT 1 FROM edges e WHERE e.%[2]s = h.namespace AND e.%[3]s = h.name)%[4]s LIMIT $2) o
    ORDER BY namespace COLLATE "C", name COLLATE "C") o
  CROSS JOIN LATERAL (SELECT namespace, name FROM %[1]s WHERE (namespace, name) = (o.namespace, o.name) AND last_seen < $1 FOR UPDATE OFFSET 0) l)
RETURNING namespace, name`, table, namespace, name, more)
}

// pruning is one pass, on the connection that holds its lock.
type pruning struct {
	limits
	c *pgxpool.Conn
}

// all runs a statement until it deletes nothing, and adds up what it deleted.
func (w pruning) all(sql string, before time.Time, most int) func(context.Context, *int64) error {
	return func(ctx context.Context, n *int64) error {
		for {
			some, err := w.batch(ctx, sql, before, most)
			*n += some
			if err != nil || some == 0 {
				return err
			}
		}
	}
}

// runs goes over the jobs in the order of their key, some at a time, and then
// over those with a run that lost one below it.
func (w pruning) runs(before time.Time) func(context.Context, *int64) error {
	return func(ctx context.Context, n *int64) error {
		above := map[lineage.Ref]bool{}
		var jobs []lineage.Ref
		for {
			var err error
			if jobs, err = w.jobsAfter(ctx, jobs); err != nil {
				return err
			}
			if len(jobs) == 0 {
				break
			}
			if err := w.runsOf(ctx, jobs, before, n, above); err != nil {
				return err
			}
		}
		for len(above) > 0 {
			jobs = slices.Collect(maps.Keys(above))
			above = map[lineage.Ref]bool{}
			for some := range slices.Chunk(jobs, w.pruneJobs) {
				if err := w.runsOf(ctx, some, before, n, above); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

// jobsAfter reads the jobs that follow the last of those read before.
func (w pruning) jobsAfter(ctx context.Context, read []lineage.Ref) (jobs []lineage.Ref, err error) {
	after, args := "", []any{w.pruneJobs}
	if last := len(read) - 1; last >= 0 {
		after, args = "WHERE (namespace, name) > ($2, $3)", append(args, read[last].Namespace, read[last].Name)
	}
	err = w.within(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT namespace, name FROM jobs "+after+" ORDER BY namespace, name LIMIT $1", args...)
		if err != nil {
			return err
		}
		jobs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ref lineage.Ref, err error) {
			return ref, r.Scan(&ref.Namespace, &ref.Name)
		})
		return err
	})
	return jobs, err
}

// runsOf deletes runs of jobs, and puts in above the jobs of their parents,
// which nothing may keep any more.
func (w pruning) runsOf(ctx context.Context, jobs []lineage.Ref, before time.Time, n *int64, above map[lineage.Ref]bool) error {
	var namespaces, names []string
	for _, j := range jobs {
		namespaces, names = append(namespaces, j.Namespace), append(names, j.Name)
	}
	for {
		var gone int64
		var parents []lineage.Ref
		err := w.within(ctx, func(ctx context.Context, tx pgx.Tx) error {
			gone, parents = 0, nil
			rows, err := tx.Query(ctx, runsGone, before, w.pruneRows, namespaces, names, store.KeptRuns)
			if err != nil {
				return err
			}
			var parent lineage.Ref
			var some int64
			_, err = pgx.ForEachRow(rows, []any{&parent.Namespace, &parent.Name, &some}, func() error {
				gone, parents = gone+some, append(parents, parent)
				return nil
			})
			return err
		})
		if err != nil || gone == 0 {
			return err
		}
		*n += gone
		for _, p := range parents {
			if p.Name != "" {
				above[p] = true
			}
		}
	}
}

func (w pruning) batch(ctx context.Context, sql string, args ...any) (n int64, err error) {
	err = w.within(ctx, func(ctx context.Context, tx pgx.Tx) error { return tx.QueryRow(ctx, sql, args...).Scan(&n) })
	if err != nil {
		return 0, err
	}
	return n, nil
}

// within runs f in a transaction, and again in a new one when Postgres ended
// it to undo a deadlock with an event.
func (w pruning) within(ctx context.Context, f func(context.Context, pgx.Tx) error) error {
	for try := 1; ; try++ {
		err := w.once(ctx, f)
		if err == nil || try == tries || !passing(err) {
			return err
		}
	}
}

// once runs f in a transaction whose statements Postgres ends after
// pruneFor. The connection, which holds the lock, outlives that; it is closed
// when Postgres does not answer either.
func (w pruning) once(ctx context.Context, f func(context.Context, pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, w.pruneFor+timeout)
	defer cancel()
	return pgx.BeginFunc(ctx, w.c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%dms", w.pruneFor.Milliseconds())); err != nil {
			return err
		}
		if err := byIndex(ctx, tx); err != nil {
			return err
		}
		return f(ctx, tx)
	})
}
