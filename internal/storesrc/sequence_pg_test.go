// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package storesrc_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/recorder"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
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

// batches counts the events saved together with others.
type batches struct {
	*postgres.Store
	together atomic.Int64
}

func (b *batches) RecordAll(ctx context.Context, rs []store.Record) []store.Recorded {
	if len(rs) > 1 {
		b.together.Add(int64(len(rs)))
	}
	return b.Store.RecordAll(ctx, rs)
}

// Events come together, many in one minute, while the list of changes is
// read. Each open journey is sent what they change and nothing twice, and the
// graph holds what is recorded.
func TestEventsSavedInGroupsReachOpenJourneys(t *testing.T) {
	st, _ := openPostgres(t)
	b, c := &batches{Store: st}, &clock{}
	tale := &story{r: rand.New(rand.NewPCG(3, 28)), c: c}
	rec := recorder.New(b)
	defer rec.Close()
	kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	beaten := tableRef("beaten")
	// events are some of the story, and one that says that a table was written
	// now.
	n := 0
	events := func() []store.Record {
		n++
		es := []store.Record{{Key: fmt.Sprint("beat", n), ReceivedAt: c.now(), Time: c.now(), Sender: "relay", Listed: true, Team: "team-a", Raw: []byte("{}"),
			Job: &store.JobClaim{Ref: jobRef("team-a", "beat"), Kind: store.Batch, Integration: "SPARK"}, Run: &store.RunUpdate{ID: storetest.RunID(5000 + n), Type: lineage.Complete},
			Datasets: []store.Dataset{{Ref: beaten, Team: "team-a"}}, Edges: []store.EdgeClaim{{Dataset: beaten, Access: store.Writes}}}}
		for range 60 {
			es = append(es, tale.event())
		}
		return es
	}
	// save records them at once, and turns until they are all answered.
	save := func(es []store.Record, turned func()) {
		var wg sync.WaitGroup
		for _, e := range es {
			wg.Go(func() {
				if _, err := rec.Record(ctx, e); err != nil && !errors.Is(err, store.ErrClaimed) {
					t.Error(err)
				}
			})
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		for {
			select {
			case <-done:
				return
			default:
				turned()
			}
		}
	}
	for range 3 {
		save(events(), func() { time.Sleep(time.Millisecond) })
	}
	kept.Level(ctx)
	roots := []string{storesrc.DatasetID(beaten)}
	for i := range storyJobs {
		job, _ := storyJob(i)
		roots = append(roots, storesrc.JobID(job), storesrc.DatasetID(tableRef(fmt.Sprintf("t%d", i))))
	}
	var pages []*page
	for i, root := range roots {
		p := &page{s: kept.Source, v: view.Viewer{Admin: true}, root: root, dir: []journey.Direction{journey.Both, journey.Upstream}[i%2], depth: 3}
		p.open()
		defer p.stop()
		if ok, err := p.take(t); err != nil || !ok {
			t.Fatalf("%s: %v, %v", p.what(), ok, err)
		}
		pages = append(pages, p)
	}
	sent := 0
	for i := range 30 {
		c.add(5 * time.Second)
		beat := pages[0].shown
		es := events()
		save(es, func() {
			if !kept.Turn(ctx) {
				t.Error("a turn failed")
			}
			// In every other round they are looked at meanwhile.
			for _, p := range pages {
				if i%2 == 0 && len(p.told) > 0 {
					if _, err := p.take(t); err != nil {
						t.Error(err)
					}
				}
			}
		})
		kept.Level(ctx)
		if differ, err := kept.Differing(ctx); err != nil || len(differ) > 0 {
			t.Fatalf("round %d: %v are not held as recorded: %v", i, differ, err)
		}
		for _, p := range pages {
			if len(p.told) > 0 {
				stale := p.shown != p.afresh(t)
				ok, err := p.take(t)
				if err != nil {
					t.Fatalf("round %d, %s: %v", i, p.what(), err)
				}
				if ok && !stale {
					t.Errorf("round %d, %s: sent again, and nothing changed", i, p.what())
				}
				if ok {
					sent++
				}
			}
			if want := p.afresh(t); p.shown != want {
				t.Fatalf("round %d, %s:\nshows %s\n want %s", i, p.what(), p.shown, want)
			}
		}
		if pages[0].shown == beat {
			t.Errorf("round %d: the table written meanwhile is shown as before", i)
		}
		// A drawing made for one page has told the others that share it.
		for _, p := range pages {
			if ok, err := p.take(t); err != nil || ok {
				t.Errorf("round %d, %s: sent again at once: %v", i, p.what(), err)
			}
		}
		save(es, func() { time.Sleep(time.Millisecond) })
		kept.Level(ctx)
		for _, p := range pages {
			if len(p.told) > 0 {
				t.Errorf("round %d, %s: told of events that were recorded already", i, p.what())
			}
		}
	}
	t.Logf("%d sent, %d events saved together", sent, b.together.Load())
	if sent < 100 || b.together.Load() < 1000 {
		t.Errorf("%d sent and %d events saved together, too few to say anything", sent, b.together.Load())
	}
}

func TestAShortLimitChangesNoStateInPostgres(t *testing.T) {
	st, _ := openPostgres(t)
	checkShortLimits(t, st)
}

// Two processes prune again and again while events come and journeys are
// drawn. What is drawn in the end is what a graph loaded anew gives.
func TestPruningBesideDrawing(t *testing.T) {
	st, url := openPostgres(t)
	other, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	c := &clock{}
	var log lines
	kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(log.logger())
	var wg sync.WaitGroup
	var stop atomic.Bool
	var recorded, drawn atomic.Int64
	for w := range 3 {
		wg.Go(func() {
			s := &story{r: rand.New(rand.NewPCG(uint64(w), 34)), c: c}
			for !stop.Load() {
				e := s.event()
				e.Key = fmt.Sprintf("%d %s", w, e.Key)
				// Pruning without a pause can take what an event names away from
				// every try of the store. The event is refused then, and sent again.
				_, err := st.Record(ctx, e)
				for sent := 1; sent < 4 && err != nil && !errors.Is(err, store.ErrClaimed); sent++ {
					_, err = st.Record(ctx, e)
				}
				if err != nil && !errors.Is(err, store.ErrClaimed) {
					t.Errorf("recording: %v", err)
				}
				recorded.Add(1)
			}
		})
	}
	var gone store.Pruned
	var mu sync.Mutex
	for i, s := range []*postgres.Store{st, other} {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(i), 35))
			for !stop.Load() {
				// Some of what was just seen is past the limit, now more, now less.
				at := c.now().Add(shortest.Hops + time.Duration(r.IntN(7200)-3600)*time.Second)
				p, err := s.Prune(ctx, at, shortest)
				if err != nil && !errors.Is(err, store.ErrPruning) {
					t.Errorf("pruning: %v", err)
				}
				mu.Lock()
				gone.Edges, gone.Jobs, gone.Datasets = gone.Edges+p.Edges, gone.Jobs+p.Jobs, gone.Datasets+p.Datasets
				mu.Unlock()
			}
		})
	}
	root := func(i int) string {
		if i%2 == 0 {
			return storesrc.DatasetID(tableRef(fmt.Sprintf("t%d", i/2%storyTables)))
		}
		job, _ := storyJob(i / 2 % storyJobs)
		return storesrc.JobID(job)
	}
	for i := 0; i < 300 || recorded.Load() < 300 && i < 20_000; i++ {
		if !kept.Turn(ctx) {
			t.Error("a turn failed")
		}
		switch _, err := kept.Source.Journey(ctx, view.Everything(), root(i), journey.Both, 3); {
		case err == nil:
			drawn.Add(1)
		case !errors.Is(err, journey.ErrNotFound):
			t.Errorf("drawing: %v", err)
		}
	}
	stop.Store(true)
	wg.Wait()
	t.Logf("%d events, %d journeys drawn, pruned %+v", recorded.Load(), drawn.Load(), gone)
	if gone.Edges == 0 || gone.Jobs == 0 || gone.Datasets == 0 || drawn.Load() < 20 {
		t.Error("too little to say anything")
	}
	// The last pass has no event after it to have a hop read again. The table
	// is one for it to remove, whatever the passes before it have left.
	seen := c.now().Add(-time.Hour)
	if _, err := st.Record(ctx, store.Record{Key: "the last table", ReceivedAt: c.now(), Time: seen, Sender: "relay", Listed: true, Raw: []byte("{}"),
		Team: "team-a", Datasets: []store.Dataset{{Ref: tableRef("last"), Team: "team-a"}}}); err != nil {
		t.Fatal(err)
	}
	kept.Level(ctx)
	if p, err := st.Prune(ctx, c.now().Add(shortest.Hops), shortest); err != nil || p.Datasets == 0 {
		t.Errorf("the last pass: %+v, %v; want some datasets gone", p, err)
	}
	kept.Level(ctx)
	if differ, err := kept.Differing(ctx); err != nil || len(differ) > 0 {
		t.Errorf("%v are not held as recorded: %v", differ, err)
	}
	if n := log.count("ERROR"); n != 0 {
		t.Errorf("%d hops reported:\n%.2000s", n, log.String())
	}
	anew := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	for i := range 2 * max(storyTables, storyJobs) {
		a, err := kept.Journey(ctx, view.Everything(), root(i), journey.Both, 3)
		b, wantErr := anew.Journey(ctx, view.Everything(), root(i), journey.Both, 3)
		if errors.Is(err, journey.ErrNotFound) && errors.Is(wantErr, journey.ErrNotFound) {
			continue
		}
		if got, want := text(t, a, err), text(t, b, wantErr); got != want {
			t.Errorf("%s is drawn\n     %s\nwant %s", root(i), got, want)
		}
	}
}
