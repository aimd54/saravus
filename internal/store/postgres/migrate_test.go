// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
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
var applied = []string{"1 init", "2 job_kind_at", "3 run_engine_id", "4 job_sender", "5 changes", "6 edges_by_dataset", "7 runs_by_parent"}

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
	r := event("a", 1, lineage.Start)
	if err := applyRun(ctx, tx, r.Job.Ref, *r.Run, r.Time); err != nil {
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
