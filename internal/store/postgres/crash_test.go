// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres && crash

package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/recorder"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// crash kills one server process that is writing to s's database. Postgres
// then ends every session and recovers from its log.
func crash(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	a, err := pgx.Connect(ctx, os.Getenv("SARAVUS_TEST_POSTGRES"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close(ctx) }()
	var pid int
	// Events are written in groups, and between two groups every session is idle.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		err := a.QueryRow(ctx, "SELECT pid FROM pg_stat_activity WHERE datname = $1 AND state <> 'idle' LIMIT 1", s.pool.Config().ConnConfig.Database).Scan(&pid)
		if err == nil {
			break
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("no session is writing")
		}
	}
	_, err = a.Exec(ctx, fmt.Sprintf("COPY (SELECT) TO PROGRAM 'kill -9 %d'", pid))
	for range 500 {
		// This session ends with every other.
		if err == nil {
			time.Sleep(20 * time.Millisecond)
			err = a.Ping(ctx)
			continue
		}
		if s.Ping(ctx) == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("Postgres does not answer again")
}

// Senders record through the recorder while Postgres crashes three times.
// Every event answered as stored is there afterwards, with its run.
func TestEveryAcknowledgedEventSurvivesACrash(t *testing.T) {
	ctx := context.Background()
	s := open(t, newDB(t))
	defer s.Close()
	rec := recorder.New(s)
	var acknowledged sync.Map
	var stored, lost atomic.Int64
	var stop atomic.Bool
	var wg sync.WaitGroup
	// The senders end before the store closes, even when the test fails early.
	halt := func() {
		stop.Store(true)
		wg.Wait()
		rec.Close()
	}
	defer halt()
	for i := range 64 {
		wg.Go(func() {
			for n := 0; !stop.Load(); n++ {
				id := i*100_000 + n
				r := reading(fmt.Sprint(id), fmt.Sprint("job", id%50), storetest.At(1, 0, 0, n%3600), started(id), refs("a", fmt.Sprint(id%20))...)
				switch ok, err := rec.Record(ctx, r); {
				case ok:
					acknowledged.Store(r.Key, r.Run.ID)
					stored.Add(1)
				case errors.Is(err, store.ErrUnavailable):
					lost.Add(1)
					time.Sleep(50 * time.Millisecond)
				default:
					t.Errorf("event %s: %v, %v", r.Key, ok, err)
				}
			}
		})
	}
	for range 3 {
		before := stored.Load()
		for deadline := time.Now().Add(20 * time.Second); stored.Load() < before+500; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("events are no longer stored")
			}
		}
		crash(t, s)
	}
	halt()
	if lost.Load() == 0 {
		t.Fatal("no event was turned away, so nothing crashed")
	}
	rows, err := s.pool.Query(ctx, "SELECT e.key, r.id::text FROM raw_events e JOIN runs r ON r.id::text = '01970000-0000-7000-8000-' || lpad(e.key, 12, '0')")
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]string{}
	var key, run string
	if _, err := pgx.ForEachRow(rows, []any{&key, &run}, func() error { present[key] = run; return nil }); err != nil {
		t.Fatal(err)
	}
	missing := 0
	acknowledged.Range(func(key, run any) bool {
		if present[key.(string)] != run {
			missing++
		}
		return true
	})
	t.Logf("%d events acknowledged, %d turned away, %d present", stored.Load(), lost.Load(), len(present))
	if missing > 0 {
		t.Errorf("%d of %d acknowledged events are missing", missing, stored.Load())
	}
}
