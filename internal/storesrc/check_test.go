// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/storesrc"
)

// lines is a log a test reads.
type lines struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lines) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

func (l *lines) count(level string) int { return strings.Count(l.String(), "level="+level) }

// tampered answers as its store does but for what a test changed by hand,
// which the list of changes does not say.
type tampered struct {
	store.Store
	mu     sync.Mutex
	gone   map[store.HopRef]bool
	topics map[lineage.Ref]bool
	// fails is asked before each read of hops.
	fails func([]store.HopRef) error
}

func (s *tampered) Owners(ctx context.Context) (map[store.HopRef]string, error) {
	owners, err := s.Store.Owners(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(owners, func(r store.HopRef, _ string) bool { return s.gone[r] })
	return owners, err
}

func (s *tampered) Hops(ctx context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	if s.fails != nil {
		if err := s.fails(refs); err != nil {
			return store.Hops{}, err
		}
	}
	h, err := s.Store.Hops(ctx, refs, limit)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := store.Hops{Runs: h.Runs, Teams: h.Teams}
	for _, d := range h.Datasets {
		if s.gone[store.HopRef{Kind: store.DatasetHop, Ref: d.Ref}] {
			continue
		}
		d.Topic = d.Topic != s.topics[d.Ref]
		out.Datasets = append(out.Datasets, d)
	}
	for _, j := range h.Jobs {
		if !s.gone[store.HopRef{Kind: store.JobHop, Ref: j.Ref}] {
			out.Jobs = append(out.Jobs, j)
		}
	}
	for _, e := range h.Edges {
		if !s.gone[store.HopRef{Kind: store.JobHop, Ref: e.Job}] && !s.gone[store.HopRef{Kind: store.DatasetHop, Ref: e.Dataset}] {
			out.Edges = append(out.Edges, e)
		}
	}
	return out, err
}

func TestAHopChangedByHandIsReadAgain(t *testing.T) {
	table, job := store.HopRef{Kind: store.DatasetHop, Ref: tableRef("t00002")}, store.HopRef{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}
	for _, tc := range []struct {
		name string
		hop  store.HopRef
		// before is what the store answers at the load, and after what it
		// does from then on.
		before, after func(*tampered)
	}{
		{"a row changed", table, func(*tampered) {}, func(s *tampered) { s.topics[table.Ref] = true }},
		{"a row deleted", job, func(*tampered) {}, func(s *tampered) { s.gone[job] = true }},
		{"a row added", job, func(s *tampered) { s.gone[job] = true }, func(s *tampered) { delete(s.gone, job) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &tampered{Store: memory.New(), gone: map[store.HopRef]bool{}, topics: map[lineage.Ref]bool{}}
			row(t, st.Store, 6)
			tc.before(st)
			var log lines
			s := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now).LogTo(log.logger())
			s.Level(ctx)
			s.Level(ctx) // reads the owners, which are not due again
			tc.after(st)
			s.Level(ctx)
			if differ, err := s.Differing(ctx); err != nil || len(differ) == 0 {
				t.Fatalf("held as recorded before any comparison: %v", err)
			}
			for range 2 {
				for range storesrc.Parts {
					if !s.Compare(ctx, s.NextPart()) {
						t.Fatal("a comparison failed")
					}
					s.Level(ctx)
				}
			}
			if differ, err := s.Differing(ctx); err != nil || len(differ) != 0 {
				t.Errorf("after every part was compared, %v are held otherwise: %v", differ, err)
			}
			id := storesrc.DatasetID(tc.hop.Ref)
			if tc.hop.Kind == store.JobHop {
				id = storesrc.JobID(tc.hop.Ref)
			}
			if strings.Count(log.String(), id) != 1 {
				t.Errorf("want one line about %s:\n%s", id, log.String())
			}
			for _, name := range []string{"t0000", "job0000", "team-a"} {
				if strings.Contains(log.String(), name) {
					t.Errorf("the log names a hop:\n%s", log.String())
				}
			}
		})
	}
}

func TestAnEventDuringAComparisonIsNoDifference(t *testing.T) {
	st := &tampered{Store: memory.New(), gone: map[store.HopRef]bool{}, topics: map[lineage.Ref]bool{}}
	run := row(t, st.Store, 6)
	var log lines
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now).LogTo(log.logger())
	s.Level(ctx)
	n := 2
	for part := range uint32(storesrc.Parts) {
		s.Level(ctx)
		// The hops are read after an event the graph does not hold yet.
		for i := range 6 {
			run(i, n)
		}
		n++
		if !s.Compare(ctx, part) {
			t.Fatal("a comparison failed")
		}
	}
	if log.count("ERROR") != 0 {
		t.Errorf("reported:\n%s", log.String())
	}
	s.Level(ctx)
	if differ, err := s.Differing(ctx); err != nil || len(differ) != 0 {
		t.Errorf("%v are held otherwise: %v", differ, err)
	}
}

func TestEveryHopIsInOnePart(t *testing.T) {
	parts := map[uint32]int{}
	for i := range 6000 {
		for _, r := range []store.HopRef{{Kind: store.JobHop, Ref: jobRef("team-a", fmt.Sprint(i))}, {Kind: store.DatasetHop, Ref: tableRef(fmt.Sprint(i))}} {
			parts[storesrc.PartOf(r)]++
		}
	}
	for p := range uint32(storesrc.Parts) {
		if parts[p] < 100 || parts[p] > 300 {
			t.Errorf("part %d has %d of 12000 hops, want about 200", p, parts[p])
		}
	}
	if len(parts) != storesrc.Parts {
		t.Errorf("%d parts, want %d", len(parts), storesrc.Parts)
	}
}

// Keep compares a part a minute, so every hop within an hour.
func TestKeepComparesAPartAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &tampered{Store: memory.New(), gone: map[store.HopRef]bool{}, topics: map[lineage.Ref]bool{}}
		row(t, st.Store, 6)
		var log lines
		s := storesrc.New(st, health.Defaults(), time.Hour, time.Now)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); s.Keep(ctx, log.logger()) }()
		defer func() { stop(); <-done }()
		time.Sleep(10 * time.Second)
		st.mu.Lock()
		for i := range 7 {
			st.topics[tableRef(fmt.Sprintf("t%05d", i))] = true
		}
		st.mu.Unlock()
		time.Sleep(30 * time.Second)
		if n := log.count("ERROR"); n != 0 {
			t.Fatalf("%d hops compared within a minute", n)
		}
		time.Sleep(61 * time.Minute)
		if n := log.count("ERROR"); n != 7 {
			t.Errorf("%d hops reported within an hour, want the 7 changed:\n%s", n, log.String())
		}
	})
}

// So it does while changes keep coming, of which some always wait.
func TestKeepComparesWhileChangesKeepComing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &tampered{Store: memory.New(), gone: map[store.HopRef]bool{}, topics: map[lineage.Ref]bool{}}
		// Two turns' worth of changes come with each read of the list.
		row(t, st.Store, 1110)
		n := 2
		var log lines
		var loaded atomic.Bool
		watched := &lab{Store: st, hops: func([]store.HopRef) error { time.Sleep(20 * time.Second); return nil }, listed: func() {
			if loaded.Load() {
				for i := range 1100 {
					at := boardNow.Add(time.Duration(n) * time.Second)
					if ok, err := st.Record(ctx, store.Record{Key: fmt.Sprint("again", i, "-", n), ReceivedAt: at, Time: at, Team: "team-a",
						Job: &store.JobClaim{Ref: jobRef("team-a", fmt.Sprintf("job%05d", i)), Kind: store.Batch},
						Run: &store.RunUpdate{ID: fmt.Sprintf("%08x-0000-7000-8000-%012x", i, 1), Type: lineage.Complete}}); err != nil || !ok {
						t.Errorf("recording job %d again: %v %v", i, ok, err)
					}
				}
				n++
			}
		}}
		s := storesrc.New(watched, health.Defaults(), time.Hour, time.Now)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); s.Keep(ctx, log.logger()) }()
		defer func() { stop(); <-done }()
		for s.Ready(ctx) != nil {
			time.Sleep(time.Second)
		}
		st.mu.Lock()
		for i := 1102; i < 1110; i++ {
			st.topics[tableRef(fmt.Sprintf("t%05d", i))] = true
		}
		st.mu.Unlock()
		loaded.Store(true)
		before := watched.reads.Load()
		time.Sleep(90 * time.Minute)
		// An empty queue would have the list read each second.
		if lists := watched.reads.Load() - before; lists > 500 {
			t.Errorf("the list was read %d times: the queue was empty", lists)
		}
		if n := log.count("ERROR"); n != 8 {
			t.Errorf("%d hops reported within 90 minutes, want the 8 changed:\n%s", n, log.String())
		}
	})
}

// A part that cannot be read is tried again a minute later, and passed over
// in the end.
func TestAPartThatCannotBeReadIsTriedAgain(t *testing.T) {
	for name, times := range map[string]int{"once": 1, "always": 1 << 30} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := &tampered{Store: memory.New(), gone: map[store.HopRef]bool{}, topics: map[lineage.Ref]bool{}}
				row(t, st.Store, 6)
				var log lines
				s := storesrc.New(st, health.Defaults(), time.Hour, time.Now)
				ctx, stop := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { defer close(done); s.Keep(ctx, log.logger()) }()
				defer func() { stop(); <-done }()
				time.Sleep(10 * time.Second)
				bad := store.HopRef{Kind: store.DatasetHop, Ref: tableRef("t00003")}
				failed := 0
				st.mu.Lock()
				st.topics[bad.Ref], st.topics[tableRef("t00005")] = true, true
				st.fails = func(refs []store.HopRef) error {
					if slices.Contains(refs, bad) && failed < times {
						failed++
						return errRead
					}
					return nil
				}
				st.mu.Unlock()
				time.Sleep(64 * time.Minute)
				skipped := strings.Count(log.String(), "could not be compared")
				differ := log.count("ERROR") - skipped
				if want := map[string][3]int{"once": {1, 0, 2}, "always": {3, 1, 1}}[name]; [3]int{failed, skipped, differ} != want {
					t.Errorf("failed %d times, %d parts passed over, %d hops reported, want %v:\n%s", failed, skipped, differ, want, log.String())
				}
			})
		})
	}
}
