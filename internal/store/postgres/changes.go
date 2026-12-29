// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// limits bound the list of changes, and the work of one transaction of Prune.
type limits struct {
	// A part is closed after partAge, or once it holds partRows.
	partAge  time.Duration
	partRows int64
	// Closed parts are dropped after keepFor, or once all hold keepRows.
	keepFor  time.Duration
	keepRows int64
	// A reader with more than unseen rows to read loads everything.
	unseen int64
	// So does one with more than below runs to climb down through: the
	// changed ones and those under them, counted at each level.
	below int64
	// lockWait is how long Rotate waits for writers and readers, which
	// wait behind it meanwhile.
	lockWait time.Duration
	// A transaction of Prune looks at the runs of pruneJobs jobs, deletes
	// pruneRows rows of its kind at most, pruneJobs for a job, and takes
	// pruneFor at most.
	pruneJobs, pruneRows int
	pruneFor             time.Duration
}

var defaultLimits = limits{
	partAge: 5 * time.Minute, partRows: 500_000, keepFor: time.Hour, keepRows: 5_000_000, unseen: 1_000_000, below: 200_000, lockWait: time.Second,
	pruneJobs: 200, pruneRows: 5000, pruneFor: 30 * time.Second,
}

// note writes which jobs, by which runs, and which datasets the events
// changed, each once.
func note(b *pgx.Batch, events []store.Record) {
	type change struct {
		hop store.HopRef
		run string
	}
	seen := map[change]bool{}
	var kinds, namespaces, names []string
	var runs []*string
	add := func(kind store.HopKind, ref lineage.Ref, run *store.RunUpdate) {
		c := change{hop: store.HopRef{Kind: kind, Ref: ref}}
		var id *string
		if run != nil {
			c.run, id = run.ID, &run.ID
		}
		if !seen[c] {
			seen[c] = true
			kinds, namespaces, names, runs = append(kinds, string(kind)), append(namespaces, ref.Namespace), append(names, ref.Name), append(runs, id)
		}
	}
	for _, r := range events {
		if r.Job != nil {
			add(store.JobHop, r.Job.Ref, r.Run)
		}
		for _, d := range r.Datasets {
			add(store.DatasetHop, d.Ref, nil)
		}
	}
	b.Queue(`INSERT INTO changes (part, kind, namespace, name, run)
SELECT p.part, n.kind, n.namespace, n.name, n.run
FROM change_parts p, unnest($1::text[], $2::text[], $3::text[], $4::uuid[]) AS n(kind, namespace, name, run)
WHERE p.closed_by IS NULL`, kinds, namespaces, names, runs).Exec(func(tag pgconn.CommandTag) error {
		if tag.RowsAffected() != int64(len(kinds)) {
			return fmt.Errorf("%d of %d changes noted: change_parts has no open part", tag.RowsAffected(), len(kinds))
		}
		return nil
	})
}

// changesSQL reads what a snapshot, $1, did not see: the transactions that
// began after it, and those under way when it was taken. A transaction ID
// the database has not reached comes from the one a dump was made of.
// Below a changed run, it climbs down $2 levels, and each row says whether
// more than $3 runs were met. OFFSET 0 and byIndex keep the planner to one
// look in an index for each transaction and each run, whatever it guesses of
// their number. A parent named without its job is no run.
const changesSQL = `WITH RECURSIVE new AS MATERIALIZED (
  SELECT kind, namespace, name, run::text AS run FROM changes
  WHERE xid >= pg_snapshot_xmax($1::pg_snapshot) AND xid < pg_snapshot_xmax(pg_current_snapshot())
  UNION
  SELECT c.kind, c.namespace, c.name, c.run::text FROM pg_snapshot_xip($1::pg_snapshot) AS open(xid)
  CROSS JOIN LATERAL (SELECT kind, namespace, name, run FROM changes WHERE xid = open.xid OFFSET 0) c
), below AS (
  SELECT run AS id, 0 AS depth, namespace, name FROM new WHERE run IS NOT NULL
  UNION
  SELECT r.id, b.depth + 1, r.job_namespace, r.job_name FROM below b CROSS JOIN LATERAL (
    SELECT id::text AS id, job_namespace, job_name FROM runs
    WHERE ARRAY[parent, parent_namespace, parent_name] = ARRAY[b.id, b.namespace, b.name] AND parent <> '' AND parent_name <> '' OFFSET 0) r
  WHERE b.depth < $2
), read AS MATERIALIZED (SELECT namespace, name FROM below LIMIT $3 + 1)
SELECT kind, namespace, name, false FROM new UNION SELECT 'job', namespace, name, (SELECT count(*) FROM read) > $3 FROM read`

// behindSQL reports whether the list cannot follow a snapshot, $1: it is
// ahead of the database, it was taken before the newest dropped part was
// closed, or more than $2 rows came after it.
const behindSQL = `SELECT pg_snapshot_xmax($1::pg_snapshot) > pg_snapshot_xmax(pg_current_snapshot())
  OR EXISTS (SELECT 1 FROM change_parts WHERE dropped
    AND closed_by < pg_snapshot_xmax(pg_current_snapshot()) AND NOT pg_visible_in_snapshot(closed_by, $1::pg_snapshot))
  OR (SELECT count(*) FROM (SELECT 1 FROM changes WHERE xid >= pg_snapshot_xmax($1::pg_snapshot)
    AND xid < pg_snapshot_xmax(pg_current_snapshot()) LIMIT $2 + 1) n) > $2`

// placeSQL reads which history of which database this is, and its snapshot.
// A restore from a backup, or a failover, starts a new timeline; a copy is
// a new database, and a restore from a dump makes a new table.
const placeSQL = `SELECT format('%s:%s:%s:%s', (SELECT system_identifier FROM pg_control_system()),
  left(pg_walfile_name(pg_current_wal_lsn()), 8), (SELECT oid FROM pg_database WHERE datname = current_database()),
  'changes'::regclass::oid), pg_current_snapshot()::text`

// catchUp is how long a read of the list may take: seconds, for hundreds
// of thousands of rows.
const catchUp = 30 * time.Second

func (s *Store) Changed(ctx context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, catchUp)
	defer cancel()
	hops, next, whole, err := s.changed(ctx, since)
	if err != nil {
		return nil, "", false, classify(err)
	}
	return hops, next, whole, nil
}

// changed reads the snapshot and the rows in one transaction, so that the
// next read starts where this one ended.
func (s *Store) changed(ctx context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, "", false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// The lock comes before the snapshot, which the first query takes: a
	// part dropped between the two would be missing with nothing to say so.
	if _, err := tx.Exec(ctx, "LOCK TABLE changes IN ACCESS SHARE MODE"); err != nil {
		return nil, "", false, err
	}
	if err := byIndex(ctx, tx); err != nil {
		return nil, "", false, err
	}
	var database, snapshot string
	if err := tx.QueryRow(ctx, placeSQL).Scan(&database, &snapshot); err != nil {
		return nil, "", false, err
	}
	next := store.Cursor(database + " " + snapshot)
	from, seen, _ := strings.Cut(string(since), " ")
	if from != database {
		return nil, next, true, nil
	}
	var whole bool
	if err := tx.QueryRow(ctx, behindSQL, seen, s.limits.unseen).Scan(&whole); err != nil || whole {
		return nil, next, whole, err
	}
	rows, err := tx.Query(ctx, changesSQL, seen, store.MaxParents, s.limits.below)
	if err != nil {
		return nil, "", false, err
	}
	hops, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.HopRef, error) {
		var h store.HopRef
		var kind string
		var many bool
		err := r.Scan(&kind, &h.Namespace, &h.Name, &many)
		whole = whole || many
		h.Kind = store.HopKind(kind)
		return h, err
	})
	if whole {
		hops = nil
	}
	return hops, next, whole, err
}

// rotation is what Rotate has to do.
type rotation struct {
	open  int32
	rows  int64
	close bool
	drop  []int32
}

// due reads what there is to do. An open part without rows stays open.
func (s *Store) due(ctx context.Context, q querier) (rotation, error) {
	var r rotation
	var aged bool
	if err := q.QueryRow(ctx, `SELECT part, opened_at < now() - $1::interval, (SELECT count(*) FROM changes c WHERE c.part = p.part)
FROM change_parts p WHERE closed_by IS NULL`, s.limits.partAge).Scan(&r.open, &aged, &r.rows); err != nil {
		return r, err
	}
	r.close = r.rows > 0 && (aged || r.rows >= s.limits.partRows)
	rows, err := q.Query(ctx, `SELECT part FROM (
  SELECT part, closed_at, sum(row_count) OVER (ORDER BY part DESC) + $2 AS kept FROM change_parts WHERE closed_by IS NOT NULL AND NOT dropped
) p WHERE closed_at < now() - $1::interval OR kept > $3 ORDER BY part`, s.limits.keepFor, r.rows, s.limits.keepRows)
	if err != nil {
		return r, err
	}
	r.drop, err = pgx.CollectRows(rows, pgx.RowTo[int32])
	return r, err
}

// Rotate opens a new part of the list of changes when the open one is old
// or full, and drops the parts past retention. Any process may run it.
func (s *Store) Rotate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Read outside the transaction, whose first lock is then the one it
	// needs: two processes that both read and then lock block each other.
	if r, err := s.due(ctx, s.pool); err != nil || !r.close && len(r.drop) == 0 {
		return classify(err)
	}
	return classify(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// With this lock no writer is under way: each has committed to the
		// open part, or will write to the next.
		if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", s.limits.lockWait.Milliseconds())); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "LOCK TABLE changes IN ACCESS EXCLUSIVE MODE"); err != nil {
			return err
		}
		// Another process may have rotated meanwhile.
		r, err := s.due(ctx, tx)
		if err != nil {
			return err
		}
		if r.close {
			next := r.open + 1
			for _, sql := range []string{
				fmt.Sprintf("CREATE TABLE changes_%d PARTITION OF changes FOR VALUES IN (%d)", next, next),
				fmt.Sprintf("UPDATE change_parts SET closed_at = now(), closed_by = pg_current_xact_id(), row_count = %d WHERE part = %d", r.rows, r.open),
				fmt.Sprintf("INSERT INTO change_parts (part) VALUES (%d)", next),
			} {
				if _, err := tx.Exec(ctx, sql); err != nil {
					return err
				}
			}
		}
		if len(r.drop) == 0 {
			return nil
		}
		for _, part := range r.drop {
			if _, err := tx.Exec(ctx, fmt.Sprintf("DROP TABLE changes_%d", part)); err != nil {
				return err
			}
		}
		newest := r.drop[len(r.drop)-1]
		if _, err := tx.Exec(ctx, "DELETE FROM change_parts WHERE part < $1", newest); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE change_parts SET dropped = true WHERE part = $1", newest)
		return err
	}))
}
