// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

const oneDay = 24 * time.Hour

// partNames is every part of raw_events, the oldest first.
func partNames(t *testing.T, s *Store) (names []string) {
	t.Helper()
	days, err := daysOf(context.Background(), s.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range days {
		names = append(names, partOf(d))
	}
	return names
}

// keysIn gives, as part:key, the events in the parts.
func keysIn(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT tableoid::regclass::text || ':' || key FROM raw_events ORDER BY day, key COLLATE "C"`)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func wantStrings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// at gives an event another time of its own than the one it came at.
func (e receipt) at(own time.Time) store.Record { e.Time = own; return store.Record(e) }

type receipt store.Record

func received(key string, at time.Time) receipt {
	return receipt(reading(key, key, at, nil, hop("a")))
}

// An event goes to the part of the day it came on, in UTC, whatever its own
// time. A repeat is found in every part.
func TestAnEventIsKeptInTheDayItCame(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "&timezone=Pacific/Auckland")
	midnight := storetest.At(3, 0, 0, 0)
	paris := time.FixedZone("", 2*3600)
	mustRecord(t, s,
		received("before", midnight.Add(-time.Microsecond)).at(midnight),
		received("after", midnight.In(paris)).at(midnight),
		received("long ago", midnight.Add(time.Hour)).at(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)),
		received("to come", midnight.Add(time.Hour)).at(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)))
	wantStrings(t, "events", keysIn(t, s), "raw_events_20261102:before", "raw_events_20261103:after", "raw_events_20261103:long ago", "raw_events_20261103:to come")
	for _, key := range []string{"before", "after", "long ago", "to come"} {
		if ok, err := s.Record(ctx, store.Record(received(key, midnight.Add(3*oneDay)))); ok || err != nil {
			t.Errorf("%s, sent again: stored %v, %v", key, ok, err)
		}
	}
	if n := len(keysIn(t, s)); n != 4 {
		t.Errorf("%d events after repeats, want 4", n)
	}
}

// A repeat is found in the table of before, which intake writes to no more and
// can do without.
func TestTheTableOfEventsBefore(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	at := storetest.At(3, 0, 0, 0)
	exec(t, s.pool, "INSERT INTO events VALUES ('old', $1, $1, 's', 'team-sales', '{}'), ('older', $2, $2, 's', 'team-sales', '{}')", at, at.Add(-oneDay))
	if ok, err := s.Record(ctx, store.Record(received("old", at))); ok || err != nil {
		t.Errorf("a repeat of an event recorded before: stored %v, %v", ok, err)
	}
	mustRecord(t, s, store.Record(received("new", at)))
	if oldest, err := s.OldestEvent(ctx); err != nil || !oldest.Equal(at.Add(-oneDay)) {
		t.Errorf("the oldest is of %v, %v", oldest, err)
	}
	evs, err := s.Events(ctx, 10)
	if err != nil || len(evs) != 3 || evs[2].Key != "older" {
		t.Errorf("events %+v, %v", evs, err)
	}
	p, err := s.Prune(ctx, at.Add(storetest.Keep.Events), storetest.Keep)
	if want := (store.Pruned{OldEvents: 1}); err != nil || p != want {
		t.Errorf("pruned %+v, %v; want %+v", p, err, want)
	}

	// It goes while this process runs.
	exec(t, s.pool, "DROP TABLE events")
	mustRecord(t, s, store.Record(received("newer", at)), store.Record(received("old", at)))
	if evs, err := s.Events(ctx, 10); err != nil || len(evs) != 3 {
		t.Errorf("events %+v, %v", evs, err)
	}
	if oldest, err := s.OldestEvent(ctx); err != nil || !oldest.Equal(at) {
		t.Errorf("without the table before, the oldest is of %v, %v", oldest, err)
	}
	p, err = s.Prune(ctx, at.Add(storetest.Keep.Events+oneDay), storetest.Keep)
	if want := (store.Pruned{EventDays: 1}); err != nil || p != want {
		t.Errorf("pruned %+v, %v; want %+v", p, err, want)
	}
	if oldest, err := s.OldestEvent(ctx); err != nil || !oldest.IsZero() {
		t.Errorf("without an event, the oldest is of %v, %v", oldest, err)
	}
}

// No part was made for the day. The events of two processes, sent together,
// make it, and each is stored.
func TestAnEventMakesThePartItLacks(t *testing.T) {
	url := newDB(t)
	stores := []*Store{open(t, url+"&pool_max_conns=8"), open(t, url+"&pool_max_conns=8")}
	const days, each = 5, 16
	for day := range days {
		var all sync.WaitGroup
		for i := range each {
			all.Go(func() {
				key := fmt.Sprint(day, " ", i)
				if ok, err := stores[i%2].Record(context.Background(), store.Record(received(key, storetest.At(1+day, 0, 0, i)))); !ok || err != nil {
					t.Errorf("%s: stored %v, %v", key, ok, err)
				}
			})
		}
		all.Wait()
	}
	if n := len(keysIn(t, stores[0])); n != days*each {
		t.Errorf("%d events, want %d", n, days*each)
	}
	if n := len(partNames(t, stores[0])); n != days {
		t.Errorf("%d parts, want %d", n, days)
	}
	for _, s := range stores {
		s.Close()
	}
}

// An event whose part cannot be made is turned away as one that comes while
// the store cannot be reached is, so that it is sent again.
func TestAnEventWithoutAPartIsSentAgain(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	tx := begin(t, s)
	exec(t, tx, "SELECT pg_advisory_xact_lock($1)", partsKey)
	r := store.Record(received("a", storetest.At(1, 0, 0, 0)))
	if ok, err := s.Record(ctx, r); ok || !errors.Is(err, store.ErrUnavailable) {
		t.Errorf("stored %v, %v; want ErrUnavailable", ok, err)
	}
	if g, err := s.Graph(ctx); err != nil || len(g.Jobs) != 0 {
		t.Errorf("it left %+v, %v", g, err)
	}
	commit(t, tx)
	mustRecord(t, s, r)
}

// While an event is being recorded, parts are made for the days ahead, and
// other events are recorded.
func TestPartsAreMadeBesideEvents(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	at := storetest.At(3, 23, 59, 59)
	mustRecord(t, s, store.Record(received("first", at)))
	tx := begin(t, s)
	exec(t, tx, "INSERT INTO raw_events VALUES ('under way', $1::timestamptz::date, $1, $1, 's', 't', '')", at)
	made := make(chan error, 1)
	go func() { made <- s.AddParts(ctx, at) }()
	within(t, "making parts", made)
	mustRecord(t, s, store.Record(received("second", at.Add(time.Second))))
	commit(t, tx)
	wantStrings(t, "parts", partNames(t, s), "raw_events_20261103", "raw_events_20261104", "raw_events_20261105", "raw_events_20261106",
		"raw_events_20261107", "raw_events_20261108", "raw_events_20261109", "raw_events_20261110")
	// A later pass adds the one day that is missing.
	if _, err := s.Prune(ctx, at.Add(oneDay), storetest.Keep); err != nil {
		t.Fatal(err)
	}
	if names := partNames(t, s); len(names) != 9 || names[8] != "raw_events_20261111" {
		t.Errorf("a day later: %q", names)
	}
}

// Someone reads the events for longer than a pass waits. The parts stay, the
// pass goes on with the rest, and events wait no longer than it does.
func TestAPartInUseIsLeftForLater(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	at := storetest.At(1, 0, 0, 0)
	mustRecord(t, s, store.Record(received("1", at)), store.Record(received("2", at.Add(oneDay))))
	tx := begin(t, s)
	exec(t, tx, "LOCK TABLE raw_events IN ACCESS SHARE MODE")
	later := at.Add(storetest.Keep.Hops + 10*oneDay)
	var pruned store.Pruned
	done := make(chan error, 1)
	start := time.Now()
	go func() { var err error; pruned, err = s.Prune(ctx, later, storetest.Keep); done <- err }()
	waiting(t, s, 1)
	mustRecord(t, s, store.Record(received("3", later)))
	if waited := time.Since(start); waited > 4*s.limits.lockWait {
		t.Errorf("an event waited for %v", waited)
	}
	if err := <-done; err == nil {
		t.Error("nothing says that parts could not be dropped")
	}
	if pruned.EventDays != 0 || pruned.Jobs != 2 {
		t.Errorf("pruned %+v, want two jobs and no event", pruned)
	}
	commit(t, tx)
	if p, err := s.Prune(ctx, later, storetest.Keep); err != nil || p.EventDays != 2 {
		t.Errorf("the next pass: %+v, %v; want 2 days of events", p, err)
	}
}

// Of the most days that may be kept, each holds an event. All are found, and
// a shorter limit drops the days that are past it whole, and no other.
func TestMoreDaysThanTheDefault(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	const most = 90
	last := storetest.At(1, 12, 0, 0).Add(most * oneDay)
	if err := s.AddParts(ctx, last); err != nil {
		t.Fatal(err)
	}
	var all []store.Record
	for n := range most + 1 {
		all = append(all, store.Record(received(fmt.Sprintf("%03d", n), last.Add(-time.Duration(n)*oneDay))))
	}
	mustRecord(t, s, all...)
	for i, o := range s.RecordAll(ctx, all) {
		if o.Stored || o.Err != nil {
			t.Errorf("event %d, sent again: %+v", i, o)
		}
	}
	keep := storetest.Keep
	keep.Events = most * oneDay
	if p, err := s.Prune(ctx, last, keep); err != nil || p.EventDays != 0 {
		t.Errorf("at the longest limit: %+v, %v", p, err)
	}
	// The day 14 days ago is past its limit since noon only in part.
	if p, err := s.Prune(ctx, last, storetest.Keep); err != nil || p.EventDays != most-14 {
		t.Errorf("at 14 days: %+v, %v; want %d days", p, err, most-14)
	}
	if left := keysIn(t, s); len(left) != 15 || left[0] != partOf(store.Day(last.Add(-14*oneDay)))+":014" {
		t.Errorf("left %q", left)
	}
	if n := len(partNames(t, s)); n != 15+partsAhead {
		t.Errorf("%d parts, want %d", n, 15+partsAhead)
	}
}

// With no raw event kept, none is written or looked for, and the parts go.
// What the events say is recorded as ever, once or twice.
func TestNoRawEventIsKept(t *testing.T) {
	ctx, url := context.Background(), newDB(t)
	kept, none := open(t, url), open(t, url)
	defer kept.Close()
	defer none.Close()
	none.KeepNoEvents()
	at := storetest.At(3, 0, 0, 0)
	exec(t, kept.pool, "INSERT INTO events VALUES ('old', $1, $1, 's', 'team-sales', '{}')", at)
	mustRecord(t, kept, reading("1", "daily", at, started(1), refs("a", "b")...))
	keep := storetest.Keep
	keep.Events = 0
	p, err := none.Prune(ctx, at, keep)
	if want := (store.Pruned{EventDays: 1, OldEvents: 1}); err != nil || p != want {
		t.Fatalf("pruned %+v, %v; want %+v", p, err, want)
	}
	if err := none.AddParts(ctx, at); err != nil {
		t.Fatal(err)
	}
	wantStrings(t, "parts", partNames(t, none))
	g, err := none.Graph(ctx)
	if err != nil || len(g.Jobs) != 1 || len(g.Edges) != 2 {
		t.Fatalf("%+v, %v", g, err)
	}
	for range 2 {
		mustRecord(t, none, reading("1", "daily", at, started(1), refs("a", "b")...))
	}
	mustRecord(t, none, reading("2", "weekly", at, started(2), refs("a")...))
	if n := counted(t, none); n != (store.Pruned{Runs: 2, Edges: 3, Jobs: 2, Datasets: 2}) {
		t.Errorf("recorded %+v", n)
	}
	// Another process, whose file is not changed yet, goes on.
	mustRecord(t, kept, reading("3", "daily", at, started(1), refs("a", "b")...))
	wantStrings(t, "events", keysIn(t, kept), "raw_events_20261103:3")
}

// An event sent again once its day is gone changes no row, and nothing that
// was pruned stays for it.
func TestAnEventSentAgainAfterItsDayIsGone(t *testing.T) {
	ctx, s := context.Background(), roomy(t, "")
	at := storetest.At(1, 0, 0, 0)
	all := []store.Record{reading("1", "daily", at, started(1), refs("a", "b")...), reading("2", "daily", at.Add(time.Hour), &store.RunUpdate{ID: storetest.RunID(1), Type: lineage.Fail, Error: "e"}, refs("a")...)}
	mustRecord(t, s, all...)
	rows := func() string {
		g, err := s.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rs, err := s.Runs(ctx, hop("daily"), 10)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]any{g, rs})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before, now := rows(), at.Add(30*oneDay)
	if p, err := s.Prune(ctx, now, storetest.Keep); err != nil || p != (store.Pruned{EventDays: 1}) {
		t.Fatalf("pruned %+v, %v", p, err)
	}
	for i := range all {
		all[i].ReceivedAt = now
	}
	mustRecord(t, s, all...)
	if after := rows(); after != before {
		t.Errorf("rows\n     %s\nwant %s", after, before)
	}
}

// The plan of the look for repeats is made while the day's part is empty, and
// stays once it is full.
func TestARepeatIsLookedUpByItsKey(t *testing.T) {
	ctx, s := context.Background(), open(t, newDB(t)+"&pool_max_conns=1")
	defer s.Close()
	at := storetest.At(1, 0, 0, 0)
	if err := s.AddParts(ctx, at); err != nil {
		t.Fatal(err)
	}
	group := func(n int) (rs []store.Record) {
		for i := range 200 {
			rs = append(rs, reading(fmt.Sprint(n, " ", i), "daily", at, nil))
		}
		return rs
	}
	for n := range 10 {
		mustRecord(t, s, group(n)[0])
	}
	exec(t, s.pool, "INSERT INTO raw_events SELECT 'other ' || i, $1::timestamptz::date, $1, $1, 's', 't', '{}' FROM generate_series(1, 20000) i", at)
	read := func() (rows int64) {
		t.Helper()
		if err := s.pool.QueryRow(ctx, "SELECT sum(seq_tup_read) FROM pg_stat_user_tables WHERE relname LIKE 'raw_events_%'").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	exec(t, s.pool, "SELECT pg_stat_force_next_flush()")
	before := read()
	for n := range 5 {
		for _, o := range s.RecordAll(ctx, group(100+n)) {
			if !o.Stored || o.Err != nil {
				t.Fatal(o)
			}
		}
	}
	exec(t, s.pool, "SELECT pg_stat_force_next_flush()")
	if n := read() - before; n != 0 {
		t.Errorf("1000 events read %d rows of the parts in sequence", n)
	}
}

// A store of the migration before, filled, gets the parts while the intake of
// that version records, and goes on recording. Nothing is lost, and the table
// it writes to is emptied in the end.
func TestRawEventsMoveToPartsWhileTheVersionBeforeRecords(t *testing.T) {
	ctx, s := context.Background(), unmigrated(t)
	migrateTo(t, s, 10)
	now := time.Now().UTC()
	exec(t, s.pool, "INSERT INTO events SELECT 'filled ' || i, $1::timestamptz - i * interval '1 minute', $1, 's', 't', convert_to(repeat('x', 500), 'UTF8') FROM generate_series(1, 50000) i", now)
	old := opened(t, s.pool.Config().ConnString())
	var stop atomic.Bool
	var sent, longest atomic.Int64
	var writers sync.WaitGroup
	for w := range 4 {
		writers.Go(func() {
			for i := 0; !stop.Load(); i++ {
				start := time.Now()
				if err := pgx.BeginFunc(ctx, old.pool, func(tx pgx.Tx) error {
					if _, err := tx.Exec(ctx, "INSERT INTO events VALUES ($1, $2, $2, 's', 't', '{}') ON CONFLICT (key) DO NOTHING", fmt.Sprint("sent ", w, " ", i), now); err != nil {
						return err
					}
					_, err := tx.Exec(ctx, `INSERT INTO datasets VALUES ('ns', 'a', 't', false, $1, $1)
ON CONFLICT (namespace, name) DO UPDATE SET last_seen = greatest(datasets.last_seen, excluded.last_seen)`, now)
					return err
				}); err != nil {
					t.Errorf("the version before: %v", err)
					return
				}
				sent.Add(1)
				if d := int64(time.Since(start)); d > longest.Load() {
					longest.Store(d)
				}
			}
		})
	}
	time.Sleep(200 * time.Millisecond)
	before := sent.Load()
	start := time.Now()
	if err := s.Migrate(ctx); err != nil {
		t.Error(err)
	}
	took := time.Since(start)
	if err := s.AddParts(ctx, now); err != nil {
		t.Error(err)
	}
	for i := range 200 {
		if ok, err := s.Record(ctx, store.Record(received(fmt.Sprint("new ", i), now))); !ok || err != nil {
			t.Errorf("new %d: stored %v, %v", i, ok, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	stop.Store(true)
	writers.Wait()
	t.Logf("migrated in %v beside %d events, of which the slowest took %v", took, sent.Load(), time.Duration(longest.Load()))
	if sent.Load() == before {
		t.Error("the version before recorded nothing beside the migration")
	}
	for _, key := range []string{"filled 7", "sent 0 0"} {
		if ok, err := s.Record(ctx, store.Record(received(key, now))); ok || err != nil {
			t.Errorf("%s, sent again: stored %v, %v", key, ok, err)
		}
	}
	if n, want := counted(t, s).OldEvents, 50000+sent.Load()+200; n != want {
		t.Errorf("%d events, want %d", n, want)
	}
	p, err := s.Prune(ctx, now.Add(20*oneDay), storetest.Keep)
	if want := (store.Pruned{EventDays: 1, OldEvents: 50000 + sent.Load()}); err != nil || p != want {
		t.Errorf("pruned %+v, %v; want %+v", p, err, want)
	}
}
