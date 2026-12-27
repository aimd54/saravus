// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/merge"
)

func (s *Store) Record(ctx context.Context, r store.Record) (bool, error) {
	out := s.RecordAll(ctx, []store.Record{r})[0]
	return out.Stored, out.Err
}

// RecordAll saves the events in one transaction. When Postgres refuses it for
// what an event holds, or other transactions get in its way at every try, each
// half is saved on its own, and so on down to that event.
func (s *Store) RecordAll(ctx context.Context, rs []store.Record) []store.Recorded {
	out := make([]store.Recorded, len(rs))
	fit := make([]entry, 0, len(rs))
	for i, r := range rs {
		if out[i].Err = r.Check(); out[i].Err == nil {
			fit = append(fit, entry{r, &out[i]})
		}
	}
	if len(fit) > 0 {
		_ = s.save(ctx, fit)
	}
	return out
}

// entry is an event and where to say what became of it.
type entry struct {
	store.Record
	out *store.Recorded
}

// hopeless reports an error that every event would meet at the moment: the
// database cannot be reached, or its disk is full.
func hopeless(err error) bool {
	return errors.Is(err, store.ErrUnavailable) || errors.Is(err, store.ErrNoSpace)
}

// save fills in what became of each event. After a hopeless error, it gives
// the events left that error without trying them.
func (s *Store) save(ctx context.Context, es []entry) error {
	err := s.group(ctx, es)
	if err == nil {
		return nil
	}
	if len(es) == 1 || hopeless(err) || ctx.Err() != nil {
		for _, e := range es {
			*e.out = store.Recorded{Err: err}
		}
		return err
	}
	first, second := es[:len(es)/2], es[len(es)/2:]
	if err := s.save(ctx, first); hopeless(err) {
		for _, e := range second {
			*e.out = store.Recorded{Err: err}
		}
		return err
	}
	return s.save(ctx, second)
}

// tries is how often a transaction is begun before its error is given.
const tries = 5

// errMoved reports that what a transaction decided on has changed since it
// read it: a key is recorded, or a job has another owner.
var errMoved = errors.New("another transaction recorded one of the events or jobs meanwhile")

// passing reports an error that a new transaction does not meet: errMoved, a
// deadlock Postgres ended, a job or dataset pruned between the read that
// found it and the row that names it, or a table or a part of one that group
// sees to.
func passing(err error) bool {
	var pg *pgconn.PgError
	return errors.Is(err, errMoved) || errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "23503") ||
		partMissing(err) || tableMissing(err)
}

// group saves the events in one transaction, and says what became of them
// once it has committed.
func (s *Store) group(ctx context.Context, es []entry) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for try := 1; ; try++ {
		out, err := s.once(ctx, es)
		if err == nil {
			for i, e := range es {
				*e.out = out[i]
			}
			return nil
		}
		if !passing(err) {
			return classify(err)
		}
		if try == tries {
			return fmt.Errorf("%w: %w", store.ErrBusy, err)
		}
		if tableMissing(err) {
			s.noBefore.Store(true)
		}
		if partMissing(err) {
			var days []time.Time
			for _, e := range es {
				if day := store.Day(e.ReceivedAt); !slices.Contains(days, day) {
					days = append(days, day)
				}
			}
			if err := addParts(ctx, s.pool, days); err != nil {
				return fmt.Errorf("%w: no part for a raw event: %w", store.ErrUnavailable, err)
			}
		}
	}
}

// once reads what the events depend on, decides each in turn, folds the
// accepted ones into one row for each dataset, job, edge and run, and writes
// each table with one statement.
func (s *Store) once(ctx context.Context, es []entry) ([]store.Recorded, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	rows := merge.New()
	known, err := s.before(ctx, tx, es, rows.Owners)
	if err != nil {
		return nil, err
	}
	out := make([]store.Recorded, len(es))
	var accepted []store.Record
	for i, e := range es {
		if out[i].Err = rows.Allow(e.Record); out[i].Err != nil || known[e.Key] {
			continue
		}
		known[e.Key], out[i].Stored = true, true
		rows.Apply(e.Record)
		accepted = append(accepted, e.Record)
	}
	if len(accepted) == 0 {
		return out, nil
	}
	if err := s.write(ctx, tx, accepted, rows); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// before reads which of the events are recorded already, and puts the owners
// of their jobs in owners. The part of a day that has just begun has no
// statistics, and would be read whole.
func (s *Store) before(ctx context.Context, tx pgx.Tx, es []entry, owners map[lineage.Ref]merge.Owner) (known map[string]bool, err error) {
	known = map[string]bool{}
	var keys, namespaces, names []string
	for _, e := range es {
		keys = append(keys, e.Key)
		if e.Job != nil {
			namespaces, names = append(namespaces, e.Job.Namespace), append(names, e.Job.Name)
		}
	}
	b := &pgx.Batch{}
	look := func(table string) {
		b.Queue("SELECT key FROM "+table+" WHERE key = ANY($1::text[])", keys).Query(func(rows pgx.Rows) error {
			var key string
			_, err := pgx.ForEachRow(rows, []any{&key}, func() error { known[key] = true; return nil })
			return err
		})
	}
	if !s.noEvents {
		b.Queue("SET LOCAL enable_seqscan = off")
		look("raw_events")
		if !s.noBefore.Load() {
			look("events")
		}
		b.Queue("SET LOCAL enable_seqscan = DEFAULT")
	}
	b.Queue("SELECT namespace, name, team, sender FROM jobs WHERE (namespace, name) IN (SELECT * FROM unnest($1::text[], $2::text[]))",
		namespaces, names).Query(func(rows pgx.Rows) error {
		var job lineage.Ref
		var o merge.Owner
		_, err := pgx.ForEachRow(rows, []any{&job.Namespace, &job.Name, &o.Team, &o.Sender}, func() error { owners[job] = o; return nil })
		return err
	})
	return known, tx.SendBatch(ctx, b).Close()
}

// write locks rows in one order, so that transactions that share some wait
// for each other and never deadlock: events by key, datasets by name, jobs
// by name, edges by job and dataset, and runs by key. The planner may join in
// any order, so each statement sorts what it writes. Prune locks what it deletes
// in the same order. The notes of what changed come last.
//
// A dataset or a job the events do not change is read and not locked: it
// could only have changed further since.
func (s *Store) write(ctx context.Context, tx pgx.Tx, events []store.Record, rows *merge.Rows) error {
	b := &pgx.Batch{}
	if !s.noEvents {
		insertEvents(b, events)
	}
	writeDatasets(b, rows)
	writeJobs(b, rows)
	writeEdges(b, rows)
	writeRuns(b, rows)
	note(b, events)
	return tx.SendBatch(ctx, b).Close()
}

func insertEvents(b *pgx.Batch, events []store.Record) {
	var keys, senders, teams []string
	var received, times, days []time.Time
	var raws [][]byte
	for _, r := range events {
		keys, senders, teams, raws = append(keys, r.Key), append(senders, r.Sender), append(teams, r.Team), append(raws, r.Raw)
		received, times, days = append(received, r.ReceivedAt), append(times, r.Time), append(days, store.Day(r.ReceivedAt))
	}
	b.Queue(`INSERT INTO raw_events (key, day, received_at, event_time, sender, team, raw)
SELECT * FROM unnest($1::text[], $2::date[], $3::timestamptz[], $4::timestamptz[], $5::text[], $6::text[], $7::bytea[])
  AS n(key, day, received_at, event_time, sender, team, raw)
ORDER BY n.key COLLATE "C"
ON CONFLICT (key, day) DO NOTHING`, keys, days, received, times, senders, teams, raws).Exec(func(tag pgconn.CommandTag) error {
		if tag.RowsAffected() != int64(len(events)) {
			return errMoved
		}
		return nil
	})
}

// Row comparisons order events by time, a dataset's by minute, then by what
// they say, in byte order. A dataset's team counts over none.
func writeDatasets(b *pgx.Batch, rows *merge.Rows) {
	if len(rows.Datasets) == 0 {
		return
	}
	var namespaces, names, teams []string
	var topics []bool
	var first, last []time.Time
	for _, d := range rows.Datasets {
		namespaces, names, teams, topics = append(namespaces, d.Namespace), append(names, d.Name), append(teams, d.Team), append(topics, d.Topic)
		first, last = append(first, d.FirstSeen), append(last, d.LastSeen)
	}
	b.Queue(`INSERT INTO datasets (namespace, name, team, topic, first_seen, last_seen)
SELECT n.* FROM unnest($1::text[], $2::text[], $3::text[], $4::boolean[], $5::timestamptz[], $6::timestamptz[])
  AS n(namespace, name, team, topic, first_seen, last_seen)
LEFT JOIN datasets d ON d.namespace = n.namespace AND d.name = n.name
WHERE d.namespace IS NULL OR n.first_seen < d.first_seen OR
  (n.last_seen, n.team <> $7, n.team COLLATE "C", n.topic) > (d.last_seen, d.team <> $7, d.team, d.topic)
ORDER BY n.namespace COLLATE "C", n.name COLLATE "C"
ON CONFLICT (namespace, name) DO UPDATE SET
  team = CASE WHEN (excluded.last_seen, excluded.team <> $7, excluded.team COLLATE "C", excluded.topic) >
    (datasets.last_seen, datasets.team <> $7, datasets.team, datasets.topic) THEN excluded.team ELSE datasets.team END,
  topic = CASE WHEN (excluded.last_seen, excluded.team <> $7, excluded.team COLLATE "C", excluded.topic) >
    (datasets.last_seen, datasets.team <> $7, datasets.team, datasets.topic) THEN excluded.topic ELSE datasets.topic END,
  first_seen = least(datasets.first_seen, excluded.first_seen),
  last_seen = greatest(datasets.last_seen, excluded.last_seen)`, namespaces, names, teams, topics, first, last, owner.Unowned)
}

// writeJobs gives errMoved when a job does not end up with the owner its
// events were decided on. A job whose owner has changed is among those
// written, so that it is noticed. An unowned job takes the team its own
// sender names. No kind_at means that no event gave a job type; greatest
// ignores a NULL.
func writeJobs(b *pgx.Batch, rows *merge.Rows) {
	if len(rows.Jobs) == 0 {
		return
	}
	var namespaces, names, teams, kinds, integrations, senders []string
	var kindAt []*time.Time
	var first, last []time.Time
	for _, j := range rows.Jobs {
		namespaces, names, teams, senders = append(namespaces, j.Namespace), append(names, j.Name), append(teams, j.Team), append(senders, j.Sender)
		kinds, integrations, kindAt = append(kinds, string(j.Kind)), append(integrations, j.Integration), append(kindAt, given(j.KindAt))
		first, last = append(first, j.FirstSeen), append(last, j.LastSeen)
	}
	b.Queue(`INSERT INTO jobs (namespace, name, team, kind, integration, kind_at, first_seen, last_seen, sender)
SELECT n.* FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::timestamptz[], $8::timestamptz[], $9::text[])
  AS n(namespace, name, team, kind, integration, kind_at, first_seen, last_seen, sender)
LEFT JOIN jobs j ON j.namespace = n.namespace AND j.name = n.name
WHERE j.namespace IS NULL OR n.first_seen < j.first_seen OR n.last_seen > j.last_seen OR j.team <> n.team OR j.sender <> n.sender OR
  (n.kind_at, n.kind COLLATE "C", n.integration COLLATE "C") > (coalesce(j.kind_at, '-infinity'), j.kind, j.integration)
ORDER BY n.namespace COLLATE "C", n.name COLLATE "C"
ON CONFLICT (namespace, name) DO UPDATE SET
  team = CASE WHEN jobs.team = $10 AND jobs.sender <> '' AND jobs.sender = excluded.sender THEN excluded.team ELSE jobs.team END,
  kind = CASE WHEN (excluded.kind_at, excluded.kind COLLATE "C", excluded.integration COLLATE "C") >
    (coalesce(jobs.kind_at, '-infinity'), jobs.kind, jobs.integration) THEN excluded.kind ELSE jobs.kind END,
  integration = CASE WHEN (excluded.kind_at, excluded.kind COLLATE "C", excluded.integration COLLATE "C") >
    (coalesce(jobs.kind_at, '-infinity'), jobs.kind, jobs.integration) THEN excluded.integration ELSE jobs.integration END,
  kind_at = greatest(jobs.kind_at, excluded.kind_at),
  first_seen = least(jobs.first_seen, excluded.first_seen),
  last_seen = greatest(jobs.last_seen, excluded.last_seen)
RETURNING namespace, name, team, sender`, namespaces, names, teams, kinds, integrations, kindAt, first, last, senders, owner.Unowned).Query(func(r pgx.Rows) error {
		var job lineage.Ref
		var o merge.Owner
		_, err := pgx.ForEachRow(r, []any{&job.Namespace, &job.Name, &o.Team, &o.Sender}, func() error {
			if o != rows.Jobs[job].Owner() {
				return errMoved
			}
			return nil
		})
		return err
	})
}

func writeEdges(b *pgx.Batch, rows *merge.Rows) {
	if len(rows.Edges) == 0 {
		return
	}
	var jobNamespaces, jobNames, namespaces, names, accesses []string
	var first, last []time.Time
	for _, e := range rows.Edges {
		jobNamespaces, jobNames = append(jobNamespaces, e.Job.Namespace), append(jobNames, e.Job.Name)
		namespaces, names, accesses = append(namespaces, e.Dataset.Namespace), append(names, e.Dataset.Name), append(accesses, string(e.Access))
		first, last = append(first, e.FirstSeen), append(last, e.LastSeen)
	}
	b.Queue(`INSERT INTO edges (job_namespace, job_name, dataset_namespace, dataset_name, access, first_seen, last_seen)
SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[], $7::timestamptz[])
  AS n(job_namespace, job_name, dataset_namespace, dataset_name, access, first_seen, last_seen)
ORDER BY n.job_namespace COLLATE "C", n.job_name COLLATE "C", n.dataset_namespace COLLATE "C", n.dataset_name COLLATE "C", n.access COLLATE "C"
ON CONFLICT (job_namespace, job_name, dataset_namespace, dataset_name, access) DO UPDATE SET
  first_seen = least(edges.first_seen, excluded.first_seen),
  last_seen = greatest(edges.last_seen, excluded.last_seen)`, jobNamespaces, jobNames, namespaces, names, accesses, first, last)
}

// mergeRun is how a run takes values from new ones. Each value comes from the
// latest event giving it, and is the greatest of events with one time. A
// parent and its job are taken together. A FAIL or an ABORT counts over a
// COMPLETE, then the later event, then the greatest outcome, error and rows,
// any count over none.
var mergeRun = strings.Join([]string{
	taken(`excluded.parent_at IS NOT NULL AND (r.parent_at IS NULL OR
    (excluded.parent_at, excluded.parent COLLATE "C", excluded.parent_namespace COLLATE "C", excluded.parent_name COLLATE "C") >
    (r.parent_at, r.parent, r.parent_namespace, r.parent_name))`, "parent", "parent_namespace", "parent_name", "parent_at"),
	taken(`excluded.nominal_at IS NOT NULL AND (r.nominal_at IS NULL OR
    (excluded.nominal_at, excluded.nominal_start) > (r.nominal_at, r.nominal_start))`, "nominal_start", "nominal_at"),
	taken(`excluded.engine_at IS NOT NULL AND (r.engine_at IS NULL OR
    (excluded.engine_at, excluded.engine_id COLLATE "C") > (r.engine_at, r.engine_id))`, "engine_id", "engine_at"),
	taken(`excluded.ended_at IS NOT NULL AND (r.ended_at IS NULL OR
    (excluded.outcome <> 'complete', excluded.ended_at, excluded.outcome COLLATE "C", excluded.error COLLATE "C",
      excluded.output_rows IS NOT NULL, coalesce(excluded.output_rows, 0)) >
    (r.outcome <> 'complete', r.ended_at, r.outcome, r.error, r.output_rows IS NOT NULL, coalesce(r.output_rows, 0)))`,
		"outcome", "error", "output_rows", "ended_at"),
	"started_at = least(r.started_at, excluded.started_at)",
}, ",\n  ")

// taken sets columns to their new values when newer holds.
func taken(newer string, columns ...string) string {
	set := make([]string, len(columns))
	for i, c := range columns {
		set[i] = c + " = CASE WHEN " + newer + " THEN excluded." + c + " ELSE r." + c + " END"
	}
	return strings.Join(set, ",\n  ")
}

// writeRuns finds a recorded run by a conflict on the runs' key, the only
// index that can tell of one: the planner may look an UPDATE's row up among
// all the runs of its job.
func writeRuns(b *pgx.Batch, rows *merge.Rows) {
	if len(rows.Runs) == 0 {
		return
	}
	var ids, jobNamespaces, jobNames, parents, parentNamespaces, parentNames, outcomes, errs, engines []string
	var parentAt, started, ended, nominal, nominalAt, engineAt []*time.Time
	var counts []*int64
	for _, r := range rows.Runs {
		ids, jobNamespaces, jobNames = append(ids, r.ID), append(jobNamespaces, r.Job.Namespace), append(jobNames, r.Job.Name)
		parents, parentAt = append(parents, r.Parent), append(parentAt, given(r.ParentAt))
		parentNamespaces, parentNames = append(parentNamespaces, r.ParentJob.Namespace), append(parentNames, r.ParentJob.Name)
		started, ended, outcomes, errs = append(started, r.Start), append(ended, r.End), append(outcomes, string(r.Outcome)), append(errs, r.Error)
		nominal, nominalAt, counts = append(nominal, r.NominalStart), append(nominalAt, given(r.NominalAt)), append(counts, r.Rows)
		engines, engineAt = append(engines, r.EngineID), append(engineAt, given(r.EngineAt))
	}
	b.Queue(`INSERT INTO runs AS r (id, job_namespace, job_name, parent, parent_namespace, parent_name, parent_at, started_at, ended_at, outcome, error,
  nominal_start, nominal_at, output_rows, engine_id, engine_at)
SELECT * FROM unnest($1::uuid[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::timestamptz[], $8::timestamptz[], $9::timestamptz[],
  $10::text[], $11::text[], $12::timestamptz[], $13::timestamptz[], $14::bigint[], $15::text[], $16::timestamptz[])
  AS n(id, job_namespace, job_name, parent, parent_namespace, parent_name, parent_at, started_at, ended_at, outcome, error,
  nominal_start, nominal_at, output_rows, engine_id, engine_at)
ORDER BY n.id, n.job_namespace COLLATE "C", n.job_name COLLATE "C"
ON CONFLICT (id, job_namespace, job_name) DO UPDATE SET
  `+mergeRun, ids, jobNamespaces, jobNames, parents, parentNamespaces, parentNames, parentAt, started, ended, outcomes, errs,
		nominal, nominalAt, counts, engines, engineAt)
}

// given is t, or nothing for the zero time.
func given(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
