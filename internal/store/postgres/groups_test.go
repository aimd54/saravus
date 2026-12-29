// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// deadlocks is how many deadlocks Postgres has ended in the database at url.
// A session reports its own when it closes, so the stores are closed first.
func deadlocks(t *testing.T, url string) (n int) {
	t.Helper()
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	a := pgtest.Admin(t)
	for sessions := 1; sessions > 0; time.Sleep(20 * time.Millisecond) {
		if err := a.QueryRow(context.Background(), "SELECT (SELECT count(*) FROM pg_stat_activity WHERE datname = $1), deadlocks FROM pg_stat_database WHERE datname = $1",
			cfg.Database).Scan(&sessions, &n); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// Two processes with four writers each save groups of events that share rows
// of one table and, but for the last case, no other, so that nothing else puts
// the groups in line. The groups of a round begin together, and each names the
// rows in an order of its own.
func TestGroupsDoNotDeadlock(t *testing.T) {
	const writers, each, size = 4, 12, 240
	at := storetest.At(1, 0, 0, 0)
	shared := make([]lineage.Ref, size)
	for n := range shared {
		shared[n] = hop(fmt.Sprint("row ", n))
	}
	for _, tc := range []struct {
		name string
		// event is event n of a group, which names row n of the table;
		// own is a name no other event has.
		event func(own string, group, n int) store.Record
		// again has every writer send the same events.
		again bool
	}{
		{"events", func(own string, _, _ int) store.Record { return reading(own, own, at, nil) }, true},
		{"datasets", func(own string, g, n int) store.Record {
			r := reading(own, own, at.Add(time.Duration(g)*time.Minute), nil, shared[n])
			r.Job, r.Edges = nil, nil
			return r
		}, false},
		{"jobs", func(own string, g, n int) store.Record {
			return reading(own, shared[n].Name, at.Add(time.Duration(g)*time.Minute), nil)
		}, false},
		{"edges", func(own string, _, n int) store.Record {
			return reading(own, "one", at, nil, shared[n])
		}, false},
		{"runs", func(own string, _, n int) store.Record { return reading(own, "one", at, started(n)) }, false},
		{"everything", func(own string, g, n int) store.Record {
			names := []lineage.Ref{shared[n%12], shared[(n*5+1)%12], shared[(n*7+2)%12]}
			return reading(own, fmt.Sprint("job", n%6), at.Add(time.Duration(g)*time.Minute), started(n%6), names...)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := newDB(t)
			var stores []*Store
			for range 2 {
				stores = append(stores, open(t, url+"&pool_max_conns=4"))
			}
			// Every row is there, so that no group waits for one to be made.
			if !tc.again {
				var known []store.Record
				for n := range size {
					known = append(known, tc.event(fmt.Sprint("known", n), 0, n))
				}
				for _, o := range stores[0].RecordAll(context.Background(), known) {
					if !o.Stored {
						t.Fatal(o.Err)
					}
				}
			}
			var stored atomic.Int64
			save := func(s *Store, writer string, g int, r *rand.Rand) {
				var group []store.Record
				for _, n := range r.Perm(size) {
					own := fmt.Sprint(writer, " ", g, " ", n)
					if tc.again {
						own = fmt.Sprint(g, " ", n)
					}
					group = append(group, tc.event(own, g+1, n))
				}
				for k, o := range s.RecordAll(context.Background(), group) {
					if o.Err != nil {
						t.Errorf("event %s: %v", group[k].Key, o.Err)
					} else if o.Stored {
						stored.Add(1)
					}
				}
			}
			for g := range each {
				var wg sync.WaitGroup
				for i, s := range stores {
					for w := range writers {
						wg.Go(func() { save(s, fmt.Sprint(i, " ", w), g, rand.New(rand.NewPCG(uint64(g), uint64(i*writers+w)))) })
					}
				}
				wg.Wait()
			}
			want := 2 * writers * each * size
			if tc.again {
				want = each * size
			}
			if stored.Load() != int64(want) {
				t.Errorf("%d events stored, want %d", stored.Load(), want)
			}
			for _, s := range stores {
				s.Close()
			}
			if n := deadlocks(t, url); n != 0 {
				t.Errorf("Postgres ended %d deadlocks, want none", n)
			}
		})
	}
}

func answers(out []store.Recorded) (got []string) {
	for _, o := range out {
		switch {
		case errors.Is(o.Err, store.ErrInvalid):
			got = append(got, "invalid")
		case errors.Is(o.Err, store.ErrClaimed):
			got = append(got, "claimed")
		case errors.Is(o.Err, store.ErrUnavailable):
			got = append(got, "unavailable")
		case errors.Is(o.Err, store.ErrBusy):
			got = append(got, "busy")
		case errors.Is(o.Err, store.ErrNoSpace):
			got = append(got, "no space")
		case o.Err != nil:
			got = append(got, o.Err.Error())
		case o.Stored:
			got = append(got, "stored")
		default:
			got = append(got, "duplicate")
		}
	}
	return got
}

// Postgres alone finds that a run's ID is no UUID, and ends the transaction.
func TestAnEventPostgresRefusesFailsAlone(t *testing.T) {
	s := roomy(t, "")
	var group []store.Record
	var want []string
	for i := range 100 {
		r := reading(fmt.Sprint("e", i), fmt.Sprint("job", i%7), storetest.At(1, 0, 0, i%60), started(i), hop("a"))
		want = append(want, "stored")
		if i == 13 || i == 14 || i == 99 {
			r.Run.ID, want[i] = "not a UUID", "invalid"
		}
		group = append(group, r)
	}
	if got := answers(s.RecordAll(context.Background(), group)); !slices.Equal(got, want) {
		t.Errorf("answers %v", got)
	}
	if evs, err := s.Events(context.Background(), 1000); err != nil || len(evs) != 97 {
		t.Errorf("%d events, %v; want 97", len(evs), err)
	}
}

// An event whose dataset is gone at every try, as if pruned each time, may be
// sent again. The rest of its group is saved.
func TestAnEventKeptOutAtEveryTryIsBusyAlone(t *testing.T) {
	s := roomy(t, "")
	exec(t, s.pool, `CREATE FUNCTION gone() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'gone' USING ERRCODE = '23503'; END $$`)
	exec(t, s.pool, `CREATE TRIGGER gone BEFORE INSERT ON edges FOR EACH ROW WHEN (NEW.dataset_name = 'pruned') EXECUTE FUNCTION gone()`)
	var group []store.Record
	for i, table := range []string{"a", "b", "pruned", "c"} {
		group = append(group, reading(fmt.Sprint("e", i), fmt.Sprint("job", i), storetest.At(1, 0, 0, i), started(i), hop(table)))
	}
	if got := answers(s.RecordAll(context.Background(), group)); !slices.Equal(got, []string{"stored", "stored", "busy", "stored"}) {
		t.Errorf("answers %v", got)
	}
	exec(t, s.pool, `DROP TRIGGER gone ON edges`)
	if got := answers(s.RecordAll(context.Background(), group[2:3])); !slices.Equal(got, []string{"stored"}) {
		t.Errorf("sent again: %v", got)
	}
}

// A full disk refuses the whole group at once, which may be sent again.
func TestAFullDiskRefusesTheWholeGroup(t *testing.T) {
	s := roomy(t, "")
	exec(t, s.pool, `CREATE SEQUENCE asked`)
	exec(t, s.pool, `CREATE FUNCTION full_disk() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM nextval('asked'); RAISE EXCEPTION 'could not extend file' USING ERRCODE = '53100'; END $$`)
	exec(t, s.pool, `CREATE TRIGGER full_disk BEFORE INSERT ON edges FOR EACH STATEMENT EXECUTE FUNCTION full_disk()`)
	var group []store.Record
	for i, table := range []string{"a", "b", "c", "d"} {
		group = append(group, reading(fmt.Sprint("e", i), fmt.Sprint("job", i), storetest.At(1, 0, 0, i), started(i), hop(table)))
	}
	if got := answers(s.RecordAll(context.Background(), group)); !slices.Equal(got, []string{"no space", "no space", "no space", "no space"}) {
		t.Errorf("answers %v", got)
	}
	var asked int
	if err := s.pool.QueryRow(context.Background(), `SELECT last_value FROM asked`).Scan(&asked); err != nil || asked != 1 {
		t.Errorf("%d transactions on a full disk, %v; want 1", asked, err)
	}
	exec(t, s.pool, `DROP TRIGGER full_disk ON edges`)
	if got := answers(s.RecordAll(context.Background(), group)); !slices.Equal(got, []string{"stored", "stored", "stored", "stored"}) {
		t.Errorf("sent again: %v", got)
	}
}

// While a group waits, another transaction records one of its events, and
// one of its new jobs for another team. The group is decided again.
func TestAGroupIsDecidedAgainWhenWhatItReadHasChanged(t *testing.T) {
	s := roomy(t, "")
	at := storetest.At(1, 12, 0, 0)
	if err := s.AddParts(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	for name, sql := range map[string]string{
		"key": "INSERT INTO raw_events (key, day, received_at, event_time, sender, team, raw) VALUES ('key 2', $1::timestamptz::date, $1, $1, 's', 'team-sales', '')",
		"job": "INSERT INTO jobs (namespace, name, team, kind, integration, first_seen, last_seen) VALUES ('ns', 'job 2', 'team-ingest', 'batch', '', $1, $1)",
	} {
		tx := begin(t, s)
		// The dates are such that the event would change nothing.
		exec(t, tx, sql, at)
		var group []store.Record
		for i := range 4 {
			group = append(group, reading(fmt.Sprint(name, " ", i), fmt.Sprint(name, " ", i), at, started(i), hop("a")))
		}
		out := make(chan []store.Recorded, 1)
		go func() { out <- s.RecordAll(context.Background(), group) }()
		waiting(t, s, 1)
		commit(t, tx)
		want := []string{"stored", "stored", map[string]string{"key": "duplicate", "job": "claimed"}[name], "stored"}
		if got := answers(<-out); !slices.Equal(got, want) {
			t.Errorf("a %s recorded meanwhile: %v, want %v", name, got, want)
		}
	}
}

// A group begins, then waits while others commit and a reader follows the
// list. Everything it changed is read once it has committed.
func TestAGroupThatCommitsLateIsRead(t *testing.T) {
	url := newDB(t)
	s, web := open(t, url), open(t, url)
	t.Cleanup(s.Close)
	t.Cleanup(web.Close)
	record(t, s, event("late", 1, lineage.Start))
	below := event("below", 5, lineage.Start)
	below.Run.Parent, below.Run.ParentJob = storetest.RunID(3), hop("late 3")
	record(t, s, below)
	_, at, _ := read(t, web, "")
	tx := begin(t, s)
	exec(t, tx, "SELECT 1 FROM edges WHERE dataset_name = 'late' FOR UPDATE")
	done := make(chan []store.Recorded, 1)
	go func() {
		done <- s.RecordAll(context.Background(), []store.Record{event("late", 1, lineage.Complete), event("late 2", 2, lineage.Start), event("late 3", 3, lineage.Start)})
	}()
	waiting(t, s, 1)
	for i, want := range [][]string{{"dataset:early 0", "job:early 0"}, {"dataset:early 1", "job:early 1"}} {
		record(t, s, event(fmt.Sprint("early ", i), 6, lineage.Start))
		at = wantRead(t, web, "while the group waits", at, want...)
	}
	commit(t, tx)
	if got := answers(<-done); !slices.Equal(got, []string{"stored", "stored", "stored"}) {
		t.Fatal(got)
	}
	at = wantRead(t, web, "once it has committed", at,
		"dataset:late", "dataset:late 2", "dataset:late 3", "job:below", "job:late", "job:late 2", "job:late 3")
	wantRead(t, web, "read already", at)
}

// Without a database, every event of the group is given the same error, and
// the halves are not tried.
func TestAGroupWithoutADatabase(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	cfg, _ := pgx.ParseConfig(url)
	exec(t, pgtest.Admin(t), "DROP DATABASE "+cfg.Database+" WITH (FORCE)")
	got := answers(s.RecordAll(context.Background(), []store.Record{event("a", 1, lineage.Start), event("b", 2, lineage.Start), event("c", 3, lineage.Start)}))
	if !slices.Equal(got, []string{"unavailable", "unavailable", "unavailable"}) {
		t.Error(got)
	}
}
