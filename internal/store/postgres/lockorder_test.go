// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// reading is a job's event at a time, that reads the named datasets.
func reading(key, job string, at time.Time, run *store.RunUpdate, datasets ...lineage.Ref) store.Record {
	r := store.Record{Key: key, ReceivedAt: at, Time: at, Sender: "s", Team: "team-sales", Raw: []byte("{}"),
		Job: &store.JobClaim{Ref: hop(job), Kind: store.Batch}, Run: run}
	for _, d := range datasets {
		r.Datasets = append(r.Datasets, store.Dataset{Ref: d, Team: "team-sales"})
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d, Access: store.Reads})
	}
	return r
}

func refs(names ...string) (out []lineage.Ref) {
	for _, n := range names {
		out = append(out, hop(n))
	}
	return out
}

// hold locks rows in a transaction of its own until the function it returns
// is called.
func hold(t *testing.T, s *Store, sql string, args ...any) (release func()) {
	t.Helper()
	tx := begin(t, s)
	tag, err := tx.Exec(context.Background(), sql, args...)
	if err != nil || tag.RowsAffected() == 0 {
		t.Fatalf("holding %s: %d rows, %v", sql, tag.RowsAffected(), err)
	}
	return func() {
		if err := tx.Rollback(context.Background()); err != nil {
			t.Error(err)
		}
	}
}

// meet starts each of fs once the one before waits for a lock, then
// releases the rows held, and wants every one of them to succeed.
func meet(t *testing.T, s *Store, release func(), fs ...func() error) {
	t.Helper()
	errs := make(chan error, len(fs))
	for i, f := range fs {
		go func() { errs <- f() }()
		waiting(t, s, i+1)
	}
	release()
	for range fs {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

func recording(s *Store, r store.Record) func() error {
	return func() error {
		_, err := s.Record(context.Background(), r)
		return err
	}
}

func roomy(t *testing.T, settings string) *Store {
	s := open(t, newDB(t)+"&pool_max_conns=8"+settings)
	t.Cleanup(s.Close)
	return s
}

func mustRecord(t *testing.T, s *Store, rs ...store.Record) {
	t.Helper()
	for _, r := range rs {
		if ok, err := s.Record(context.Background(), r); err != nil || !ok {
			t.Fatal(r.Key, ok, err)
		}
	}
}

// Each of two events names a row the other has and, between the two, one
// held here. Were rows locked in the order an event names them, each would
// have its first and wait for the other's.
func TestEventsLockRowsInOneOrder(t *testing.T) {
	before := storetest.At(1, 0, 0, 0)
	at := before.Add(time.Minute)
	renamed, err := alias.Compile([]config.Alias{{Match: "ns/a-first", Namespace: "ns", Name: "z"}})
	if err != nil {
		t.Fatal(err)
	}
	start := func(n int) *store.RunUpdate { return &store.RunUpdate{ID: storetest.RunID(n), Type: lineage.Start} }
	end := func(n int) *store.RunUpdate { return &store.RunUpdate{ID: storetest.RunID(n), Type: lineage.Complete} }
	aliased := []lineage.Ref{renamed.Resolve(hop("a-first")), hop("m2"), hop("b")}
	for _, tc := range []struct {
		name        string
		known       []lineage.Ref
		first, next store.Record
	}{
		{"recorded datasets", refs("a", "b", "m1", "m2"),
			reading("1", "one", at, nil, refs("a", "m1", "b")...), reading("2", "two", at, nil, refs("b", "m2", "a")...)},
		{"new datasets", refs("m1", "m2"),
			reading("1", "one", at, nil, refs("a", "m1", "b")...), reading("2", "two", at, nil, refs("b", "m2", "a")...)},
		{"a dataset named by its alias", refs("b", "z", "m1", "m2"),
			reading("1", "one", at, nil, refs("b", "m1", "z")...), reading("2", "two", at, nil, aliased...)},
		{"two events of one job and one run", refs("a", "b", "m1", "m2"),
			reading("1", "one", at, start(1), refs("a", "m1", "b")...), reading("2", "one", at, end(1), refs("b", "m2", "a")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := roomy(t, "")
			mustRecord(t, s, reading("known", "known", before, nil, tc.known...))
			release := hold(t, s, "SELECT FROM datasets WHERE name IN ('m1', 'm2') FOR UPDATE")
			meet(t, s, release, recording(s, tc.first), recording(s, tc.next))
			events, err := s.Events(context.Background(), 10)
			if err != nil || len(events) != 3 {
				t.Fatalf("%d events recorded, %v; want 3", len(events), err)
			}
		})
	}
}

// An event locks one job and one run, its own. Each of two runs that name
// the other as their parent is recorded while the other's rows are held.
func TestAnEventLocksNoRowOfItsParent(t *testing.T) {
	s := roomy(t, "")
	at := storetest.At(1, 0, 0, 0)
	below := func(key, job string, run int, parentJob string, parent int) store.Record {
		return reading(key, job, at, &store.RunUpdate{ID: storetest.RunID(run), Type: lineage.Start, Parent: storetest.RunID(parent), ParentJob: hop(parentJob)})
	}
	mustRecord(t, s, below("1", "one", 1, "two", 2), below("2", "two", 2, "one", 1))
	for _, tc := range []struct {
		held string
		r    store.Record
	}{{"two", below("3", "one", 1, "two", 2)}, {"one", below("4", "two", 2, "one", 1)}} {
		tc.r.Time = at.Add(time.Second)
		release := hold(t, s, "SELECT FROM jobs j JOIN runs r ON r.job_name = j.name WHERE j.name = $1 FOR UPDATE", tc.held)
		mustRecord(t, s, tc.r)
		release()
	}
}

// Prune deletes the edges and datasets an event names again a year and more later.
// They lie in the table in the reverse of the order the event locks them, and
// so they do in their index: the database's collation has ~ first and Z last.
func TestPruneAndAnEventLockRowsInOneOrder(t *testing.T) {
	first := storetest.At(1, 0, 0, 0)
	later := first.Add(storetest.Keep.Hops + 24*time.Hour)
	names, reversed := refs("Z", "m", "~"), refs("~", "m", "Z")
	for _, tc := range []struct {
		name  string
		job   string
		again []lineage.Ref
		held  string
	}{
		{"edges", "one", names, "SELECT FROM edges WHERE dataset_name = 'm' FOR UPDATE"},
		{"edges named in reverse", "one", reversed, "SELECT FROM edges WHERE dataset_name = 'm' FOR UPDATE"},
		{"datasets", "", names, "SELECT FROM datasets WHERE name = 'm' FOR UPDATE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := newDB(t)
			s := open(t, url+"&pool_max_conns=8")
			for _, d := range reversed {
				r := reading(d.Name, "one", first, nil, d)
				if tc.job == "" {
					r.Job, r.Edges = nil, nil
				}
				mustRecord(t, s, r)
			}
			again := reading("again", "one", later, nil, tc.again...)
			prune := func() error {
				_, err := s.Prune(context.Background(), later, storetest.Keep)
				return err
			}
			release := hold(t, s, tc.held)
			meet(t, s, release, prune, recording(s, again))
			g, err := s.Graph(context.Background())
			if err != nil || len(g.Datasets) != 3 || len(g.Edges) != 3 {
				t.Fatalf("%d datasets and %d edges, %v; want 3 of each", len(g.Datasets), len(g.Edges), err)
			}
			s.Close()
			if n := deadlocks(t, url); n != 0 {
				t.Errorf("Postgres ended %d deadlocks, want none", n)
			}
		})
	}
}

// An event that changes one dataset and only names another locks them in an
// order of its own. Postgres ends the pruning for it, which is done again.
func TestPruneIsTriedAgainAfterADeadlock(t *testing.T) {
	url := newDB(t)
	s := open(t, url+"&pool_max_conns=8")
	at := storetest.At(1, 0, 0, 0)
	for _, name := range []string{"a", "b"} {
		r := reading(name, "", at, nil, hop(name))
		r.Job, r.Edges = nil, nil
		mustRecord(t, s, r)
	}
	tx := begin(t, s)
	exec(t, tx, "SET LOCAL deadlock_timeout = '1min'")
	exec(t, tx, "UPDATE datasets SET topic = topic WHERE name = 'b'")
	pruned := make(chan error, 1)
	var p store.Pruned
	go func() {
		var err error
		p, err = s.Prune(context.Background(), at.Add(storetest.Keep.Hops+time.Hour), storetest.Keep)
		pruned <- err
	}()
	waiting(t, s, 1) // it has a and waits for b
	exec(t, tx, "SELECT FROM datasets WHERE name = 'a' FOR KEY SHARE")
	commit(t, tx)
	within(t, "pruning", pruned)
	if want := (store.Pruned{EventDays: 1, Datasets: 2}); p != want {
		t.Errorf("pruned %+v, want %+v", p, want)
	}
	s.Close()
	if n := deadlocks(t, url); n != 1 {
		t.Errorf("Postgres ended %d deadlocks, want 1", n)
	}
}

// What Prune deletes is noted, hop by hop, and nothing else is. While it
// waits for a row in the middle of its order, an event sees that edge again,
// so the edge and its dataset stay. Dataset b stays too, and loses its edge.
func TestPruneNotesWhatItDeletesInOrder(t *testing.T) {
	s := roomy(t, "")
	at := storetest.At(1, 0, 0, 0)
	alone, seen := reading("3", "", at, nil, hop("alone")), reading("4", "", at.Add(24*time.Hour), nil, hop("b"))
	alone.Job, alone.Edges, seen.Job, seen.Edges = nil, nil, nil, nil
	mustRecord(t, s, reading("1", "one", at, nil, refs("z", "m", "a")...), reading("2", "two", at, nil, refs("b", "a")...), alone, seen)
	_, since, _ := read(t, s, "")
	tx := begin(t, s)
	exec(t, tx, "UPDATE edges SET last_seen = $1 WHERE dataset_name = 'm'", at.Add(24*time.Hour))
	pruned := make(chan error, 1)
	var p store.Pruned
	go func() {
		var err error
		p, err = s.Prune(context.Background(), at.Add(storetest.Keep.Hops+time.Hour), storetest.Keep)
		pruned <- err
	}()
	waiting(t, s, 1)
	commit(t, tx)
	if err := <-pruned; err != nil {
		t.Fatal(err)
	}
	if want := (store.Pruned{EventDays: 2, Edges: 4, Jobs: 1, Datasets: 3}); p != want {
		t.Errorf("pruned %+v, want %+v", p, want)
	}
	wantRead(t, s, "what is gone", since, "dataset:a", "dataset:alone", "dataset:b", "dataset:z", "job:one", "job:two")
	g, err := s.Graph(context.Background())
	if err != nil || len(g.Jobs) != 1 || len(g.Datasets) != 2 || len(g.Edges) != 1 {
		t.Errorf("left %+v, %v; want one job, two datasets and one edge", g, err)
	}
}

// Prune writes to changes and waits for a dataset the event holds. Rotate
// waits for Prune, and the event's notes come behind Rotate. Postgres lets
// the event go first.
func TestRotateBetweenPruneAndAnEvent(t *testing.T) {
	s := roomy(t, "")
	s.limits.partAge, s.limits.lockWait = 0, 5*time.Second
	first := storetest.At(1, 0, 0, 0)
	later := first.Add(storetest.Keep.Hops + 24*time.Hour)
	for _, d := range refs("a", "m") {
		r := reading(d.Name, "", first, nil, d)
		r.Job, r.Edges = nil, nil
		mustRecord(t, s, r)
	}
	_, since, _ := read(t, s, "")
	release := hold(t, s, "SELECT FROM datasets WHERE name = 'm' FOR UPDATE")
	meet(t, s, release, recording(s, reading("again", "one", later, nil, refs("a", "m")...)),
		func() error { _, err := s.Prune(context.Background(), later, storetest.Keep); return err },
		func() error { return s.Rotate(context.Background()) })
	if got, want := parts(t, s), "changes_1 changes_2 | 1 closed, 2 open"; got != want {
		t.Errorf("parts %q, want %q", got, want)
	}
	wantRead(t, s, "the event", since, "dataset:a", "dataset:m", "job:one")
}
