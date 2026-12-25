// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package storesrc_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/storesrc"
)

func openPostgres(t testing.TB) (*postgres.Store, string) {
	t.Helper()
	url := pgtest.NewDB(t)
	st, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st, url
}

func TestAGraphKeptLevelWithPostgresIsTheOneLoaded(t *testing.T) {
	for seed := range uint64(3) {
		st, _ := openPostgres(t)
		tell(t, st, seed, 40)
	}
}

// Events that wait for a table's row commit after others that began later,
// and after the list was read.
func TestAnEventThatCommitsLateIsDrawn(t *testing.T) {
	st, url := openPostgres(t)
	c := &clock{}
	s := &story{r: rand.New(rand.NewPCG(1, 9)), c: c}
	kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for range 40 {
		if _, err := st.Record(ctx, s.event()); err != nil {
			t.Fatal(err)
		}
	}
	kept.Level(ctx)
	late := 0
	for i := range 25 {
		held := s.event()
		for len(held.Datasets) == 0 {
			held = s.event()
		}
		// In a minute of its own, the event changes its datasets' rows.
		c.add(time.Minute)
		held.Time = c.now()
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		d := held.Datasets[len(held.Datasets)-1].Ref
		if _, err := tx.Exec(ctx, "SELECT 1 FROM datasets WHERE namespace = $1 AND name = $2 FOR UPDATE", d.Namespace, d.Name); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := st.Record(ctx, held); done <- err }()
		time.Sleep(30 * time.Millisecond)
		// One that needs no row the other holds.
		c.add(time.Minute)
		other := store.Record{Key: fmt.Sprintf("other%d", i), ReceivedAt: c.now(), Time: c.now(), Sender: "relay", Listed: true, Team: "team-a", Raw: []byte("{}"),
			Datasets: []store.Dataset{{Ref: tableRef(fmt.Sprintf("other%d", i)), Team: "team-a"}}}
		if _, err := st.Record(ctx, other); err != nil {
			t.Fatal(err)
		}
		if !kept.Turn(ctx) {
			t.Fatal("a turn failed")
		}
		select {
		case err := <-done:
			done <- err
		default:
			late++
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		sameAsReference(t, fmt.Sprintf("late event %d", i), kept, viewers[i%len(viewers)])
		if differ, err := kept.Differing(ctx); err != nil || len(differ) > 0 {
			t.Fatalf("late event %d: %v are not held as recorded: %v", i, differ, err)
		}
	}
	if late < 15 {
		t.Errorf("%d events committed late, too few to say anything", late)
	}
}

// Whatever is recorded while a part of the hops is compared, nothing is
// reported as held otherwise than recorded.
func TestComparingBesideEventsReportsNothing(t *testing.T) {
	st, _ := openPostgres(t)
	c := &clock{}
	var log lines
	kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(log.logger())
	ctx, stop := context.WithCancel(ctx)
	var recorded atomic.Int64
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Go(func() {
			s := &story{r: rand.New(rand.NewPCG(uint64(w), 4)), c: c}
			for ctx.Err() == nil {
				e := s.event()
				e.Key = fmt.Sprintf("%d %s", w, e.Key)
				if _, err := st.Record(context.Background(), e); err != nil {
					// Two events may block each other; one is then refused.
					t.Logf("recording: %v", err)
					continue
				}
				recorded.Add(1)
			}
		})
	}
	for i := 0; i < 1000 || recorded.Load() < 300 && i < 20_000; i++ {
		kept.Level(context.Background())
		if !kept.Compare(context.Background(), kept.NextPart()) {
			t.Error("a comparison failed")
			break
		}
	}
	stop()
	wg.Wait()
	if n := log.count("ERROR"); n != 0 {
		t.Errorf("%d hops reported:\n%.2000s", n, log.String())
	}
	if recorded.Load() < 300 {
		t.Errorf("%d events recorded meanwhile, too few to say anything", recorded.Load())
	}
	kept.Level(context.Background())
	if differ, err := kept.Differing(context.Background()); err != nil || len(differ) > 0 {
		t.Errorf("%v are not held as recorded: %v", differ, err)
	}
	t.Logf("%d events recorded meanwhile", recorded.Load())
}
