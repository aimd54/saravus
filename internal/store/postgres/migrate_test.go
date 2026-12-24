// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

func conn(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func exists(t *testing.T, c *pgx.Conn, table string) bool {
	t.Helper()
	var ok bool
	if err := c.QueryRow(context.Background(), "SELECT to_regclass($1) IS NOT NULL", table).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// applied is every migration, as schema_migrations lists them.
var applied = []string{"1 init", "2 job_kind_at", "3 run_engine_id", "4 job_sender", "5 changes", "6 edges_by_dataset", "7 runs_by_parent",
	"8 run_parent_job", "9 run_parent_job_fill", "10 run_key"}

func versions(t *testing.T, c *pgx.Conn) []string {
	t.Helper()
	rows, err := c.Query(context.Background(), "SELECT version || ' ' || name FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	vs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

func TestMigrateTwiceIsANoop(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := conn(t, url)
	if vs := versions(t, c); !slices.Equal(vs, applied) {
		t.Fatalf("versions %v", vs)
	}
	for _, table := range []string{"datasets", "jobs", "edges", "runs", "events"} {
		if !exists(t, c, table) {
			t.Errorf("table %s is missing", table)
		}
	}
}

func TestMigrateWaitsForTheLock(t *testing.T) {
	url := newDB(t)
	holder := conn(t, url)
	if _, err := holder.Exec(context.Background(), "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := make(chan error, 1)
	go func() { done <- s.Migrate(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("migrated while another session held the lock: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	if exists(t, conn(t, url), "schema_migrations") {
		t.Fatal("schema_migrations was created while the lock was held")
	}
	if _, err := holder.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting after the lock was released")
	}
	if !exists(t, conn(t, url), "runs") {
		t.Fatal("no runs table after migrating")
	}
}

func TestMigrateConcurrently(t *testing.T) {
	url := newDB(t)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Open(context.Background(), url)
			if err != nil {
				errs <- err
				return
			}
			defer s.Close()
			errs <- s.Migrate(context.Background())
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if vs := versions(t, conn(t, url)); !slices.Equal(vs, applied) {
		t.Fatalf("versions %v", vs)
	}
}

func TestMigrateRefusesANewerDatabase(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	if _, err := conn(t, url).Exec(context.Background(), "INSERT INTO schema_migrations (version, name) VALUES (99, 'later')"); err != nil {
		t.Fatal(err)
	}
	err := s.Migrate(context.Background())
	if err == nil || !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("err %v", err)
	}
}

func TestMigrateRefusesARenamedMigration(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	if _, err := conn(t, url).Exec(context.Background(), "UPDATE schema_migrations SET name = 'other' WHERE version = 1"); err != nil {
		t.Fatal(err)
	}
	err := s.Migrate(context.Background())
	if err == nil || !strings.Contains(err.Error(), `"other" in the database`) {
		t.Fatalf("err %v", err)
	}
}

func TestAFailedMigrationLeavesNothing(t *testing.T) {
	url := newDB(t)
	s, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files := fstest.MapFS{
		"m/0001_first.sql":  {Data: []byte("CREATE TABLE first (a int);")},
		"m/0002_second.sql": {Data: []byte("CREATE TABLE half (a int); CREATE TABL oops;")},
	}
	if err := migrate(context.Background(), s.pool, files, "m"); err == nil {
		t.Fatal("a broken migration was applied")
	}
	c := conn(t, url)
	if vs := versions(t, c); len(vs) != 1 || vs[0] != "1 first" {
		t.Fatalf("versions %v", vs)
	}
	if exists(t, c, "half") {
		t.Fatal("the failed migration's first statement stayed")
	}
}

// A job recorded before senders were kept has none, so no sender's event
// gives it a team.
func TestAJobRecordedBeforeSendersWereKeptHasNone(t *testing.T) {
	ctx, url := context.Background(), newDB(t)
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_job_kind_at.sql", "0003_run_engine_id.sql"} {
		b, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		before["m/"+name] = &fstest.MapFile{Data: b}
	}
	if err := migrate(ctx, s.pool, before, "m"); err != nil {
		t.Fatal(err)
	}
	c := conn(t, url)
	if _, err := c.Exec(ctx, `INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen)
VALUES ('trino', 'q', 'unowned', 'batch', '', now(), now())`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var sender string
	if err := c.QueryRow(ctx, "SELECT sender FROM jobs").Scan(&sender); err != nil || sender != "" {
		t.Fatalf("sender %q, %v; want none", sender, err)
	}
	for _, from := range []string{"", "https://issuer.internal system:serviceaccount:trino:relay"} {
		_, err := s.Record(ctx, store.Record{Key: "k", ReceivedAt: time.Now(), Time: time.Now(), Sender: from, Listed: true, Team: "team-sales",
			Raw: []byte("{}"), Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "trino", Name: "q"}}})
		if !errors.Is(err, store.ErrClaimed) {
			t.Errorf("sender %q: %v, want ErrClaimed", from, err)
		}
	}
}

// An intake of the previous version records events while this one migrates.
// An event that has written its edges and goes on to its run neither fails
// nor makes the migration fail.
func TestMigratingWhileAnEventIsRecorded(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, newDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_job_kind_at.sql", "0003_run_engine_id.sql", "0004_job_sender.sql"} {
		b, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		before["m/"+name] = &fstest.MapFile{Data: b}
	}
	if err := migrate(ctx, s.pool, before, "m"); err != nil {
		t.Fatal(err)
	}
	tx := begin(t, s)
	exec(t, tx, "INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen) VALUES ('ns', 'a', 't', 'batch', '', now(), now())")
	exec(t, tx, "INSERT INTO datasets VALUES ('ns', 'a', 't', false, now(), now())")
	exec(t, tx, "INSERT INTO edges VALUES ('ns', 'a', 'ns', 'a', 'writes', now(), now())")
	migrated := make(chan error, 1)
	go func() { migrated <- s.Migrate(ctx) }()
	waiting(t, s, 1)
	if _, err := tx.Exec(ctx, "INSERT INTO runs (id, job_namespace, job_name, started_at) VALUES ($1, 'ns', 'a', now())", storetest.RunID(1)); err != nil {
		t.Errorf("the event: %v", err)
		_ = tx.Rollback(ctx)
	} else {
		commit(t, tx)
	}
	if err := <-migrated; err != nil {
		t.Errorf("the migration: %v", err)
	}
	if got := versions(t, conn(t, s.pool.Config().ConnString())); !slices.Equal(got, applied) {
		t.Errorf("versions %v, want %v", got, applied)
	}
}

// migrateTo migrates to version last.
func migrateTo(t *testing.T, s *Store, last int) {
	t.Helper()
	ms, err := load(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, m := range ms[:last] {
		files[fmt.Sprintf("m/%04d_%s.sql", m.version, m.name)] = &fstest.MapFile{Data: []byte(m.sql)}
	}
	if err := migrate(context.Background(), s.pool, files, "m"); err != nil {
		t.Fatal(err)
	}
}

// runRows is every run as text, by ID, without the named columns.
func runRows(t *testing.T, s *Store, without ...string) map[string]string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), "SELECT id::text, (to_jsonb(r) - $1::text[])::text FROM runs r", append([]string{}, without...))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	var id, row string
	if _, err := pgx.ForEachRow(rows, []any{&id, &row}, func() error { out[id] = row; return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// A run recorded by its ID alone keeps every value, and its parent gains the
// job of the run of that ID, whichever of the two came first.
func TestARunRecordedBeforeItsJobWasPartOfItsKey(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, newDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	migrateTo(t, s, 7)
	c := conn(t, s.pool.Config().ConnString())
	if _, err := c.Exec(ctx, `INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen)
SELECT 'ns', n, 'team-sales', 'batch', '', now(), now() FROM unnest(ARRAY['above', 'below']) n`); err != nil {
		t.Fatal(err)
	}
	id := func(n int) string { return fmt.Sprintf("01970000-0000-7000-8000-%012x", n) }
	parents := []struct {
		run         int
		job, parent string
		// want is the job the parent gains.
		want string
	}{
		{2, "below", id(1), "above"}, // recorded before its parent
		{1, "above", "", ""},
		{3, "below", id(1), "above"},
		{0xa4, "below", id(0xa4), "below"}, // its own parent
		{5, "below", id(9), ""},            // recorded nowhere
		{6, "below", "not-a-run", ""},
		{7, "below", strings.ToUpper(id(0xa4)), ""},
		{8, "below", id(3), "below"},
	}
	for i, p := range parents {
		if _, err := c.Exec(ctx, `INSERT INTO runs (id, job_namespace, job_name, parent, parent_at, started_at, ended_at, outcome, error, nominal_start, nominal_at, output_rows, engine_id, engine_at)
VALUES ($1, 'ns', $2, $3, CASE WHEN $3 <> '' THEN $4::timestamptz END, $4, $4::timestamptz + interval '1 minute', 'fail', 'error ' || $5::int, $4, $4, $5, 'engine', $4)`,
			id(p.run), p.job, p.parent, storetest.At(1, 2, i, 0), i); err != nil {
			t.Fatal(err)
		}
	}
	before := runRows(t, s)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if after := runRows(t, s, "parent_namespace", "parent_name"); len(after) != len(parents) || !maps.Equal(after, before) {
		t.Errorf("runs changed:\n got %v\nwant %v", after, before)
	}
	byID := func(job string) map[string]store.Run {
		t.Helper()
		rs, err := s.Runs(ctx, hop(job), 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]store.Run{}
		for _, r := range rs {
			out[r.ID] = r
		}
		return out
	}
	for _, p := range parents {
		want := lineage.Ref{}
		if p.want != "" {
			want = hop(p.want)
		}
		if got := byID(p.job)[id(p.run)]; got.Parent != p.parent || got.ParentJob != want {
			t.Errorf("run %x has the parent %q of %q, want %q of %q", p.run, got.Parent, got.ParentJob, p.parent, want)
		}
	}

	// Another job records run 1, and run 5 names its parent again, with its job.
	other := event("other", 1, lineage.Start)
	record(t, s, other)
	above := event("above", 9, lineage.Fail)
	above.Run.Error = "no space left"
	record(t, s, above)
	again := event("below", 5, lineage.Other)
	again.Key, again.Time = "again", storetest.At(2, 0, 0, 0)
	again.Run.Parent, again.Run.ParentJob = id(9), hop("above")
	record(t, s, again)
	if len(byID("other")) != 1 || len(byID("above")) != 2 {
		t.Errorf("runs of other %v, and of above %v", byID("other"), byID("above"))
	}
	if got := byID("below")[id(5)]; got.ParentJob != hop("above") {
		t.Errorf("run 5 has the parent %q of %q", got.Parent, got.ParentJob)
	}
}

// recordOld records run n of job as the version before did, by its ID alone.
func recordOld(t *testing.T, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, n int, job, parent string) {
	t.Helper()
	exec(t, q, `INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen)
VALUES ('ns', $1, 'team-sales', 'batch', '', now(), now()) ON CONFLICT DO NOTHING`, job)
	exec(t, q, "INSERT INTO runs (id, job_namespace, job_name, parent) VALUES ($1, 'ns', $2, $3) ON CONFLICT (id) DO NOTHING", storetest.RunID(n), job, parent)
}

// Parents gain their jobs before the table is locked to change its key, and
// so does the parent of a run that an intake of the version before records
// after that, even in a transaction still open when the last migration
// starts.
func TestARunRecordedWhileParentsAreFilledIn(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, newDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	filled := func(job string) bool {
		t.Helper()
		var name string
		if err := s.pool.QueryRow(ctx, "SELECT parent_name FROM runs WHERE job_name = $1", job).Scan(&name); err != nil {
			t.Fatal(err)
		}
		return name == "above"
	}
	c := conn(t, s.pool.Config().ConnString())
	migrateTo(t, s, 8)
	recordOld(t, c, 1, "above", "")
	recordOld(t, c, 2, "early", storetest.RunID(1))
	migrateTo(t, s, 9)
	if !filled("early") {
		t.Error("the parents recorded before are not filled in by a migration of its own")
	}
	recordOld(t, c, 3, "between", storetest.RunID(1))
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recordOld(t, tx, 4, "open", storetest.RunID(1))
	done := make(chan error, 1)
	go func() { done <- s.Migrate(ctx) }()
	waiting(t, s, 1)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"early", "between", "open"} {
		if !filled(job) {
			t.Errorf("the parent of the run of %s has no job", job)
		}
	}
}

func TestMigrationFilesAreNumberedInOrder(t *testing.T) {
	for _, tc := range []fstest.MapFS{
		{"m/0002_x.sql": {}},
		{"m/0001_x.sql": {}, "m/0001_y.sql": {}},
		{"m/1_x.sql": {}},
		{"m/0001_x.txt": {}},
	} {
		if _, err := load(tc, "m"); err == nil {
			t.Errorf("%v accepted", tc)
		}
	}
}
