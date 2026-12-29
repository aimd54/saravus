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
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/merge"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
)

func hop(name string) lineage.Ref { return lineage.Ref{Namespace: "ns", Name: name} }

// event is a run event of a job that writes the table named after it.
func event(job string, run int, typ lineage.Type) store.Record {
	at := storetest.At(1, 0, 0, 0)
	return store.Record{Key: fmt.Sprint(job, run, typ), ReceivedAt: at, Time: at, Sender: "s", Team: "team-sales", Raw: []byte("{}"),
		Job: &store.JobClaim{Ref: hop(job), Kind: store.Batch}, Datasets: []store.Dataset{{Ref: hop(job), Team: "team-sales"}},
		Edges: []store.EdgeClaim{{Dataset: hop(job), Access: store.Writes}}, Run: &store.RunUpdate{ID: storetest.RunID(run), Type: typ}}
}

func record(t *testing.T, s *Store, r store.Record) {
	t.Helper()
	if ok, err := s.Record(context.Background(), r); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// read returns the names of the changed hops, each as kind:name, in order.
func read(t *testing.T, s *Store, since store.Cursor) ([]string, store.Cursor, bool) {
	t.Helper()
	hops, next, whole, err := s.Changed(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(hops, store.CompareHops)
	names := []string{}
	for _, h := range hops {
		names = append(names, string(h.Kind)+":"+h.Name)
	}
	return names, next, whole
}

func wantRead(t *testing.T, s *Store, what string, since store.Cursor, want ...string) store.Cursor {
	t.Helper()
	got, next, whole := read(t, s, since)
	if whole || !slices.Equal(got, want) {
		t.Fatalf("%s: %v, whole %v; want %v", what, got, whole, want)
	}
	return next
}

func exec(t *testing.T, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, sql string, args ...any) {
	t.Helper()
	if _, err := q.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func begin(t *testing.T, s *Store) pgx.Tx {
	t.Helper()
	tx, err := s.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func commit(t *testing.T, tx pgx.Tx) {
	t.Helper()
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// waiting returns once this many sessions of s's database wait for a lock.
func waiting(t *testing.T, s *Store, sessions int) {
	t.Helper()
	for range 200 {
		var n int
		if err := s.pool.QueryRow(context.Background(),
			"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == sessions {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("not %d sessions waiting for a lock", sessions)
}

// An event that began first and commits last is read after the others, by
// a reader that is another process.
func TestATransactionThatCommitsLateIsRead(t *testing.T) {
	url := newDB(t)
	s, web := open(t, url), open(t, url)
	defer s.Close()
	defer web.Close()
	record(t, s, event("late", 1, lineage.Start))
	_, at, _ := read(t, web, "")
	tx := begin(t, s)
	exec(t, tx, "SELECT 1 FROM datasets WHERE name = 'late' FOR UPDATE")
	done := make(chan error, 1)
	complete := event("late", 1, lineage.Complete)
	complete.Time = complete.Time.Add(time.Minute)
	go func() {
		_, err := s.Record(context.Background(), complete)
		done <- err
	}()
	waiting(t, s, 1)
	record(t, s, event("early", 2, lineage.Start))
	at = wantRead(t, web, "while the first waits", at, "dataset:early", "job:early")
	at = wantRead(t, web, "while it still waits", at)
	commit(t, tx)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	at = wantRead(t, web, "once it has committed", at, "dataset:late", "job:late")
	wantRead(t, web, "read already", at)
}

// A run is recorded, and read, below one that is changing: neither event
// sees the other. The job below is read again once the run above commits.
func TestARunRecordedBelowOneThatIsChanging(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	record(t, s, event("above", 1, lineage.Start))
	_, at, _ := read(t, s, "")
	failed := event("above", 1, lineage.Fail)
	failed.Run.Error = "no space left"
	tx := begin(t, s)
	b := &pgx.Batch{}
	rows := merge.New()
	rows.Apply(failed)
	writeRuns(b, rows)
	note(b, []store.Record{failed})
	if err := tx.SendBatch(context.Background(), b).Close(); err != nil {
		t.Fatal(err)
	}
	below := event("below", 2, lineage.Fail)
	below.Run.Parent, below.Run.ParentJob = storetest.RunID(1), hop("above")
	record(t, s, below)
	at = wantRead(t, s, "the run below", at, "dataset:below", "job:below")
	commit(t, tx)
	wantRead(t, s, "the run above", at, "dataset:above", "job:above", "job:below")
	h, err := s.Hops(context.Background(), []store.HopRef{{Kind: store.JobHop, Ref: hop("below")}}, 1)
	if err != nil || h.Runs[hop("below")][0].Reason != "no space left" {
		t.Fatalf("the run below reads %+v, %v", h.Runs, err)
	}
}

func parts(t *testing.T, s *Store) string {
	t.Helper()
	var got string
	if err := s.pool.QueryRow(context.Background(), `SELECT
  (SELECT string_agg(relname, ' ' ORDER BY relname) FROM pg_inherits JOIN pg_class ON oid = inhrelid WHERE inhparent = 'changes'::regclass) || ' | ' ||
  (SELECT string_agg(part || CASE WHEN dropped THEN ' dropped' WHEN closed_by IS NULL THEN ' open' ELSE ' closed' END, ', ' ORDER BY part) FROM change_parts)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

func rotate(t *testing.T, s *Store, want string) {
	t.Helper()
	if err := s.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := parts(t, s); got != want {
		t.Fatalf("parts %q, want %q", got, want)
	}
}

func TestPartsAreClosedAndDroppedByAge(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	_, first, _ := read(t, s, "")
	age := func(part int, column, by string) {
		t.Helper()
		exec(t, s.pool, "UPDATE change_parts SET "+column+" = now() - $1::text::interval WHERE part = $2", by, part)
	}
	age(1, "opened_at", "6 minutes")
	rotate(t, s, "changes_1 | 1 open") // it has no row
	record(t, s, event("a", 1, lineage.Start))
	age(1, "opened_at", "4 minutes")
	rotate(t, s, "changes_1 | 1 open")
	age(1, "opened_at", "6 minutes")
	rotate(t, s, "changes_1 changes_2 | 1 closed, 2 open")
	record(t, s, event("b", 2, lineage.Start))
	second := wantRead(t, s, "two parts", first, "dataset:a", "dataset:b", "job:a", "job:b")
	age(1, "closed_at", "59 minutes")
	rotate(t, s, "changes_1 changes_2 | 1 closed, 2 open")
	age(1, "closed_at", "61 minutes")
	rotate(t, s, "changes_2 | 1 dropped, 2 open")
	if got, next, whole := read(t, s, first); !whole || len(got) != 0 || next == "" {
		t.Fatalf("a reader older than the list: %v, whole %v", got, whole)
	}
	second = wantRead(t, s, "a reader that had read the dropped part", second)
	age(2, "opened_at", "6 minutes")
	rotate(t, s, "changes_2 changes_3 | 1 dropped, 2 closed, 3 open")
	second = wantRead(t, s, "a reader after the second part was closed", second)
	age(2, "closed_at", "61 minutes")
	rotate(t, s, "changes_3 | 2 dropped, 3 open")
	wantRead(t, s, "a reader that had read every dropped part", second)
}

func TestPartsAreClosedAndDroppedByRows(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	s.limits.partRows, s.limits.keepRows = 4, 8
	at := map[int]store.Cursor{}
	for i := 1; i <= 4; i++ {
		_, at[i], _ = read(t, s, "")
		for run := range 2 { // two rows each
			record(t, s, event(fmt.Sprint(i), 10*i+run, lineage.Start))
		}
		want := map[int]string{
			1: "changes_1 changes_2 | 1 closed, 2 open",
			2: "changes_1 changes_2 changes_3 | 1 closed, 2 closed, 3 open",
			// Twelve rows, with the four of the part being closed.
			3: "changes_2 changes_3 changes_4 | 1 dropped, 2 closed, 3 closed, 4 open",
			4: "changes_3 changes_4 changes_5 | 2 dropped, 3 closed, 4 closed, 5 open",
		}
		rotate(t, s, want[i])
	}
	if _, _, whole := read(t, s, at[2]); !whole {
		t.Error("a reader whose rows are dropped is not told so")
	}
	wantRead(t, s, "a reader whose rows are kept", at[3], "dataset:3", "dataset:4", "job:3", "job:4")
}

func TestAReaderFarBehindIsWhole(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	s.limits.unseen = 4
	_, at, _ := read(t, s, "")
	record(t, s, event("a", 1, lineage.Start))
	record(t, s, event("b", 2, lineage.Start))
	wantRead(t, s, "four rows", at, "dataset:a", "dataset:b", "job:a", "job:b")
	record(t, s, event("c", 3, lineage.Start))
	if got, _, whole := read(t, s, at); !whole {
		t.Errorf("six rows: %v, want whole", got)
	}
}

// A reader is told to read everything, and nothing else, when the runs below
// the changed ones are more than it may climb down through.
func TestTooManyRunsBelowAChangeIsWhole(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	record(t, s, event("above", 0, lineage.Start))
	for i := range 4 {
		r := event(fmt.Sprintf("below%d", i), 1, lineage.Start)
		r.Run.Parent, r.Run.ParentJob = storetest.RunID(0), hop("above")
		record(t, s, r)
	}
	_, at, _ := read(t, s, "")
	record(t, s, event("above", 0, lineage.Complete))
	for limit, want := range map[int64]bool{4: true, 5: false} {
		s.limits.below = limit
		if got, next, whole := read(t, s, at); whole != want || next == at || (len(got) == 0) != want {
			t.Errorf("with one changed run, four below it and room for %d: read %v, whole %v; want whole %v", limit, got, whole, want)
		}
	}
}

// Whatever happens between the reader's lock and its snapshot, a part
// dropped meanwhile is not missed in silence.
func TestAPartDroppedDuringARead(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	_, at, _ := read(t, s, "")
	record(t, s, event("a", 1, lineage.Start))
	s.limits.partAge = 0
	rotate(t, s, "changes_1 changes_2 | 1 closed, 2 open")
	tx := begin(t, s)
	exec(t, tx, "LOCK TABLE changes IN ACCESS EXCLUSIVE MODE")
	type answer struct {
		hops  []store.HopRef
		whole bool
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		hops, _, whole, err := s.Changed(context.Background(), at)
		done <- answer{hops, whole, err}
	}()
	waiting(t, s, 1)
	exec(t, tx, "DROP TABLE changes_1")
	exec(t, tx, "UPDATE change_parts SET dropped = true WHERE part = 1")
	commit(t, tx)
	if a := <-done; a.err != nil || !a.whole {
		t.Fatalf("%v, whole %v, %v; want whole", a.hops, a.whole, a.err)
	}
}

// Two processes that find the same part full close it once.
func TestTwoProcessesRotateOnce(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	s.limits.partAge = 0
	record(t, s, event("a", 1, lineage.Start))
	tx := begin(t, s)
	exec(t, tx, "LOCK TABLE changes IN ACCESS EXCLUSIVE MODE")
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.Rotate(context.Background()) }()
	}
	waiting(t, s, 2)
	commit(t, tx)
	if err := errors.Join(<-done, <-done); err != nil {
		t.Fatal(err)
	}
	if got, want := parts(t, s), "changes_1 changes_2 | 1 closed, 2 open"; got != want {
		t.Fatalf("parts %q, want %q", got, want)
	}
}

// Writers, a reader and rotations at once: no event fails, and the reader
// hears of each.
func TestRotatingLosesNothing(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	s.limits.partRows, s.limits.lockWait = 1, 5*time.Second
	const writers, events = 6, 40
	_, at, _ := read(t, s, "")
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range events {
				if _, err := s.Record(context.Background(), event(fmt.Sprintf("w%d-%d", w, i), 1000*w+i, lineage.Start)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	written := make(chan struct{})
	go func() { wg.Wait(); close(written) }()
	seen := map[string]bool{}
	for last := false; !last; {
		select {
		case <-written:
			last = true
		default:
		}
		if err := s.Rotate(context.Background()); err != nil {
			t.Fatal(err)
		}
		names, next, whole := read(t, s, at)
		if whole {
			t.Fatal("whole, with no part dropped")
		}
		at = next
		for _, n := range names {
			if seen[n] {
				t.Errorf("%s read twice", n)
			}
			seen[n] = true
		}
	}
	if len(seen) != 2*writers*events {
		t.Errorf("%d hops read, want %d", len(seen), 2*writers*events)
	}
	if n := strings.Count(parts(t, s), "closed"); n < 5 {
		t.Errorf("%d parts closed: too few to test anything", n)
	}
}

func TestAnotherDatabasesCursorIsWhole(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	record(t, s, event("a", 1, lineage.Start))
	_, at, _ := read(t, s, "")
	wantRead(t, s, "its own", at)
	database, snapshot, _ := strings.Cut(string(at), " ")
	id := strings.Split(database, ":")
	for i, name := range []string{"system", "timeline", "database", "table"} {
		other := slices.Clone(id)
		other[i] += "1"
		if _, _, whole := read(t, s, store.Cursor(strings.Join(other, ":")+" "+snapshot)); !whole {
			t.Errorf("another %s: not whole", name)
		}
	}
	// As after a restore that lost the last transactions.
	if _, _, whole := read(t, s, store.Cursor(database+" 900000000:900000000:")); !whole {
		t.Error("ahead of the database: not whole")
	}
	s.Close()

	// A copy holds the same rows and the same table.
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	name := cfg.Database + "_copy"
	admin := pgtest.Admin(t)
	exec(t, admin, "CREATE DATABASE "+name+" TEMPLATE "+cfg.Database)
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })
	c := open(t, strings.Replace(url, cfg.Database, name, 1))
	defer c.Close()
	if _, _, whole := read(t, c, at); !whole {
		t.Error("a copy of the database: not whole")
	}
}

// A dump restored on another server brings transaction IDs that server has
// not reached. They are no news to a reader that started after the restore.
func TestRowsFromADumpAreNoNews(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	exec(t, s.pool, "INSERT INTO changes (part, xid, kind, namespace, name) VALUES (1, '900000000', 'job', 'ns', 'old')")
	exec(t, s.pool, "UPDATE change_parts SET part = 2")
	exec(t, s.pool, "INSERT INTO change_parts (part, closed_at, closed_by, row_count, dropped) VALUES (1, now(), '900000000', 1, true)")
	exec(t, s.pool, "CREATE TABLE changes_2 PARTITION OF changes FOR VALUES IN (2)")
	_, at, _ := read(t, s, "")
	at = wantRead(t, s, "nothing recorded", at)
	record(t, s, event("a", 1, lineage.Start))
	wantRead(t, s, "one event", at, "dataset:a", "job:a")
}

// Without an open part an event fails rather than being recorded untold.
func TestAnEventThatCannotBeNotedIsNotRecorded(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	exec(t, s.pool, "DELETE FROM change_parts")
	if ok, err := s.Record(context.Background(), event("a", 1, lineage.Start)); ok || err == nil {
		t.Fatalf("%v, %v; want an error", ok, err)
	}
	if g, err := s.Graph(context.Background()); err != nil || len(g.Jobs) != 0 {
		t.Fatalf("recorded %+v, %v", g.Jobs, err)
	}
}
