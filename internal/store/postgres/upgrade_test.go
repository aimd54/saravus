// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"fmt"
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

// release gives this binary's migrations up to last, then more, as another
// release would have them.
func release(t *testing.T, last int, more ...string) fstest.MapFS {
	t.Helper()
	ms, err := load(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, m := range ms[:last] {
		files[fmt.Sprintf("m/%04d_%s.sql", m.version, m.name)] = &fstest.MapFile{Data: []byte(m.sql)}
	}
	for i, sql := range more {
		files[fmt.Sprintf("m/%04d_later%d.sql", last+1+i, i+1)] = &fstest.MapFile{Data: []byte(sql)}
	}
	return files
}

func unmigrated(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), newDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// A database at migration 10 whose table of migrations has no needs: each of
// those migrations then needs itself, and later ones say what they need.
func TestADatabaseFromBeforeNeedsWereRecorded(t *testing.T) {
	ctx, s := context.Background(), unmigrated(t)
	const before = 10
	files := release(t, before)
	ms, err := load(files, "m")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, s.pool, `CREATE TABLE schema_migrations (
  version    integer     PRIMARY KEY,
  name       text        NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
)`)
	for _, m := range ms {
		exec(t, s.pool, m.sql)
		exec(t, s.pool, "INSERT INTO schema_migrations (version, name) VALUES ($1, $2)", m.version, m.name)
	}
	const job = "INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen) VALUES ('ns', $1, 't', 'batch', '', now(), now())"
	exec(t, s.pool, job, "daily")
	stamps := func() []string {
		t.Helper()
		rows, err := s.pool.Query(ctx, "SELECT version || ' ' || name || ' ' || applied_at FROM schema_migrations WHERE version <= $1 ORDER BY version", before)
		if err != nil {
			t.Fatal(err)
		}
		vs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	old := stamps()
	for range 2 {
		if err := migrate(ctx, s.pool, files, "m"); err != nil {
			t.Fatal(err)
		}
	}
	if now := stamps(); len(now) != before || !slices.Equal(now, old) {
		t.Errorf("migrations were applied again: %v, before %v", now, old)
	}
	if err := migrate(ctx, s.pool, release(t, before-1), "m"); err == nil || !strings.Contains(err.Error(), "would have to know 10") {
		t.Errorf("a binary that knows 9 migrations: %v", err)
	}

	next := "-- migrate: needs 10\nALTER TABLE jobs ADD COLUMN note text NOT NULL DEFAULT '';"
	if err := migrate(ctx, s.pool, release(t, before, next), "m"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, s.pool, files, "m"); err != nil {
		t.Errorf("the release before, on a schema that allows it: %v", err)
	}
	exec(t, s.pool, job, "weekly")
	if err := migrate(ctx, s.pool, release(t, before-1), "m"); err == nil || !strings.Contains(err.Error(), "newer than this binary") {
		t.Errorf("a binary that knows 9 migrations, on a newer schema: %v", err)
	}
	if err := migrate(ctx, s.pool, release(t, before, next, "-- migrate: needs 11\nSELECT 1;"), "m"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, s.pool, files, "m"); err == nil || !strings.Contains(err.Error(), "at migration 12 (later2), newer than this binary, which knows 10 and would have to know 11") {
		t.Errorf("two releases back: %v", err)
	}
}

// last is the newest migration of this binary, and later names one that
// release adds.
var last = len(applied)

func later(n int) string { return fmt.Sprintf("%d later%d", last+n, n) }

const byTeam = "-- migrate: needs 10\n-- migrate: no transaction\nCREATE INDEX CONCURRENTLY jobs_by_team ON jobs (team);"

// state says what became of an index: missing, invalid or valid.
func state(t *testing.T, s *Store, index string) string {
	t.Helper()
	var valid bool
	err := s.pool.QueryRow(context.Background(), "SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1)", index).Scan(&valid)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "missing"
	case err != nil:
		t.Fatal(err)
	case valid:
		return "valid"
	}
	return "invalid"
}

func within(t *testing.T, what string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("%s has not ended", what)
	}
}

// An index is built while events are recorded and while another process
// waits to migrate. Each ends well.
func TestAnIndexIsBuiltWhileAnotherProcessWaitsToMigrate(t *testing.T) {
	ctx, s := context.Background(), unmigrated(t)
	migrateTo(t, s, last)
	files := release(t, last, byTeam)
	tx := begin(t, s)
	exec(t, tx, "LOCK TABLE jobs IN ROW EXCLUSIVE MODE")
	run := func() <-chan error {
		done := make(chan error, 1)
		go func() { done <- migrate(ctx, s.pool, files, "m") }()
		return done
	}
	builds := run()
	waiting(t, s, 1) // for tx to end
	waits := run()
	time.Sleep(3 * lockPoll)
	mustRecord(t, s, event("daily", 1, lineage.Start))
	select {
	case err := <-waits:
		t.Fatalf("the second process did not wait: %v", err)
	default:
	}
	commit(t, tx)
	within(t, "the process that builds", builds)
	within(t, "the process that waits", waits)
	if got := state(t, s, "jobs_by_team"); got != "valid" {
		t.Errorf("the index is %s", got)
	}
	if got, want := versions(t, conn(t, s.pool.Config().ConnString())), append(slices.Clone(applied), later(1)); !slices.Equal(got, want) {
		t.Errorf("versions %v, want %v", got, want)
	}
}

// A build that fails leaves an invalid index, which the next try replaces.
func TestAFailedIndexBuildIsTriedAgain(t *testing.T) {
	ctx, s := context.Background(), unmigrated(t)
	migrateTo(t, s, last)
	files := release(t, last, "-- migrate: needs 10\n-- migrate: no transaction\nCREATE UNIQUE INDEX CONCURRENTLY jobs_once ON jobs (team);")
	mustRecord(t, s, event("a", 1, lineage.Start), event("b", 2, lineage.Start))
	for range 2 {
		var pg *pgconn.PgError
		if err := migrate(ctx, s.pool, files, "m"); !errors.As(err, &pg) || pg.Code != "23505" {
			t.Fatalf("a unique index over two equal rows: %v", err)
		}
		if got := state(t, s, "jobs_once"); got != "invalid" {
			t.Fatalf("after a failed build the index is %s", got)
		}
		if n := len(versions(t, conn(t, s.pool.Config().ConnString()))); n != last {
			t.Fatalf("%d migrations recorded, want %d", n, last)
		}
	}
	exec(t, s.pool, "DELETE FROM jobs")
	if err := migrate(ctx, s.pool, files, "m"); err != nil {
		t.Fatal(err)
	}
	if got := state(t, s, "jobs_once"); got != "valid" {
		t.Errorf("the index is %s", got)
	}
}

// Postgres can finish an index after its process has died, before the
// migration is recorded. The index is kept.
func TestAnIndexFinishedWithoutItsProcessIsKept(t *testing.T) {
	ctx, s := context.Background(), unmigrated(t)
	migrateTo(t, s, last)
	exec(t, s.pool, "CREATE INDEX CONCURRENTLY jobs_by_team ON jobs (team)")
	oid := func() (n uint32) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, "SELECT 'jobs_by_team'::regclass::oid").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := oid()
	if err := migrate(ctx, s.pool, release(t, last, byTeam), "m"); err != nil {
		t.Fatal(err)
	}
	if after := oid(); after != before {
		t.Errorf("the index was built again: %d, before %d", after, before)
	}
	if n := len(versions(t, conn(t, s.pool.Config().ConnString()))); n != last+1 {
		t.Errorf("%d migrations recorded, want %d", n, last+1)
	}
}

// Processes that start together, with an index to build, apply each
// migration once.
func TestManyProcessesMigrateTogether(t *testing.T) {
	url := newDB(t)
	files := release(t, last, byTeam, "-- migrate: needs 10\nCREATE TABLE once (a integer);")
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			s, err := Open(context.Background(), url)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			if err := migrate(context.Background(), s.pool, files, "m"); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	s := opened(t, url)
	if got, want := versions(t, conn(t, url)), append(slices.Clone(applied), later(1), later(2)); !slices.Equal(got, want) {
		t.Errorf("versions %v, want %v", got, want)
	}
	if got := state(t, s, "jobs_by_team"); got != "valid" {
		t.Errorf("the index is %s", got)
	}
}

func opened(t *testing.T, url string) *Store {
	t.Helper()
	s, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// refusal says why a file may not be migrated to, on a database at the
// migration before it; empty when it may. An event being recorded holds rows
// of several tables, so a migration that holds one table and waits for
// another can deadlock with it. The parts of a table count as that table. An
// index that is already there would be taken for the one a file builds.
func refusal(t *testing.T, s *Store, m migration) string {
	t.Helper()
	ctx := context.Background()
	if m.index != "" {
		if got := state(t, s, m.index); got != "missing" {
			return "builds an index of a name in use"
		}
		return ""
	}
	tables := map[uint32]string{}
	rows, err := s.pool.Query(ctx, `SELECT oid, coalesce(pg_partition_root(oid), oid)::regclass::text FROM pg_class
WHERE relkind IN ('r', 'p') AND relnamespace = current_schema()::regnamespace AND relname <> 'schema_migrations'`)
	if err != nil {
		t.Fatal(err)
	}
	var oid uint32
	var name string
	if _, err := pgx.ForEachRow(rows, []any{&oid, &name}, func() error { tables[oid] = name; return nil }); err != nil {
		t.Fatal(err)
	}
	tx := begin(t, s)
	defer func() { _ = tx.Rollback(ctx) }()
	exec(t, tx, m.sql)
	rows, err = tx.Query(ctx, `SELECT relation FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'relation' AND mode <> 'AccessShareLock'`)
	if err != nil {
		t.Fatal(err)
	}
	var locked []string
	if _, err := pgx.ForEachRow(rows, []any{&oid}, func() error {
		if name, ok := tables[oid]; ok && !slices.Contains(locked, name) {
			locked = append(locked, name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(locked) > 1 {
		slices.Sort(locked)
		return "locks " + strings.Join(locked, " and ")
	}
	return ""
}

func TestEachMigrationLocksOneExistingTableAtMost(t *testing.T) {
	s := unmigrated(t)
	ms, err := load(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range ms {
		if why := refusal(t, s, m); why != "" {
			t.Errorf("%04d_%s %s: split it", m.version, m.name, why)
		}
		migrateTo(t, s, i+1)
	}
	for sql, want := range map[string]string{
		"ALTER TABLE jobs ADD COLUMN a text; ALTER TABLE runs ADD COLUMN a text;":                     "locks jobs and runs",
		"CREATE INDEX a ON edges (last_seen); DELETE FROM datasets;":                                  "locks datasets and edges",
		"UPDATE runs SET error = ''; LOCK TABLE jobs IN SHARE MODE;":                                  "locks jobs and runs",
		"ALTER TABLE changes ADD COLUMN a text; DROP TABLE raw_events;":                               "locks changes and raw_events",
		"CREATE TABLE a (n text, m text, FOREIGN KEY (n, m) REFERENCES jobs); DROP TABLE raw_events;": "locks jobs and raw_events",
		"ALTER TABLE changes ADD COLUMN a text;":                                                      "",
		"UPDATE runs SET error = j.team FROM jobs j;":                                                 "",
		"CREATE TABLE a (n text); CREATE TABLE b (n text); ALTER TABLE jobs ADD COLUMN a text;":       "",
	} {
		if got := refusal(t, s, migration{sql: sql}); got != want {
			t.Errorf("%s: %q, want %q", sql, got, want)
		}
	}
	if got := refusal(t, s, migration{index: "runs_by_parent"}); got == "" {
		t.Error("a file may build an index whose name is in use")
	}
}

// An event that Postgres ends to undo a deadlock is recorded by another try.
func TestAnEventIsTriedAgainAfterADeadlock(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	mustRecord(t, s, reading("known", "daily", storetest.At(1, 0, 0, 0), nil, refs("a", "b")...))
	tx := begin(t, s)
	exec(t, tx, "SET LOCAL deadlock_timeout = '1min'")
	exec(t, tx, "UPDATE datasets SET topic = topic WHERE name = 'b'")
	recorded := make(chan error, 1)
	go func() {
		ok, err := s.Record(ctx, reading("new", "daily", storetest.At(2, 0, 0, 0), nil, refs("a", "b")...))
		if err == nil && !ok {
			err = errors.New("taken for a repeat")
		}
		recorded <- err
	}()
	waiting(t, s, 1) // the event has a and waits for b
	exec(t, tx, "UPDATE datasets SET topic = topic WHERE name = 'a'")
	var ended int64
	for range 100 {
		if err := s.pool.QueryRow(ctx, "SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&ended); err != nil {
			t.Fatal(err)
		}
		if ended > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	commit(t, tx)
	within(t, "the event", recorded)
	if ended != 1 {
		t.Errorf("%d deadlocks, want 1", ended)
	}
	if ok, err := s.Record(ctx, store.Record{Key: "new", ReceivedAt: time.Now(), Time: time.Now(), Sender: "s", Team: "team-sales", Raw: []byte("{}")}); err != nil || ok {
		t.Errorf("the event is not there: %v, %v", ok, err)
	}
}
