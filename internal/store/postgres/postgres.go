// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package postgres is the store in Postgres. Each event is applied in one
// transaction, which also writes the hops it changed to a list that other
// processes, such as the web role, read.
package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

const timeout = 5 * time.Second

// Store is safe for concurrent use.
type Store struct {
	pool   *pgxpool.Pool
	limits limits
}

// Open prepares a pool for url. It does not wait for the database: Ping
// and Migrate report whether it answers.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = timeout
	}
	// The planner's guess at a recursive climb's cost is far above the
	// real one and would compile every journey's read of runs.
	if _, set := cfg.ConnConfig.RuntimeParams["jit"]; !set {
		cfg.ConnConfig.RuntimeParams["jit"] = "off"
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, limits: defaultLimits}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return classify(s.pool.Ping(ctx))
}

// classify wraps errors that mean the database cannot be reached, or
// cannot hold a value.
func classify(err error) error {
	if err == nil || errors.Is(err, store.ErrUnavailable) {
		return err
	}
	if unreachable(err) {
		return fmt.Errorf("%w: %w", store.ErrUnavailable, err)
	}
	// Class 22 is a data exception, and 54 a limit exceeded, such as an
	// index entry's length.
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "54")) {
		return fmt.Errorf("%w: %w", store.ErrInvalid, err)
	}
	return err
}

func unreachable(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		// Class 08 is a connection exception; 57P01 to 57P03 an
		// administrator's shutdown or a server not accepting connections;
		// 3D000 a database that no longer exists; 53300 too many clients.
		return strings.HasPrefix(pg.Code, "08") || slices.Contains([]string{"57P01", "57P02", "57P03", "3D000", "53300"}, pg.Code)
	}
	var ce *pgconn.ConnectError
	var ne net.Error
	return errors.As(err, &ce) || errors.As(err, &ne) || pgconn.Timeout(err) ||
		errors.Is(err, pgconn.ErrConnClosed) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		pgconn.SafeToRetry(err)
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC()
	return &v
}

func (s *Store) Record(ctx context.Context, r store.Record) (bool, error) {
	if err := r.Check(); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for try := 1; ; try++ {
		ok, err := s.record(ctx, r)
		if err == nil || try == tries || !passing(err) {
			return ok, classify(err)
		}
	}
}

// tries is how often a transaction is begun before its error is given.
const tries = 5

// passing reports an error that a new transaction does not meet: a deadlock
// Postgres ended, or a job or dataset pruned between the read that found it
// and the row that names it.
func passing(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "23503")
}

// claimed reports ErrClaimed when r may not write to its job.
func (s *Store) claimed(ctx context.Context, tx pgx.Tx, r store.Record) error {
	if r.Job == nil {
		return nil
	}
	var team, sender string
	err := tx.QueryRow(ctx, `SELECT team, sender FROM jobs WHERE namespace = $1 AND name = $2`, r.Job.Namespace, r.Job.Name).Scan(&team, &sender)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	case !r.MayWrite(team, sender):
		return store.ErrClaimed
	}
	return nil
}

// record locks rows in one order, so that events that share some wait for
// each other and never deadlock: datasets by name, then the job, its edges by
// dataset, and the run. Prune deletes edges and datasets in the same order.
// The notes of what changed come last. A dataset or a job the event does not
// change is read and not locked: it could only have changed further since.
func (s *Store) record(ctx context.Context, r store.Record) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `INSERT INTO events (key, received_at, event_time, sender, team, raw)
VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (key) DO NOTHING`, r.Key, r.ReceivedAt, r.Time, r.Sender, r.Team, r.Raw)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, s.claimed(ctx, tx, r)
	}
	minute := store.Minute(r.Time)
	// Row comparisons order events by time, a dataset's by minute, then by what
	// they say, in byte order. A dataset's team counts over none.
	for _, d := range slices.SortedStableFunc(slices.Values(r.Datasets), func(a, b store.Dataset) int { return byName(a.Ref, b.Ref) }) {
		if _, err := tx.Exec(ctx, `INSERT INTO datasets (namespace, name, team, topic, first_seen, last_seen)
SELECT n.* FROM (VALUES ($1, $2, $3, $4::boolean, $5::timestamptz, $7::timestamptz)) AS n(namespace, name, team, topic, first_seen, last_seen)
LEFT JOIN datasets d ON d.namespace = n.namespace AND d.name = n.name
WHERE d.namespace IS NULL OR n.first_seen < d.first_seen OR
  (n.last_seen, n.team <> $6, n.team COLLATE "C", n.topic) > (d.last_seen, d.team <> $6, d.team, d.topic)
ON CONFLICT (namespace, name) DO UPDATE SET
  team = CASE WHEN (excluded.last_seen, excluded.team <> $6, excluded.team COLLATE "C", excluded.topic) >
    (datasets.last_seen, datasets.team <> $6, datasets.team, datasets.topic) THEN excluded.team ELSE datasets.team END,
  topic = CASE WHEN (excluded.last_seen, excluded.team <> $6, excluded.team COLLATE "C", excluded.topic) >
    (datasets.last_seen, datasets.team <> $6, datasets.team, datasets.topic) THEN excluded.topic ELSE datasets.topic END,
  first_seen = least(datasets.first_seen, excluded.first_seen),
  last_seen = greatest(datasets.last_seen, excluded.last_seen)`,
			d.Namespace, d.Name, d.Team, d.Topic, r.Time, owner.Unowned, minute); err != nil {
			return false, err
		}
	}
	if r.Job != nil {
		// An unowned job takes the team its own sender names. The conflict
		// locks the row, so of two events naming a team the second sees the
		// first's. No row comes back for a job the event does not change, and
		// its owner is then read: a team once named stays.
		var team, sender string
		// An event that gives no job type has no kind_at; greatest ignores a NULL.
		var kindAt *time.Time
		if r.Job.Kind != "" {
			kindAt = &r.Time
		}
		err := tx.QueryRow(ctx, `INSERT INTO jobs (namespace, name, team, kind, integration, kind_at, first_seen, last_seen, sender)
SELECT n.* FROM (VALUES ($1, $2, $3, $4, $5, $7::timestamptz, $6::timestamptz, $10::timestamptz, $8))
  AS n(namespace, name, team, kind, integration, kind_at, first_seen, last_seen, sender)
LEFT JOIN jobs j ON j.namespace = n.namespace AND j.name = n.name
WHERE j.namespace IS NULL OR n.first_seen < j.first_seen OR n.last_seen > j.last_seen OR
  (j.team = $9 AND n.team <> $9 AND j.sender <> '' AND j.sender = n.sender) OR
  (n.kind_at, n.kind COLLATE "C", n.integration COLLATE "C") > (coalesce(j.kind_at, '-infinity'), j.kind, j.integration)
ON CONFLICT (namespace, name) DO UPDATE SET
  team = CASE WHEN jobs.team = $9 AND jobs.sender <> '' AND jobs.sender = excluded.sender THEN excluded.team ELSE jobs.team END,
  kind = CASE WHEN (excluded.kind_at, excluded.kind COLLATE "C", excluded.integration COLLATE "C") >
    (coalesce(jobs.kind_at, '-infinity'), jobs.kind, jobs.integration) THEN excluded.kind ELSE jobs.kind END,
  integration = CASE WHEN (excluded.kind_at, excluded.kind COLLATE "C", excluded.integration COLLATE "C") >
    (coalesce(jobs.kind_at, '-infinity'), jobs.kind, jobs.integration) THEN excluded.integration ELSE jobs.integration END,
  kind_at = greatest(jobs.kind_at, excluded.kind_at),
  first_seen = least(jobs.first_seen, excluded.first_seen),
  last_seen = greatest(jobs.last_seen, excluded.last_seen)
RETURNING team, sender`, r.Job.Namespace, r.Job.Name, r.Team, string(cmp.Or(r.Job.Kind, store.Batch)), r.Job.Integration, r.Time, kindAt, r.JobSender(), owner.Unowned, minute).Scan(&team, &sender)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if err := s.claimed(ctx, tx, r); err != nil {
				return false, err
			}
		case err != nil:
			return false, err
		case !r.MayWrite(team, sender):
			return false, store.ErrClaimed
		}
		for _, e := range slices.SortedStableFunc(slices.Values(r.Edges), func(a, b store.EdgeClaim) int {
			return cmp.Or(byName(a.Dataset, b.Dataset), cmp.Compare(a.Access, b.Access))
		}) {
			if _, err := tx.Exec(ctx, `INSERT INTO edges (job_namespace, job_name, dataset_namespace, dataset_name, access, first_seen, last_seen)
VALUES ($1, $2, $3, $4, $5, $6, $6)
ON CONFLICT (job_namespace, job_name, dataset_namespace, dataset_name, access) DO UPDATE SET
  first_seen = least(edges.first_seen, excluded.first_seen),
  last_seen = greatest(edges.last_seen, excluded.last_seen)`,
				r.Job.Namespace, r.Job.Name, e.Dataset.Namespace, e.Dataset.Name, string(e.Access), r.Time); err != nil {
				return false, err
			}
		}
	}
	if r.Run != nil {
		if err := applyRun(ctx, tx, r.Job.Ref, *r.Run, r.Time); err != nil {
			return false, err
		}
	}
	if err := note(ctx, tx, r); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// byName orders names by byte, as COLLATE "C" does.
func byName(a, b lineage.Ref) int {
	return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
}

var outcomes = map[lineage.Type]store.Outcome{lineage.Complete: store.Completed, lineage.Fail: store.Failed, lineage.Abort: store.Aborted}

func applyRun(ctx context.Context, tx pgx.Tx, job lineage.Ref, u store.RunUpdate, t time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO runs (id, job_namespace, job_name) VALUES ($1, $2, $3) ON CONFLICT (id, job_namespace, job_name) DO NOTHING`,
		u.ID, job.Namespace, job.Name); err != nil {
		return err
	}
	// The row is there, so each statement below updates it. It finds it by a
	// conflict on the runs' key, the only index that can tell of one: the
	// planner may look an UPDATE's row up among all the runs of its job.
	const run = `INSERT INTO runs AS r (id, job_namespace, job_name) VALUES ($1, $2, $3) ON CONFLICT (id, job_namespace, job_name) DO UPDATE SET `
	// Each takes the latest event carrying it, and the greatest value of
	// events with one time; greatest ignores a NULL. A parent and its job
	// are taken together.
	const newer = `$5 <> '' AND (r.parent_at IS NULL OR
    ($4, $5 COLLATE "C", $6 COLLATE "C", $7 COLLATE "C") > (r.parent_at, r.parent, r.parent_namespace, r.parent_name))`
	if _, err := tx.Exec(ctx, run+`
  parent = CASE WHEN `+newer+` THEN $5 ELSE r.parent END,
  parent_namespace = CASE WHEN `+newer+` THEN $6 ELSE r.parent_namespace END,
  parent_name = CASE WHEN `+newer+` THEN $7 ELSE r.parent_name END,
  parent_at = CASE WHEN $5 <> '' THEN greatest(r.parent_at, $4) ELSE r.parent_at END,
  nominal_start = CASE WHEN $8::timestamptz IS NOT NULL AND (r.nominal_at IS NULL OR ($4, $8) > (r.nominal_at, r.nominal_start)) THEN $8 ELSE r.nominal_start END,
  nominal_at = CASE WHEN $8::timestamptz IS NOT NULL THEN greatest(r.nominal_at, $4) ELSE r.nominal_at END,
  engine_id = CASE WHEN $9 <> '' AND (r.engine_at IS NULL OR ($4, $9 COLLATE "C") > (r.engine_at, r.engine_id)) THEN $9 ELSE r.engine_id END,
  engine_at = CASE WHEN $9 <> '' THEN greatest(r.engine_at, $4) ELSE r.engine_at END`,
		u.ID, job.Namespace, job.Name, t, u.Parent, u.ParentJob.Namespace, u.ParentJob.Name, u.NominalStart, u.EngineID); err != nil {
		return err
	}
	switch u.Type {
	case lineage.Start:
		_, err := tx.Exec(ctx, run+`started_at = least(r.started_at, $4)`, u.ID, job.Namespace, job.Name, t)
		return err
	case lineage.Complete, lineage.Fail, lineage.Abort:
		// A FAIL or an ABORT counts over a COMPLETE, then the later event,
		// then the greatest outcome, error and rows, any count over none.
		_, err := tx.Exec(ctx, run+`ended_at = $4, outcome = $5, error = $6, output_rows = $7
WHERE r.ended_at IS NULL OR
  ($5 <> 'complete', $4, $5 COLLATE "C", $6 COLLATE "C", $7::bigint IS NOT NULL, coalesce($7, 0)) >
  (r.outcome <> 'complete', r.ended_at, r.outcome, r.error, r.output_rows IS NOT NULL, coalesce(r.output_rows, 0))`,
			u.ID, job.Namespace, job.Name, t, string(outcomes[u.Type]), u.Error, u.Rows)
		return err
	}
	return nil
}

func (s *Store) Graph(ctx context.Context) (store.Graph, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	g, err := s.graph(ctx)
	return g, classify(err)
}

// oneRead gives the queries of a transaction one snapshot.
var oneRead = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

func (s *Store) graph(ctx context.Context) (store.Graph, error) {
	var g store.Graph
	err := pgx.BeginTxFunc(ctx, s.pool, oneRead, func(tx pgx.Tx) (err error) {
		g, err = readGraph(ctx, tx, source{sql: "datasets"}, source{sql: "jobs"}, source{sql: "edges"})
		return err
	})
	return g, err
}

// source is where a query reads its rows from.
type source struct {
	sql  string
	args []any
}

func (s *Store) Owners(ctx context.Context) (map[store.HopRef]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := s.pool.Query(ctx, "SELECT 'dataset', namespace, name, team FROM datasets UNION ALL SELECT 'job', namespace, name, team FROM jobs")
	if err != nil {
		return nil, classify(err)
	}
	owners, err := teamsOf(rows)
	return owners, classify(err)
}

// teamsOf reads rows of a hop's kind, namespace, name and team.
func teamsOf(rows pgx.Rows) (map[store.HopRef]string, error) {
	out := map[store.HopRef]string{}
	var kind, team string
	var ref lineage.Ref
	_, err := pgx.ForEachRow(rows, []any{&kind, &ref.Namespace, &ref.Name, &team}, func() error {
		out[store.HopRef{Kind: store.HopKind(kind), Ref: ref}] = team
		return nil
	})
	return out, err
}

func (s *Store) Hops(ctx context.Context, refs []store.HopRef, limit int) (h store.Hops, err error) {
	err = s.Read(ctx, func(ctx context.Context, r store.Reader) (err error) {
		h, err = r.Hops(ctx, refs, limit)
		return err
	})
	return h, err
}

func (s *Store) Teams(ctx context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	var out map[store.HopRef]string
	err := s.Read(ctx, func(ctx context.Context, r store.Reader) (err error) {
		out, err = r.Teams(ctx, refs)
		return err
	})
	return out, err
}

func (s *Store) Read(ctx context.Context, f func(context.Context, store.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return classify(pgx.BeginTxFunc(ctx, s.pool, oneRead, func(tx pgx.Tx) error {
		if err := byIndex(ctx, tx); err != nil {
			return err
		}
		return f(ctx, reader{tx})
	}))
}

// reader reads within one transaction, which byIndex was called for.
type reader struct{ tx pgx.Tx }

func (r reader) JobRuns(ctx context.Context, job lineage.Ref, limit int) ([]store.JobRun, error) {
	return jobRuns(ctx, r.tx, job, limit)
}

// lists are the namespaces and the names of refs, the jobs apart.
func lists(refs []store.HopRef) (jobs, datasets []any) {
	jobs, datasets = []any{[]string{}, []string{}}, []any{[]string{}, []string{}}
	for _, r := range refs {
		of := datasets
		if r.Kind == store.JobHop {
			of = jobs
		}
		of[0], of[1] = append(of[0].([]string), r.Namespace), append(of[1].([]string), r.Name)
	}
	return jobs, datasets
}

func (r reader) Teams(ctx context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	jobs, datasets := lists(refs)
	rows, err := r.tx.Query(ctx, `SELECT 'job', namespace, name, team FROM jobs WHERE (namespace, name) IN (SELECT * FROM unnest($1::text[], $2::text[]))
UNION ALL SELECT 'dataset', namespace, name, team FROM datasets WHERE (namespace, name) IN (SELECT * FROM unnest($3::text[], $4::text[]))`,
		slices.Concat(jobs, datasets)...)
	if err != nil {
		return nil, err
	}
	return teamsOf(rows)
}

func (r reader) Hops(ctx context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	jobs, datasets := lists(refs)
	const named = "(namespace, name) IN (SELECT * FROM unnest($1::text[], $2::text[]))"
	someJobs := source{"(SELECT * FROM jobs WHERE " + named + ") j", jobs}
	var h store.Hops
	var err error
	h.Graph, err = readGraph(ctx, r.tx, source{"(SELECT * FROM datasets WHERE " + named + ") d", datasets}, someJobs,
		source{`(SELECT * FROM edges WHERE (job_namespace, job_name) IN (SELECT * FROM unnest($1::text[], $2::text[]))
UNION SELECT * FROM edges WHERE (dataset_namespace, dataset_name) IN (SELECT * FROM unnest($3::text[], $4::text[]))) e`, slices.Concat(jobs, datasets)})
	if err != nil {
		return h, err
	}
	if h.Runs, err = allJobRuns(ctx, r.tx, someJobs, limit); err != nil {
		return h, err
	}
	h.Teams, err = r.Teams(ctx, h.Others())
	return h, err
}

func readGraph(ctx context.Context, tx pgx.Tx, datasets, jobs, edges source) (store.Graph, error) {
	var g store.Graph
	rows, err := tx.Query(ctx, `SELECT namespace, name, team, topic, first_seen, last_seen FROM `+datasets.sql+`
ORDER BY first_seen, namespace COLLATE "C", name COLLATE "C"`, datasets.args...)
	if err != nil {
		return g, err
	}
	g.Datasets, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Dataset, error) {
		var d store.Dataset
		err := r.Scan(&d.Namespace, &d.Name, &d.Team, &d.Topic, &d.FirstSeen, &d.LastSeen)
		d.FirstSeen, d.LastSeen = utc(d.FirstSeen), utc(d.LastSeen)
		return d, err
	})
	if err != nil {
		return g, err
	}
	rows, err = tx.Query(ctx, `SELECT namespace, name, team, kind, integration, first_seen, last_seen FROM `+jobs.sql+`
ORDER BY first_seen, namespace COLLATE "C", name COLLATE "C"`, jobs.args...)
	if err != nil {
		return g, err
	}
	g.Jobs, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Job, error) {
		var j store.Job
		var kind string
		err := r.Scan(&j.Namespace, &j.Name, &j.Team, &kind, &j.Integration, &j.FirstSeen, &j.LastSeen)
		j.Kind, j.FirstSeen, j.LastSeen = store.JobKind(kind), utc(j.FirstSeen), utc(j.LastSeen)
		return j, err
	})
	if err != nil {
		return g, err
	}
	rows, err = tx.Query(ctx, `SELECT job_namespace, job_name, dataset_namespace, dataset_name, access, first_seen, last_seen FROM `+edges.sql+`
ORDER BY first_seen, (job_namespace || '/' || job_name) COLLATE "C", (dataset_namespace || '/' || dataset_name) COLLATE "C", access COLLATE "C"`, edges.args...)
	if err != nil {
		return g, err
	}
	g.Edges, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Edge, error) {
		var e store.Edge
		var access string
		err := r.Scan(&e.Job.Namespace, &e.Job.Name, &e.Dataset.Namespace, &e.Dataset.Name, &access, &e.FirstSeen, &e.LastSeen)
		e.Access, e.FirstSeen, e.LastSeen = store.Access(access), utc(e.FirstSeen), utc(e.LastSeen)
		return e, err
	})
	return g, err
}

func (s *Store) Runs(ctx context.Context, job lineage.Ref, limit int) ([]store.Run, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT id::text, parent, parent_namespace, parent_name, started_at, ended_at, outcome, error, nominal_start, output_rows, engine_id FROM runs
WHERE job_namespace = $1 AND job_name = $2
ORDER BY coalesce(started_at, ended_at) DESC NULLS LAST, id DESC LIMIT $3`, job.Namespace, job.Name, limit)
	if err != nil {
		return nil, classify(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Run, error) {
		run := store.Run{Job: job}
		var outcome string
		err := r.Scan(&run.ID, &run.Parent, &run.ParentJob.Namespace, &run.ParentJob.Name, &run.Start, &run.End, &outcome, &run.Error, &run.NominalStart, &run.Rows, &run.EngineID)
		run.Outcome, run.Start, run.End, run.NominalStart = store.Outcome(outcome), utcp(run.Start), utcp(run.End), utcp(run.NominalStart)
		return run, err
	})
	if out == nil {
		out = []store.Run{}
	}
	return out, classify(err)
}

// parentSQL reads the run at or after the key of up's parent, for the caller
// to compare with it. Only the runs' key has this order, and one row ends
// the read, so the planner reads one row of that index whatever it guesses:
// a comparison for equality may read every run of one ID or of one job.
const parentSQL = `(SELECT id, job_namespace, job_name, parent, parent_namespace, parent_name, nominal_start, error FROM runs
      WHERE (id, job_namespace, job_name) >=
        (CASE WHEN pg_input_is_valid(up.parent, 'uuid') THEN up.parent::uuid END, up.parent_namespace, up.parent_name)
      ORDER BY id, job_namespace, job_name LIMIT 1)`

// jobRunsSQL climbs from each of a job's runs, newest first, and stops at
// the limit, so a long history is not climbed whole. A parent that is not
// a UUID, or that is named without its job, leads to no run.
var jobRunsSQL = `SELECT r.id::text, r.parent, r.parent_namespace, r.parent_name, r.started_at, r.ended_at, r.outcome, r.error,
  r.nominal_start, r.output_rows, r.engine_id,
  coalesce(r.nominal_start, above.scheduled),
  CASE WHEN r.nominal_start IS NOT NULL THEN r.job_namespace ELSE coalesce(above.scheduled_namespace, '') END,
  CASE WHEN r.nominal_start IS NOT NULL THEN r.job_name ELSE coalesce(above.scheduled_name, '') END,
  CASE WHEN r.error = '' AND r.outcome = 'fail' THEN coalesce(above.reason, '') ELSE r.error END,
  CASE WHEN r.error <> '' THEN r.job_namespace WHEN r.outcome = 'fail' THEN coalesce(above.reason_namespace, '') ELSE '' END,
  CASE WHEN r.error <> '' THEN r.job_name WHEN r.outcome = 'fail' THEN coalesce(above.reason_name, '') ELSE '' END,
  CASE WHEN r.error <> '' OR r.outcome = 'fail' AND above.reason IS NOT NULL THEN coalesce((SELECT team FROM jobs WHERE
    namespace = CASE WHEN r.error <> '' THEN r.job_namespace ELSE above.reason_namespace END AND
    name = CASE WHEN r.error <> '' THEN r.job_name ELSE above.reason_name END), '') ELSE '' END
FROM runs r CROSS JOIN LATERAL (
  WITH RECURSIVE up AS (
    SELECT 0 AS depth, r.parent, r.parent_namespace, r.parent_name, NULL::timestamptz AS nominal_start, '' AS error,
      '' AS job_namespace, '' AS job_name, false AS same
    UNION ALL
    SELECT up.depth + 1, p.parent, p.parent_namespace, p.parent_name, p.nominal_start, p.error, p.job_namespace, p.job_name,
      p.job_namespace = r.job_namespace AND p.job_name = r.job_name
    FROM up CROSS JOIN LATERAL ` + parentSQL + ` p
    WHERE up.depth < $4 AND NOT up.same AND up.parent_name <> ''
      AND p.id::text = up.parent AND p.job_namespace = up.parent_namespace AND p.job_name = up.parent_name
      AND (p.id, p.job_namespace, p.job_name) <> (r.id, r.job_namespace, r.job_name)
  )
  SELECT coalesce(bool_or(same), false) AS inner_run,
    (array_agg(nominal_start ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled,
    (array_agg(job_namespace ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled_namespace,
    (array_agg(job_name ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled_name,
    (array_agg(error ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason,
    (array_agg(job_namespace ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason_namespace,
    (array_agg(job_name ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason_name
  FROM up
) above
WHERE r.job_namespace = $1 AND r.job_name = $2 AND NOT above.inner_run
ORDER BY coalesce(r.started_at, r.ended_at) DESC NULLS LAST, r.id DESC LIMIT $3`

func (s *Store) JobRuns(ctx context.Context, job lineage.Ref, limit int) ([]store.JobRun, error) {
	var out []store.JobRun
	err := s.Read(ctx, func(ctx context.Context, r store.Reader) (err error) {
		out, err = r.JobRuns(ctx, job, limit)
		return err
	})
	return out, err
}

func jobRuns(ctx context.Context, q querier, job lineage.Ref, limit int) ([]store.JobRun, error) {
	rows, err := q.Query(ctx, jobRunsSQL, job.Namespace, job.Name, limit, store.MaxParents)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.JobRun, error) {
		run := store.JobRun{Run: store.Run{Job: job}}
		var outcome string
		err := r.Scan(&run.ID, &run.Parent, &run.ParentJob.Namespace, &run.ParentJob.Name, &run.Start, &run.End, &outcome, &run.Error, &run.NominalStart, &run.Rows,
			&run.EngineID, &run.Scheduled, &run.ScheduledJob.Namespace, &run.ScheduledJob.Name, &run.Reason, &run.ReasonJob.Namespace, &run.ReasonJob.Name, &run.ReasonTeam)
		run.Outcome, run.Start, run.End = store.Outcome(outcome), utcp(run.Start), utcp(run.End)
		run.NominalStart, run.Scheduled = utcp(run.NominalStart), utcp(run.Scheduled)
		return run, err
	})
	if out == nil {
		out = []store.JobRun{}
	}
	return out, err
}

// allJobRunsSQL reads the newest runs of each job in jobs, and climbs from
// all of them at once. Each row says whether its run is a part of a run of
// the same job; that run is left out by the caller, which orders each job's
// runs, since Go does so in less time than Postgres orders all the rows.
// The runs are numbered, which costs less to group and join by than their
// key. read and climb are the parameters that say how many runs a job and how
// many levels.
func allJobRunsSQL(jobs string, read, climb int) string {
	return fmt.Sprintf(`WITH RECURSIVE cand AS (
  SELECT row_number() OVER () AS n, j.namespace, j.name, c.* FROM %s CROSS JOIN LATERAL (
    SELECT r.id, r.parent, r.parent_namespace, r.parent_name, r.started_at, r.ended_at, r.outcome, r.error, r.nominal_start, r.output_rows, r.engine_id
    FROM runs r WHERE r.job_namespace = j.namespace AND r.job_name = j.name
    ORDER BY coalesce(r.started_at, r.ended_at) DESC NULLS LAST, r.id DESC LIMIT $%d) c
), up AS (
  SELECT c.n, c.id AS start, c.namespace, c.name, 0 AS depth, c.parent, c.parent_namespace, c.parent_name,
    NULL::timestamptz AS nominal_start, '' AS error, '' AS job_namespace, '' AS job_name, false AS same
  FROM cand c WHERE c.parent <> '' AND c.parent_name <> ''
  UNION ALL
  SELECT up.n, up.start, up.namespace, up.name, up.depth + 1, p.parent, p.parent_namespace, p.parent_name, p.nominal_start,
    p.error, p.job_namespace, p.job_name, p.job_namespace = up.namespace AND p.job_name = up.name
  FROM up CROSS JOIN LATERAL %s p
  WHERE up.depth < $%d AND NOT up.same AND up.parent_name <> ''
    AND p.id::text = up.parent AND p.job_namespace = up.parent_namespace AND p.job_name = up.parent_name
    AND (p.id, p.job_namespace, p.job_name) <> (up.start, up.namespace, up.name)
), above AS (
  SELECT n, bool_or(same) AS inner_run,
    (array_agg(nominal_start ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled,
    (array_agg(job_namespace ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled_namespace,
    (array_agg(job_name ORDER BY depth) FILTER (WHERE nominal_start IS NOT NULL))[1] AS scheduled_name,
    (array_agg(error ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason,
    (array_agg(job_namespace ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason_namespace,
    (array_agg(job_name ORDER BY depth) FILTER (WHERE error <> ''))[1] AS reason_name
  FROM up GROUP BY n
)
SELECT c.namespace, c.name, c.id::text, c.parent, c.parent_namespace, c.parent_name, c.started_at, c.ended_at,
  c.outcome, c.error, c.nominal_start, c.output_rows, c.engine_id, coalesce(a.inner_run, false), coalesce(c.nominal_start, a.scheduled),
  CASE WHEN c.nominal_start IS NOT NULL THEN c.namespace ELSE coalesce(a.scheduled_namespace, '') END,
  CASE WHEN c.nominal_start IS NOT NULL THEN c.name ELSE coalesce(a.scheduled_name, '') END,
  CASE WHEN c.error = '' AND c.outcome = 'fail' THEN coalesce(a.reason, '') ELSE c.error END,
  CASE WHEN c.error <> '' THEN c.namespace WHEN c.outcome = 'fail' THEN coalesce(a.reason_namespace, '') ELSE '' END,
  CASE WHEN c.error <> '' THEN c.name WHEN c.outcome = 'fail' THEN coalesce(a.reason_name, '') ELSE '' END,
  CASE WHEN c.error <> '' OR c.outcome = 'fail' AND a.reason IS NOT NULL THEN coalesce((SELECT team FROM jobs WHERE
    namespace = CASE WHEN c.error <> '' THEN c.namespace ELSE a.reason_namespace END AND
    name = CASE WHEN c.error <> '' THEN c.name ELSE a.reason_name END), '') ELSE '' END
FROM cand c LEFT JOIN above a ON a.n = c.n`, jobs, read, parentSQL, climb)
}

// newestFirst orders runs as the statements above do: by start, or by end
// without one, the runs with neither last, then by ID.
func newestFirst(a, b store.JobRun) int {
	at, bt := cmp.Or(a.Start, a.End), cmp.Or(b.Start, b.End)
	switch {
	case at == nil && bt != nil:
		return 1
	case at != nil && bt == nil:
		return -1
	case at != nil:
		if c := bt.Compare(*at); c != 0 {
			return c
		}
	}
	return cmp.Compare(b.ID, a.ID)
}

// candidates is how many of a job's newest runs AllJobRuns reads for each
// run it returns. A job with more parts than that is read by JobRuns.
const candidates = 2

func (s *Store) AllJobRuns(ctx context.Context, limit int) (map[lineage.Ref][]store.JobRun, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out map[lineage.Ref][]store.JobRun
	err := pgx.BeginTxFunc(ctx, s.pool, oneRead, func(tx pgx.Tx) (err error) {
		if err = byIndex(ctx, tx); err != nil {
			return err
		}
		out, err = allJobRuns(ctx, tx, source{sql: "jobs j"}, limit)
		return err
	})
	return out, classify(err)
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// byIndex has what tx reads next looked up in an index. A statement that
// looks something up for each job or each run would read the whole of a table
// each time, where the planner expects many rows for one.
func byIndex(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off")
	return err
}

func allJobRuns(ctx context.Context, tx pgx.Tx, jobs source, limit int) (map[lineage.Ref][]store.JobRun, error) {
	read, n := candidates*limit, len(jobs.args)
	rows, err := tx.Query(ctx, allJobRunsSQL(jobs.sql, n+1, n+2), slices.Concat(jobs.args, []any{read, store.MaxParents})...)
	if err != nil {
		return nil, err
	}
	out := map[lineage.Ref][]store.JobRun{}
	seen := map[lineage.Ref]int{}
	var run store.JobRun
	var outcome string
	var inner bool
	_, err = pgx.ForEachRow(rows, []any{&run.Job.Namespace, &run.Job.Name, &run.ID, &run.Parent, &run.ParentJob.Namespace, &run.ParentJob.Name,
		&run.Start, &run.End, &outcome, &run.Error, &run.NominalStart, &run.Rows, &run.EngineID, &inner, &run.Scheduled,
		&run.ScheduledJob.Namespace, &run.ScheduledJob.Name, &run.Reason, &run.ReasonJob.Namespace, &run.ReasonJob.Name, &run.ReasonTeam}, func() error {
		seen[run.Job]++
		if inner {
			return nil
		}
		r := run
		r.Outcome, r.Start, r.End = store.Outcome(outcome), utcp(r.Start), utcp(r.End)
		r.NominalStart, r.Scheduled = utcp(r.NominalStart), utcp(r.Scheduled)
		out[run.Job] = append(out[run.Job], r)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for job, rs := range out {
		slices.SortFunc(rs, newestFirst)
		out[job] = slices.Clip(rs[:min(len(rs), limit)])
	}
	for job, n := range seen {
		if n < read || len(out[job]) == limit {
			continue
		}
		rs, err := jobRuns(ctx, tx, job, limit)
		if err != nil {
			return nil, err
		}
		out[job] = rs
	}
	for job, rs := range out {
		if len(rs) == 0 {
			delete(out, job)
		}
	}
	return out, nil
}

func (s *Store) Events(ctx context.Context, limit int) ([]store.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT key, received_at, event_time, sender, team, raw FROM events
ORDER BY received_at DESC, key COLLATE "C" DESC LIMIT $1`, limit)
	if err != nil {
		return nil, classify(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Event, error) {
		var e store.Event
		err := r.Scan(&e.Key, &e.ReceivedAt, &e.Time, &e.Sender, &e.Team, &e.Raw)
		e.ReceivedAt, e.Time = utc(e.ReceivedAt), utc(e.Time)
		return e, err
	})
	if out == nil {
		out = []store.Event{}
	}
	return out, classify(err)
}

// noting is a statement that deletes rows, notes hops read from them, and
// returns how many it deleted.
func noting(deletion, hops string) string {
	return `WITH gone AS (` + deletion + `), noted AS (
  INSERT INTO changes (part, kind, namespace, name, run)
  SELECT p.part, n.* FROM (` + hops + `) n, change_parts p WHERE p.closed_by IS NULL
) SELECT count(*) FROM gone`
}

func (s *Store) Prune(ctx context.Context, now time.Time) (store.Pruned, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var p store.Pruned
	raw, old := now.Add(-store.RawRetention), now.Add(-store.RunRetention)
	steps := []struct {
		n   *int64
		sql string
		at  time.Time
	}{
		{&p.Events, `WITH gone AS (DELETE FROM events WHERE received_at < $1 RETURNING 1) SELECT count(*) FROM gone`, raw},
		{&p.Runs, noting(`DELETE FROM runs WHERE greatest(started_at, ended_at) < $1 RETURNING job_namespace, job_name, id`,
			`SELECT 'job', job_namespace, job_name, id FROM gone`), old},
		{&p.Edges, noting(`DELETE FROM edges WHERE (job_namespace, job_name, dataset_namespace, dataset_name, access) IN (
  SELECT job_namespace, job_name, dataset_namespace, dataset_name, access FROM edges WHERE last_seen < $1
  ORDER BY job_namespace COLLATE "C", job_name COLLATE "C", dataset_namespace COLLATE "C", dataset_name COLLATE "C", access COLLATE "C" FOR UPDATE)
RETURNING job_namespace, job_name, dataset_namespace, dataset_name`,
			`SELECT 'job', job_namespace, job_name, NULL::uuid FROM gone UNION SELECT 'dataset', dataset_namespace, dataset_name, NULL FROM gone`), old},
		// The runs deleted with a job are those this statement still sees.
		{&p.Jobs, noting(`DELETE FROM jobs j WHERE last_seen < $1 AND NOT EXISTS (
  SELECT 1 FROM edges e WHERE e.job_namespace = j.namespace AND e.job_name = j.name) RETURNING namespace, name`,
			`SELECT 'job', g.namespace, g.name, r.id FROM gone g LEFT JOIN runs r ON r.job_namespace = g.namespace AND r.job_name = g.name`), old},
		{&p.Datasets, noting(`DELETE FROM datasets WHERE (namespace, name) IN (
  SELECT namespace, name FROM datasets d WHERE last_seen < $1 AND NOT EXISTS (
    SELECT 1 FROM edges e WHERE e.dataset_namespace = d.namespace AND e.dataset_name = d.name)
  ORDER BY namespace COLLATE "C", name COLLATE "C" FOR UPDATE)
RETURNING namespace, name`,
			`SELECT 'dataset', namespace, name, NULL::uuid FROM gone`), old},
	}
	for _, st := range steps {
		if err := s.pool.QueryRow(ctx, st.sql, st.at).Scan(st.n); err != nil {
			return p, classify(err)
		}
	}
	return p, nil
}

var _ store.Store = (*Store)(nil)
