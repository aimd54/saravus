// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aimd54/saravus/internal/store"
)

// pruneKey is the advisory lock of the process that prunes: "saravus" in
// ASCII, then a one byte.
const pruneKey int64 = lockKey + 1

// Prune works in short transactions, each of which stays done, for as long as
// there is something to remove. One process does it at a time.
func (s *Store) Prune(ctx context.Context, now time.Time) (p store.Pruned, err error) {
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
	raw, old := now.Add(-store.RawRetention), now.Add(-store.RunRetention)
	var errs []error
	for _, k := range []struct {
		what string
		n    *int64
		do   func(context.Context, *int64) error
	}{
		{"raw events", &p.Events, w.all(eventsGone, raw, w.pruneRows)},
		{"runs", &p.Runs, w.runs(old)},
		{"edges", &p.Edges, w.all(edgesGone, old, w.pruneRows)},
		{"jobs", &p.Jobs, w.all(jobsGone, old, w.pruneJobs)},
		{"datasets", &p.Datasets, w.all(datasetsGone, old, w.pruneRows)},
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
	edgesGone = noting(`DELETE FROM edges WHERE (job_namespace, job_name, dataset_namespace, dataset_name, access) IN (
  SELECT l.* FROM (SELECT * FROM (SELECT * FROM edges WHERE last_seen < $1 LIMIT $2) o
    ORDER BY job_namespace COLLATE "C", job_name COLLATE "C", dataset_namespace COLLATE "C", dataset_name COLLATE "C", access COLLATE "C") o
  CROSS JOIN LATERAL (SELECT job_namespace, job_name, dataset_namespace, dataset_name, access FROM edges e
    WHERE (job_namespace, job_name, dataset_namespace, dataset_name, access) =
      (o.job_namespace, o.job_name, o.dataset_namespace, o.dataset_name, o.access) AND last_seen < $1 FOR UPDATE OFFSET 0) l)
RETURNING job_namespace, job_name, dataset_namespace, dataset_name`,
		`SELECT 'job', job_namespace, job_name, NULL::uuid FROM gone UNION SELECT 'dataset', dataset_namespace, dataset_name, NULL FROM gone`)
	// The runs deleted with a job are those this statement still sees.
	jobsGone = noting(hopsGone("jobs", "job_namespace", "job_name"),
		`SELECT 'job', g.namespace, g.name, r.id FROM gone g LEFT JOIN runs r ON r.job_namespace = g.namespace AND r.job_name = g.name`)
	datasetsGone = noting(hopsGone("datasets", "dataset_namespace", "dataset_name"), `SELECT 'dataset', namespace, name, NULL::uuid FROM gone`)
	// runsGone looks at the runs of the jobs in $3 and $4. No index has the
	// time a run goes by, so it looks for them by the time they are listed
	// by, which is never later.
	runsGone = noting(`DELETE FROM runs WHERE (id, job_namespace, job_name) IN (
  SELECT l.* FROM (SELECT * FROM (
    SELECT r.* FROM unnest($3::text[], $4::text[]) AS j(namespace, name) CROSS JOIN LATERAL (
      SELECT id, job_namespace, job_name FROM runs WHERE job_namespace = j.namespace AND job_name = j.name
        AND coalesce(started_at, ended_at) < $1 AND greatest(started_at, ended_at) < $1 LIMIT $2) r LIMIT $2) o
    ORDER BY id, job_namespace COLLATE "C", job_name COLLATE "C") o
  CROSS JOIN LATERAL (SELECT id, job_namespace, job_name FROM runs
    WHERE (id, job_namespace, job_name) = (o.id, o.job_namespace, o.job_name) AND greatest(started_at, ended_at) < $1 FOR UPDATE OFFSET 0) l)
RETURNING job_namespace, job_name, id`,
		`SELECT 'job', job_namespace, job_name, id FROM gone`)
)

// hopsGone deletes jobs, or datasets, that no edge names in its columns
// namespace and name.
func hopsGone(table, namespace, name string) string {
	return fmt.Sprintf(`DELETE FROM %[1]s WHERE (namespace, name) IN (
  SELECT l.* FROM (SELECT * FROM (SELECT namespace, name FROM %[1]s h WHERE last_seen < $1 AND NOT EXISTS (
      SELECT 1 FROM edges e WHERE e.%[2]s = h.namespace AND e.%[3]s = h.name) LIMIT $2) o
    ORDER BY namespace COLLATE "C", name COLLATE "C") o
  CROSS JOIN LATERAL (SELECT namespace, name FROM %[1]s WHERE (namespace, name) = (o.namespace, o.name) AND last_seen < $1 FOR UPDATE OFFSET 0) l)
RETURNING namespace, name`, table, namespace, name)
}

// pruning is one pass, on the connection that holds its lock.
type pruning struct {
	limits
	c *pgxpool.Conn
}

// all runs a statement until it deletes nothing, and adds up what it deleted.
func (w pruning) all(sql string, before time.Time, most int, args ...any) func(context.Context, *int64) error {
	return func(ctx context.Context, n *int64) error {
		for {
			some, err := w.batch(ctx, sql, append([]any{before, most}, args...)...)
			*n += some
			if err != nil || some == 0 {
				return err
			}
		}
	}
}

// runs goes over the jobs in the order of their key, some at a time.
func (w pruning) runs(before time.Time) func(context.Context, *int64) error {
	return func(ctx context.Context, n *int64) error {
		var namespaces, names []string
		for {
			after, args := "", []any{w.pruneJobs}
			if last := len(names) - 1; last >= 0 {
				after, args = "WHERE (namespace, name) > ($2, $3)", append(args, namespaces[last], names[last])
			}
			namespaces, names = nil, nil
			err := w.within(ctx, func(ctx context.Context, tx pgx.Tx) error {
				rows, err := tx.Query(ctx, "SELECT namespace, name FROM jobs "+after+" ORDER BY namespace, name LIMIT $1", args...)
				if err != nil {
					return err
				}
				var namespace, name string
				_, err = pgx.ForEachRow(rows, []any{&namespace, &name}, func() error {
					namespaces, names = append(namespaces, namespace), append(names, name)
					return nil
				})
				return err
			})
			if err != nil || len(names) == 0 {
				return err
			}
			if err := w.all(runsGone, before, w.pruneRows, namespaces, names)(ctx, n); err != nil {
				return err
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
