// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

type storeHop = store.HopRef

var errRead = errors.New("the read took too long")

// lab is a store whose reads a test counts, delays or fails.
type lab struct {
	store.Store
	reads atomic.Int64
	// away fails every read, behind those of the list from a cursor, and
	// lose makes the next one ask for everything to be loaded.
	away, behind, lose atomic.Bool
	// owners is asked before each read of the owners, and may change them.
	owners func(map[store.HopRef]string) error
	// silent fails every read of the list.
	silent atomic.Bool
	// hops is asked before each read of hops.
	hops func([]store.HopRef) error
	// listed is called after each read of the list.
	listed func()
}

func (l *lab) Changed(ctx context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	l.reads.Add(1)
	if l.away.Load() {
		return nil, "", false, store.ErrUnavailable
	}
	if l.silent.Load() || l.behind.Load() && since != "" {
		return nil, "", false, errRead
	}
	if l.lose.CompareAndSwap(true, false) {
		since = ""
	}
	hops, next, whole, err := l.Store.Changed(ctx, since)
	if l.listed != nil {
		l.listed()
	}
	return hops, next, whole, err
}

func (l *lab) Owners(ctx context.Context) (map[store.HopRef]string, error) {
	if l.away.Load() {
		return nil, store.ErrUnavailable
	}
	owners, err := l.Store.Owners(ctx)
	if err == nil && l.owners != nil {
		err = l.owners(owners)
	}
	return owners, err
}

func (l *lab) Hops(ctx context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	if l.away.Load() {
		return store.Hops{}, store.ErrUnavailable
	}
	if l.hops != nil {
		if err := l.hops(refs); err != nil {
			return store.Hops{}, err
		}
	}
	return l.Store.Hops(ctx, refs, limit)
}

func (l *lab) Teams(ctx context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	if l.away.Load() {
		return nil, store.ErrUnavailable
	}
	return l.Store.Teams(ctx, refs)
}

func (l *lab) Read(ctx context.Context, f func(context.Context, store.Reader) error) error {
	if l.away.Load() {
		return store.ErrUnavailable
	}
	return l.Store.Read(ctx, f)
}

// keep is a source over st kept level for the length of a synctest bubble.
func keep(t *testing.T, st store.Store, refresh time.Duration) *storesrc.Source {
	t.Helper()
	s := storesrc.New(st, health.Defaults(), refresh, time.Now)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Keep(ctx, slog.New(slog.DiscardHandler))
	}()
	t.Cleanup(func() { stop(); <-done })
	return s
}

// row records jobs in a row, each reading the table of the one before, and
// returns the store with what records run n of job i.
func row(t testing.TB, st store.Store, jobs int) func(i, n int) {
	t.Helper()
	b := struct{ sync.Mutex }{}
	run := func(i, n int) {
		b.Lock()
		defer b.Unlock()
		at, rows := boardNow.Add(-time.Hour).Add(time.Duration(n)*time.Second), int64(n)
		in, out := tableRef(fmt.Sprintf("t%05d", i)), tableRef(fmt.Sprintf("t%05d", i+1))
		r := store.Record{Key: fmt.Sprintf("%d-%d", i, n), ReceivedAt: at, Time: at, Team: "team-a",
			Job:      &store.JobClaim{Ref: jobRef("team-a", fmt.Sprintf("job%05d", i)), Kind: store.Batch},
			Run:      &store.RunUpdate{ID: fmt.Sprintf("%08x-0000-7000-8000-%012x", i, n), Type: lineage.Complete, Rows: &rows},
			Datasets: []store.Dataset{{Ref: in, Team: "team-a"}, {Ref: out, Team: "team-a"}},
			Edges:    []store.EdgeClaim{{Dataset: in, Access: store.Reads}, {Dataset: out, Access: store.Writes}}}
		if ok, err := st.Record(ctx, r); err != nil || !ok {
			t.Errorf("recording run %d of job %d: %v %v", n, i, ok, err)
		}
	}
	for i := range jobs {
		run(i, 1)
	}
	return run
}

func text(t testing.TB, v any, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shown is what a viewer who asks now is sent.
func shown(t testing.TB, s *storesrc.Source) string {
	t.Helper()
	j, err := s.Journey(ctx, view.Everything(), storesrc.DatasetID(tableRef("t00003")), journey.Both, 5)
	list, err2 := s.Summaries(ctx, view.Everything())
	return text(t, j, err) + text(t, list, err2)
}

// asReference is what s would be sent by the reference at the time s is
// level with.
func asReference(t testing.TB, s *storesrc.Source) string {
	t.Helper()
	return shownBy(t, storesrc.Reference{Source: s})
}

func shownBy(t testing.TB, r storesrc.Reference) string {
	t.Helper()
	j, err := r.Journey(ctx, view.Everything(), storesrc.DatasetID(tableRef("t00003")), journey.Both, 5)
	list, err2 := r.Summaries(ctx, view.Everything())
	return text(t, j, err) + text(t, list, err2)
}

// clock is a time that a test moves.
type clock struct{ atomic.Int64 }

func (c *clock) now() time.Time { return boardNow.Add(time.Duration(c.Load())) }

func (c *clock) add(d time.Duration) { c.Add(int64(d)) }

func TestNothingIsDrawnBeforeTheLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &lab{Store: memory.New()}
		row(t, st, 5)
		st.away.Store(true)
		s := keep(t, st, time.Hour)
		time.Sleep(time.Minute)
		if err := s.Ready(ctx); !errors.Is(err, journey.ErrUnavailable) {
			t.Fatalf("ready with nothing loaded: %v", err)
		}
		root := storesrc.DatasetID(tableRef("t00003"))
		if _, err := s.Journey(ctx, view.Everything(), root, journey.Both, 5); !errors.Is(err, journey.ErrUnavailable) {
			t.Errorf("journey: %v", err)
		}
		if _, err := s.Summaries(ctx, view.Everything()); !errors.Is(err, journey.ErrUnavailable) {
			t.Errorf("summaries: %v", err)
		}
		if _, err := s.History(ctx, view.Everything(), root); !errors.Is(err, journey.ErrUnavailable) {
			t.Errorf("history: %v", err)
		}
		st.away.Store(false)
		time.Sleep(2 * time.Second)
		if err := s.Ready(ctx); err != nil {
			t.Fatalf("two seconds after the store came back: %v", err)
		}
		if n := strings.Count(shown(t, s), `"role":`); n != 11 {
			t.Errorf("%d hops drawn, want the 11 there are and none listed", n)
		}
	})
}

// limited is a store whose list says to load everything once more than most
// events came since the last read of it.
type limited struct {
	*lab
	most, since atomic.Int64
	asked       atomic.Int64
}

func (l *limited) Changed(ctx context.Context, at store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	if l.since.Swap(0) > l.most.Load() {
		at = ""
		l.asked.Add(1)
	}
	return l.lab.Changed(ctx, at)
}

// Each hop read brings a change to another, so there is never a moment
// without one. A load that reads the list at its end only is told to start
// again each time.
func TestALoadEndsWhateverArrives(t *testing.T) {
	const jobs = 1300
	open := func() (*limited, *atomic.Int64) {
		st := &limited{lab: &lab{Store: memory.New()}}
		run := row(t, st.Store, jobs)
		st.most.Store(1100)
		read, n := &atomic.Int64{}, 1
		var mu sync.Mutex
		st.hops = func(refs []store.HopRef) error {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range refs {
				if r.Kind == store.JobHop {
					i := int(read.Add(1)-1) % jobs
					if i == 0 {
						n++
					}
					run(jobs-1-i, n)
					st.since.Add(1)
				}
			}
			return nil
		}
		return st, read
	}

	st, _ := open()
	at, ended := store.Cursor(""), false
	for range 10 {
		_, next, whole, err := st.Changed(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		if ended = !whole; ended {
			break
		}
		owners, err := st.Owners(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Hops(ctx, slices.Collect(maps.Keys(owners)), 1); err != nil {
			t.Fatal(err)
		}
		at = next
	}
	if ended {
		t.Fatal("a load that reads the list at its end only ended: the test shows nothing")
	}

	st, read := open()
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now)
	turns := 0
	for ; s.Ready(ctx) != nil; turns++ {
		if turns == 20 {
			t.Fatalf("no graph after %d turns and %d jobs read", turns, read.Load())
		}
		if !s.Turn(ctx) {
			t.Fatal("a turn failed")
		}
	}
	if n := read.Load(); n < jobs || n > 2*jobs+1000 {
		t.Errorf("%d jobs read, want each of the %d once or twice", n, jobs)
	}
	if n := st.asked.Load(); n != 0 {
		t.Errorf("the list asked for a load %d times", n)
	}
	st.hops = nil
	s.Level(ctx)
	if got, want := shown(t, s.Source), asReference(t, s.Source); got != want {
		t.Errorf("after the changes stopped:\n got %s\nwant %s", got, want)
	}
}

// What came while each hop was read once is read before the graph is drawn,
// which is then no older than the last turns of the load.
func TestALoadCatchesUpBeforeItIsDrawn(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	// Six turns with no room left in the last: one read names 250 jobs, and
	// the tables take two of the first four.
	const jobs = 5500
	run := row(t, st, jobs)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	turns := 0
	for s.Ready(ctx) != nil {
		if turns++; turns > 10 {
			t.Fatal("no graph after 10 turns")
		}
		c.add(time.Minute)
		if !s.Turn(ctx) {
			t.Fatal("a turn failed")
		}
		run(0, 1+turns)
	}
	list, err := s.Source.Summaries(ctx, view.Everything())
	if err != nil {
		t.Fatal(err)
	}
	if old := c.now().Sub(list.ObservedAt); turns < 6 || old > 2*time.Minute {
		t.Errorf("the first graph drawn, after %d turns of a minute, is %v old", turns, old)
	}
}

// While everything is loaded again, the graph from before is drawn as it
// was, and then the new one, whole.
func TestTheOldGraphIsDrawnUntilTheNewOneIsWhole(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	const jobs = 2100
	run := row(t, st, jobs)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	before := shown(t, s.Source)
	if before != asReference(t, s.Source) {
		t.Fatal("not drawn as the reference")
	}
	for i := range jobs {
		run(i, 2)
	}
	st.lose.Store(true)
	for turn := range 10 {
		c.add(time.Second)
		if turn == 2 {
			st.lose.Store(true) // and once more in the middle
		}
		if !s.Turn(ctx) {
			t.Fatal("a turn failed")
		}
		got := shown(t, s.Source)
		if got == before {
			continue
		}
		if turn < 4 {
			t.Fatalf("turn %d draws a graph that cannot be whole", turn)
		}
		if want := asReference(t, s.Source); got != want {
			t.Fatalf("turn %d:\n got %s\nwant %s", turn, got, want)
		}
		return
	}
	t.Fatal("the new graph is never drawn")
}

// logged is the lines at error or above, and warnings.
func logged(b *strings.Builder, level string) int { return strings.Count(b.String(), "level="+level) }

func TestTheStoreAwayLeavesTheGraphAsItWas(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	const jobs = 2100
	run := row(t, st, jobs)
	var log strings.Builder
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(slog.New(slog.NewTextHandler(&log, nil)))
	s.Level(ctx)
	before := shown(t, s.Source)
	st.away.Store(true)
	for i := range jobs {
		run(i, 2)
	}
	for range 30 {
		c.add(time.Minute)
		if s.Turn(ctx) {
			t.Fatal("a turn succeeded with the store away")
		}
		if got := shown(t, s.Source); got != before {
			t.Fatalf("with the store away:\n got %s\nwant %s", got, before)
		}
	}
	if err := s.Ready(ctx); err != nil {
		t.Errorf("not ready with the store away: %v", err)
	}
	if logged(&log, "WARN") != 1 {
		t.Errorf("want one warning:\n%s", &log)
	}
	st.away.Store(false)
	observed := func() time.Time {
		t.Helper()
		list, err := s.Source.Summaries(ctx, view.Everything())
		if err != nil {
			t.Fatal(err)
		}
		return list.ObservedAt
	}
	// Two more turns are needed for what came meanwhile. Until then a job
	// may be shown as it was before.
	for turn := range 3 {
		c.add(time.Second)
		if !s.Turn(ctx) {
			t.Fatal("a turn failed with the store back")
		}
		if got, want := observed().Equal(boardNow), turn < 2; got != want {
			t.Errorf("turn %d after the store came back: observed at %v", turn, observed())
		}
	}
	if got, want := shown(t, s.Source), asReference(t, s.Source); got != want {
		t.Errorf("with the store back:\n got %s\nwant %s", got, want)
	}
	if logged(&log, "WARN") != 1 || strings.Count(log.String(), "read again") != 1 {
		t.Errorf("want one line more:\n%s", &log)
	}
}

func TestAHopThatCannotBeRead(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	const jobs = 40
	run := row(t, st, jobs)
	broken := store.HopRef{Kind: store.JobHop, Ref: jobRef("team-a", "job00002")}
	var fails atomic.Bool
	st.hops = func(refs []store.HopRef) error {
		for _, r := range refs {
			if fails.Load() && r == broken {
				return errRead
			}
		}
		return nil
	}
	var log strings.Builder
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(slog.New(slog.NewTextHandler(&log, nil)))
	turns := func(n int) {
		for range n {
			c.add(time.Second)
			s.Turn(ctx)
		}
	}
	observed := func(what string, within time.Duration) {
		t.Helper()
		list, err := s.Source.Summaries(ctx, view.Everything())
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if old := c.now().Sub(list.ObservedAt); old > within {
			t.Errorf("%s: drawn as %v ago", what, old)
		}
	}
	rows := func(what, job string, n int) {
		t.Helper()
		h, err := s.Source.Journey(ctx, view.Everything(), storesrc.JobID(jobRef("team-a", job)), journey.Both, 1)
		if err != nil {
			t.Fatalf("%s: %s is not drawn: %v", what, job, err)
		}
		if len(h.Hops) != 3 {
			t.Errorf("%s: %s is drawn with %d hops, want its two tables too", what, job, len(h.Hops))
		}
		for _, hop := range h.Hops {
			if hop.Name == job && runOf(hop) != n {
				t.Errorf("%s: %s shows run %d, want %d", what, job, runOf(hop), n)
			}
		}
	}
	s.Level(ctx)
	rows("at first", "job00002", 1)
	fails.Store(true)
	for i := range jobs {
		run(i, 2)
	}
	turns(20)
	observed("one hop fails", 2*time.Second)
	rows("one hop fails", "job00002", 1)
	rows("one hop fails", "job00003", 2)
	id := storesrc.JobID(broken.Ref)
	if n := strings.Count(log.String(), id); n != 1 || logged(&log, "ERROR") != 1 || strings.Contains(log.String(), "job00002") {
		t.Errorf("want one error with the hop's ID, and no name:\n%s", &log)
	}

	// No comparison takes it for a hop changed by hand.
	for range storesrc.Parts {
		if !s.Compare(ctx, s.NextPart()) {
			t.Fatal("a comparison failed")
		}
	}
	if logged(&log, "ERROR") != 1 {
		t.Errorf("reported again by a comparison:\n%s", &log)
	}

	// A load goes on without it, and keeps what was known of it.
	for i := range jobs {
		run(i, 3)
	}
	st.lose.Store(true)
	turns(20)
	observed("loaded without it", 2*time.Second)
	rows("loaded without it", "job00002", 1)
	rows("loaded without it", "job00003", 3)

	fails.Store(false)
	turns(61)
	if got, want := shown(t, s.Source), asReference(t, s.Source); got != want {
		t.Errorf("once it can be read:\n got %s\nwant %s", got, want)
	}
}

// What Kept says is there to read at any time, in the middle of a read of the
// store too.
func TestKeptSaysHowTheGraphStands(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 100)
	broken := store.HopRef{Kind: store.JobHop, Ref: jobRef("team-a", "job00002")}
	other := store.HopRef{Kind: store.JobHop, Ref: jobRef("team-a", "job00050")}
	var s *storesrc.Level
	var fails bool
	// alone counts the reads of broken alone, and late makes the next read
	// of other fail.
	var alone atomic.Int64
	var late atomic.Bool
	var takes time.Duration
	st.hops = func(refs []store.HopRef) error {
		s.Kept()
		c.add(takes)
		if fails && slices.Contains(refs, broken) {
			if len(refs) == 1 {
				alone.Add(1)
			}
			return errRead
		}
		if slices.Contains(refs, other) && late.CompareAndSwap(true, false) {
			return errRead
		}
		return nil
	}
	s = storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	// until makes turns until done, and checks how many hops are unread
	// after each once some are.
	until := func(what string, unread int, done func(storesrc.Kept) bool) storesrc.Kept {
		t.Helper()
		for range 40 {
			c.add(time.Second)
			s.Turn(ctx)
			k := s.Kept()
			if list, err := s.Source.Summaries(ctx, view.Everything()); err == nil && !list.ObservedAt.Equal(k.Level) {
				t.Fatalf("%s: level as of %v, and drawn as of %v", what, k.Level, list.ObservedAt)
			}
			if unread >= 0 && k.Unread != unread {
				t.Fatalf("%s: %d unread, want %d", what, k.Unread, unread)
			}
			if done(k) {
				return k
			}
		}
		t.Fatalf("%s: not after 40 turns, %+v", what, s.Kept())
		return storesrc.Kept{}
	}
	if k := s.Kept(); k != (storesrc.Kept{}) {
		t.Errorf("before any turn: %+v", k)
	}
	takes = time.Second // for the one read that 100 jobs need
	k := until("the first load", 0, func(k storesrc.Kept) bool {
		if (s.Ready(ctx) == nil) == k.Level.IsZero() {
			t.Fatalf("ready: %v, and %+v", s.Ready(ctx), k)
		}
		return !k.Level.IsZero()
	})
	if k.Loads != 1 || k.Behind != 0 || k.Took != takes {
		t.Errorf("after the first load: %+v, want one of %v", k, takes)
	}
	takes = 0
	s.Level(ctx)

	st.away.Store(true)
	at := s.Kept().Level
	for range 5 {
		c.add(time.Minute)
		s.Turn(ctx)
	}
	if k := s.Kept(); !k.Level.Equal(at) {
		t.Errorf("with the store away, level as of %v, want %v", k.Level, at)
	}
	st.away.Store(false)
	until("the store is back", 0, func(k storesrc.Kept) bool { return k.Level.Equal(c.now()) })

	fails = true
	st.lose.Store(true)
	k = until("a load that cannot read one hop", -1, func(k storesrc.Kept) bool { return k.Loads == 2 })
	if k.Unread != 1 {
		t.Errorf("%d unread, want 1", k.Unread)
	}

	// With the owners unknown too the hop is hidden from everybody, and
	// counts as before. The rest is still followed.
	st.owners = func(map[store.HopRef]string) error { return errRead }
	c.add(6 * time.Minute)
	until("the owners cannot be read", 1, func(k storesrc.Kept) bool { return k.Level.Equal(c.now()) })
	if _, err := s.Source.Journey(ctx, view.Everything(), storesrc.JobID(broken.Ref), journey.Both, 1); !errors.Is(err, journey.ErrNotFound) {
		t.Errorf("the hop is drawn, or fails otherwise: %v", err)
	}
	st.owners = nil
	at = s.Kept().Level
	st.silent.Store(true)
	for range 6 {
		c.add(time.Minute)
		s.Turn(ctx)
	}
	if k := s.Kept(); !k.Level.Equal(at) || k.Unread != 1 {
		t.Errorf("with the list alone unread: %+v, want level as of %v and one hop unread", k, at)
	}
	st.silent.Store(false)
	c.add(time.Hour)
	st.lose.Store(true)
	alone.Store(0)
	// The load goes on after broken is set aside in it, since a read of
	// other fails in the turn that does so.
	n, asked := 1, false
	until("another", 1, func(k storesrc.Kept) bool {
		n++
		run(50, n)
		if !asked && alone.Load() == 3 {
			asked = true
			late.Store(true)
		}
		return k.Loads == 3
	})
	if !asked || late.Load() {
		t.Error("the load did not outlast the hop that cannot be read")
	}

	c.add(time.Hour)
	st.behind.Store(true)
	k = until("a load without the list", 1, func(k storesrc.Kept) bool { return k.Behind == 1 })
	if k.Loads != 3 {
		t.Errorf("%d loads level, want 3", k.Loads)
	}
	st.behind.Store(false)
	fails = false
	c.add(time.Hour)
	until("all can be read", -1, func(k storesrc.Kept) bool { return k.Unread == 0 && k.Level.Equal(c.now()) })
}

// A read that failed because the store went away is made again as it was; one
// that failed while the store was there is cut in four.
func TestOnlyAReadThatFailsAloneIsCutUp(t *testing.T) {
	st := &lab{Store: memory.New()}
	row(t, st, 200)
	var mu sync.Mutex
	var sizes []int
	fail := true
	st.hops = func(refs []store.HopRef) error {
		mu.Lock()
		defer mu.Unlock()
		sizes = append(sizes, len(refs))
		if fail {
			return errRead
		}
		return nil
	}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now)
	s.Turn(ctx)
	st.away.Store(true)
	s.Turn(ctx)
	st.away.Store(false)
	s.Turn(ctx)
	fail = false
	s.Turn(ctx)
	slices.Sort(sizes)
	if want := []int{98, 101, 101, 101, 401, 401}; !slices.Equal(sizes, want) {
		t.Errorf("reads of %v hops, want %v", sizes, want)
	}
	if err := s.Ready(ctx); err != nil {
		t.Error(err)
	}
}

// The list cannot be read from the cursor any more, and can from none.
func TestAListTooLongToReadIsLoadedInstead(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 5)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	st.behind.Store(true)
	run(3, 2)
	before := shown(t, s.Source)
	for i := range 2 {
		c.add(time.Second)
		if s.Turn(ctx) || shown(t, s.Source) != before {
			t.Fatalf("failure %d is taken for a list that cannot be read", i+1)
		}
	}
	c.add(time.Second)
	s.Turn(ctx)
	if got, want := shown(t, s.Source), asReference(t, s.Source); got == before || got != want {
		t.Errorf("after three failures:\n got %s\nwant %s", got, want)
	}
}

// Viewers draw while runs are recorded, everything of a job is pruned and
// everything is loaded again. Each sees the runs of a job in order, and the
// time of a graph never goes back.
func TestNoViewerIsShownAnOlderGraph(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	const jobs = 300
	run := row(t, st, jobs)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	job := storesrc.JobID(jobRef("team-a", "job00002"))
	done := make(chan struct{})
	var drawn atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			var at time.Time
			last := 0
			for {
				select {
				case <-done:
					return
				default:
				}
				j, err := s.Source.Journey(ctx, view.Everything(), job, journey.Both, 3)
				if err != nil {
					t.Errorf("drawing: %v", err)
					return
				}
				n := 0
				for _, h := range j.Hops {
					if h.ID == job {
						n = runOf(h)
					}
				}
				if n < last || j.ObservedAt.Before(at) {
					t.Errorf("run %d at %v is drawn after run %d at %v", n, j.ObservedAt, last, at)
					return
				}
				at, last = j.ObservedAt, n
				if _, err := s.Source.Summaries(ctx, view.Viewer{Teams: []string{"team-b"}}); err != nil {
					t.Errorf("listing: %v", err)
				}
				drawn.Add(1)
			}
		})
	}
	turn := 0
	for n := 2; (n < 60 || drawn.Load() < 400) && !t.Failed(); n++ {
		for i := range 20 {
			run((n*20+i)%jobs, n*2)
		}
		run(2, n*2+1)
		switch turn++; {
		case turn%7 == 0:
			st.lose.Store(true)
		case turn%5 == 0:
			if _, err := st.Prune(ctx, boardNow.Add(-time.Hour).Add(time.Duration(n)*time.Second).Add(storetest.Keep.Hops), storetest.Keep); err != nil {
				t.Fatal(err)
			}
		}
		c.add(time.Second)
		if turn%11 == 0 {
			c.add(-10 * time.Second) // the clock is set back
		}
		if !s.Turn(ctx) {
			t.Fatal("a turn failed")
		}
	}
	close(done)
	wg.Wait()
	t.Logf("%d drawings beside %d turns", drawn.Load(), turn)
}

// runOf is the rows its last run wrote, which row makes the run's number.
func runOf(h journey.Hop) int {
	for _, n := range h.Detail.Numbers {
		if n.Label == "rows written" {
			rows, _ := strconv.Atoi(n.Value)
			return rows
		}
	}
	return 0
}

// two is a store that becomes another one.
type two struct {
	store.Store
	other  store.Store
	second atomic.Bool
}

func (s *two) at() store.Store {
	if s.second.Load() {
		return s.other
	}
	return s.Store
}

func (s *two) Changed(ctx context.Context, at store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	return s.at().Changed(ctx, at)
}
func (s *two) Owners(ctx context.Context) (map[store.HopRef]string, error) {
	return s.at().Owners(ctx)
}
func (s *two) Hops(ctx context.Context, refs []store.HopRef, n int) (store.Hops, error) {
	return s.at().Hops(ctx, refs, n)
}

// Two stores have one table in common. Whatever is drawn while the graph of
// one takes the place of the other's comes from one of them.
func TestNoDrawingMixesTwoGraphs(t *testing.T) {
	fill := func(name string) store.Store {
		b := &board{t: t, st: memory.New(), team: map[string]string{}}
		at := boardNow.Add(-time.Hour)
		b.team["shared"] = "team-a"
		for i := range 30 {
			table := fmt.Sprintf("%s.t%d", name, i)
			b.team[table] = "team-a"
			b.run("team-a", fmt.Sprintf("%s.in%d", name, i), store.Batch, storetest.RunID(i), at, []string{table}, []string{"shared"}, lineage.Complete, "", "")
		}
		return b.st
	}
	st := &two{Store: fill("one"), other: fill("two")}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, (&clock{}).now)
	s.Level(ctx)
	root := storesrc.DatasetID(tableRef("shared"))
	done := make(chan struct{})
	var seen [2]atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				j, err := s.Source.Journey(ctx, view.Everything(), root, journey.Both, 3)
				if err != nil {
					t.Errorf("drawing: %v", err)
					return
				}
				one, other := 0, 0
				for _, h := range j.Hops {
					switch {
					case strings.HasPrefix(h.Name, "one."):
						one++
					case strings.HasPrefix(h.Name, "two."):
						other++
					}
				}
				if one > 0 && other > 0 {
					t.Errorf("%d hops of one store and %d of the other", one, other)
					return
				}
				if one > 0 {
					seen[0].Add(1)
				} else if other > 0 {
					seen[1].Add(1)
				}
			}
		})
	}
	for i := 0; (i < 200 || seen[0].Load() < 50 || seen[1].Load() < 50) && !t.Failed(); i++ {
		st.second.Store(i%2 == 1)
		if !s.Turn(ctx) {
			t.Error("a turn failed")
			break
		}
	}
	close(done)
	wg.Wait()
}

func TestKeepEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &lab{Store: memory.New()}
		row(t, st, 5)
		s := storesrc.New(st, health.Defaults(), time.Hour, time.Now)
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		defer stop()
		s.Keep(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if n := st.reads.Load(); n < 9 || n > 11 {
			t.Errorf("%d reads of the list in 10 s, want one a second", n)
		}
	})
}

// The list cannot be read from any cursor but the zero one, for as long as
// this lasts. A load still ends, and another follows it, so the graph goes on
// being drawn anew.
func TestAGraphIsLoadedWhileTheListFails(t *testing.T) {
	for _, jobs := range []int{900, 3500} {
		t.Run(fmt.Sprint(jobs), func(t *testing.T) {
			st, c := &lab{Store: memory.New()}, &clock{}
			run := row(t, st, jobs)
			st.behind.Store(true)
			var log strings.Builder
			s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(slog.New(slog.NewTextHandler(&log, nil)))
			turns := func(what string, done func() bool) {
				t.Helper()
				for range 40 {
					c.add(time.Second)
					s.Turn(ctx)
					if done() {
						return
					}
				}
				t.Fatalf("%s: not after 40 turns", what)
			}
			observed := func() time.Time {
				t.Helper()
				list, err := s.Source.Summaries(ctx, view.Everything())
				if err != nil {
					t.Fatal(err)
				}
				return list.ObservedAt
			}
			start := c.now()
			turns("the first load", func() bool { return s.Ready(ctx) == nil })
			if at := observed(); at.Before(start) || at.After(start.Add(time.Second)) {
				t.Errorf("observed at %v, want when the load began, %v", at, start)
			}
			for n := 2; n < 5; n++ {
				for i := range jobs {
					run(i, n)
				}
				changed := c.now()
				turns("what changed", func() bool { return observed().After(changed) })
				if got, want := shown(t, s.Source), shownBy(t, storesrc.Reference{Source: s.Source}.At(observed())); got != want {
					t.Fatalf("change %d:\n got %s\nwant %s", n, got, want)
				}
			}
			if n := logged(&log, "WARN"); n > 12 {
				t.Errorf("%d warnings:\n%s", n, &log)
			}

			st.behind.Store(false)
			for range 40 {
				c.add(time.Second)
				s.Turn(ctx)
			}
			if got := c.now().Sub(observed()); got > time.Second {
				t.Errorf("once the list can be read, %v behind", got)
			}
		})
	}
}

// A store that asks for everything at each read of its list.
func TestALoadEndsThoughTheListAlwaysAsksForOne(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	row(t, st, 3500)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	for range 40 {
		c.add(time.Second)
		st.lose.Store(true)
		s.Turn(ctx)
		if s.Ready(ctx) == nil {
			return
		}
	}
	t.Fatal("no graph after 40 turns")
}

// What is noted after a hop was read in a load is read once more before the
// graph is drawn, though the turn that ends the first pass has no room for it.
func TestALoadReadsTwiceWhatChanged(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	// 2001 tables and 250 jobs are one read, so two turns read them all.
	run := row(t, st, 2000)
	var mu sync.Mutex
	early := -1
	st.hops = func(refs []store.HopRef) error {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range refs {
			if r.Kind == store.JobHop && early < 0 {
				early, _ = strconv.Atoi(strings.TrimPrefix(r.Name, "job"))
			}
		}
		return nil
	}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Turn(ctx)
	if s.Ready(ctx) == nil {
		t.Fatal("loaded in one turn: the test shows nothing")
	}
	run(early, 2)
	for turns := 1; s.Ready(ctx) != nil; turns++ {
		if turns == 5 || !s.Turn(ctx) {
			t.Fatal("not loaded")
		}
	}
	id := storesrc.JobID(jobRef("team-a", fmt.Sprintf("job%05d", early)))
	j, err := s.Source.Journey(ctx, view.Everything(), id, journey.Upstream, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range j.Hops {
		if h.ID == id && runOf(h) != 2 {
			t.Errorf("the first graph drawn shows run %d, want 2", runOf(h))
		}
	}
}

// A stream opened before everything is loaded again is told of what the new
// graph changes.
func TestAStreamFollowsTheNewGraph(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 5)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	told, next, stop := s.Source.Follow(storesrc.JobID(jobRef("team-a", "job00003")), journey.Both, 1)
	defer stop()
	if _, ok, err := next(ctx, view.Everything()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	<-told
	st.lose.Store(true)
	s.Level(ctx)
	if _, ok, err := next(ctx, view.Everything()); err != nil || ok || len(told) != 1 {
		t.Errorf("loaded again as it was: another to send %v, %v, told %d times", ok, err, len(told))
	}
	<-told
	run(3, 2)
	s.Level(ctx)
	if j, ok, err := next(ctx, view.Everything()); err != nil || !ok || len(told) != 1 || !slices.ContainsFunc(j.Hops, func(h journey.Hop) bool { return runOf(h) == 2 }) {
		t.Errorf("after a run: another to send %v, %v, told %d times", ok, err, len(told))
	}
}

// A list that fails now and then, and answers in between, is only read again.
func TestAListThatFailsNowAndThenIsFollowed(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 5)
	var log strings.Builder
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).LogTo(slog.New(slog.NewTextHandler(&log, nil)))
	s.Level(ctx)
	for n := range 5 {
		run(n, 2)
		st.behind.Store(true)
		for range 2 {
			c.add(time.Second)
			s.Turn(ctx)
		}
		st.behind.Store(false)
		c.add(time.Second)
		s.Level(ctx)
	}
	if n := strings.Count(log.String(), "reading every hop"); n != 1 {
		t.Errorf("loaded %d times, want once:\n%s", n, &log)
	}
	if got, want := shown(t, s.Source), shownBy(t, storesrc.Reference{Source: s.Source}); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

// Reads of some hops take as long as a read may and then fail. The others go
// on being read meanwhile, and afterwards.
func TestCostlyHopsDoNotHoldBackTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &heavy{Store: memory.New(), jobs: func(r store.HopRef) bool { return r.Kind == store.JobHop && r.Name < "job00040" }}
		run := row(t, st, 300)
		s := keep(t, st, time.Hour)
		// From here on the test acts between two turns.
		time.Sleep(3*time.Second + 500*time.Millisecond)
		st.on.Store(true)
		for i := range 40 {
			run(i, 2)
		}
		time.Sleep(2 * time.Second)
		id := storesrc.JobID(jobRef("team-a", "job00200"))
		shows := func(n int, within time.Duration) {
			t.Helper()
			run(200, n)
			time.Sleep(within)
			j, err := s.Journey(t.Context(), view.Everything(), id, journey.Both, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range j.Hops {
				if h.ID == id && runOf(h) != n {
					t.Errorf("run %d is not shown after %v", n, within)
				}
			}
		}
		for n := 2; n < 6; n++ {
			shows(n, 13*time.Second)
		}
		// Once they are set back, they cost the others little.
		time.Sleep(20 * time.Minute)
		late := 0
		for n := 6; n < 66; n++ {
			run(200, n)
			time.Sleep(3 * time.Second)
			j, err := s.Journey(t.Context(), view.Everything(), id, journey.Both, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range j.Hops {
				if h.ID == id && runOf(h) != n {
					late++
				}
			}
		}
		if late > 20 {
			t.Errorf("%d of 60 runs were not shown after 3 seconds", late)
		}
		st.on.Store(false)
		time.Sleep(3 * time.Minute)
		list, err := s.Summaries(t.Context(), view.Everything())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := shown(t, s), shownBy(t, storesrc.Reference{Source: s}.At(list.ObservedAt)); got != want {
			t.Errorf("once they can be read:\n got %s\nwant %s", got, want)
		}
	})
}

// Whatever the list asks for, loads are under way a quarter of the time at
// most, and begin a minute apart at least. What is drawn stays drawn, as of
// the load before, and is level soon after the list can be followed again.
func TestLoadsLeaveTimeBetweenThem(t *testing.T) {
	for _, tc := range []struct {
		name         string
		read         time.Duration
		least, most  int
		lose, behind bool
	}{
		{"every read of the list asks for a load", 0, 25, 31, true, false},
		{"and reading a hop takes long", time.Minute, 5, 9, true, false},
		{"the list cannot be followed", 0, 25, 31, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := &lab{Store: memory.New()}
				run := row(t, st, 5)
				var trouble atomic.Bool
				st.listed = func() { st.lose.Store(tc.lose && trouble.Load()) }
				var mu sync.Mutex
				var read time.Duration
				jobs := map[storeHop]int{}
				st.hops = func(refs []store.HopRef) error {
					mu.Lock()
					for _, r := range refs {
						jobs[r]++
					}
					read += tc.read
					mu.Unlock()
					time.Sleep(tc.read)
					return nil
				}
				s := keep(t, st, time.Hour)
				time.Sleep(2*time.Minute + 500*time.Millisecond)
				trouble.Store(true)
				st.lose.Store(tc.lose)
				st.behind.Store(tc.behind)
				one := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}
				count := func() (int, time.Duration) {
					mu.Lock()
					defer mu.Unlock()
					return jobs[one], read
				}
				reads, spent := count()
				const long = 30 * time.Minute
				begun := time.Now()
				for time.Since(begun) < long {
					time.Sleep(10 * time.Second)
					if err := s.Ready(ctx); err != nil {
						t.Fatal(err)
					}
				}
				after, late := count()
				if n := after - reads; n < tc.least || n > tc.most {
					t.Errorf("a job was read %d times in %v, want %d to %d", n, long, tc.least, tc.most)
				}
				if spent = late - spent; spent > long*3/10 {
					t.Errorf("%v of %v spent reading", spent, long)
				}
				list, err := s.Summaries(ctx, view.Everything())
				if err != nil {
					t.Fatal(err)
				}
				if old := time.Since(list.ObservedAt); old > 5*time.Minute {
					t.Errorf("what is drawn is %v old", old)
				}

				trouble.Store(false)
				st.lose.Store(false)
				st.behind.Store(false)
				run(3, 9)
				time.Sleep(5 * time.Minute)
				j, err := s.Journey(ctx, view.Everything(), storesrc.JobID(one.Ref), journey.Both, 1)
				if err != nil {
					t.Fatal(err)
				}
				if old := time.Since(j.ObservedAt); old > 2*time.Second {
					t.Errorf("once the list can be followed, what is drawn is %v old", old)
				}
				for _, h := range j.Hops {
					if h.Name == one.Name && runOf(h) != 9 {
						t.Errorf("once the list can be followed, run %d is shown, want 9", runOf(h))
					}
				}
			})
		})
	}
}

// A store put back to an earlier day is read at once, when the last load is
// long over.
func TestALoneLoadDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &lab{Store: memory.New()}
		row(t, st, 5)
		var named atomic.Int64
		st.hops = func([]store.HopRef) error { named.Add(1); return nil }
		keep(t, st, time.Hour)
		time.Sleep(90*time.Second + 500*time.Millisecond)
		before := named.Load()
		st.lose.Store(true)
		time.Sleep(2 * time.Second)
		if named.Load() == before {
			t.Error("nothing was loaded two seconds later")
		}
	})
}

// Hops that went to another team are hidden from everybody until they are
// read as that team's, whatever keeps them from being read.
func TestAHopIsNotShownToItsOldOwnerForLong(t *testing.T) {
	const (
		reads = iota // of hops fail for the one that moved
		loads        // are under way, and do not end
		blind        // as reads, and the owners cannot be read either
		gone         // as reads, and the store goes away
		named        // as blind, and a load is to begin
	)
	for _, tc := range []struct {
		name        string
		what        int
		from, until time.Duration
	}{
		{"it cannot be read", reads, 0, 63 * time.Second},
		{"a load is under way", loads, 0, 63 * time.Second},
		{"its owner cannot be read either", blind, 4 * time.Minute, 6 * time.Minute},
		{"and the store goes away", gone, 4 * time.Minute, 6 * time.Minute},
		{"and a load cannot begin", named, 4 * time.Minute, 6 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := &lab{Store: memory.New()}
				run := row(t, st, 6)
				moved := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}
				var fails, handed, unknown atomic.Bool
				st.hops = func(refs []store.HopRef) error {
					switch {
					case !fails.Load():
					case tc.what == loads:
						time.Sleep(time.Second)
						return errRead
					case slices.Contains(refs, moved):
						return errRead
					}
					return nil
				}
				st.owners = func(owners map[store.HopRef]string) error {
					if unknown.Load() {
						return errRead
					}
					if handed.Load() {
						owners[moved] = "team-b"
					}
					return nil
				}
				s := keep(t, st, time.Hour)
				time.Sleep(2*time.Minute + 500*time.Millisecond)
				a := view.Viewer{Teams: []string{"team-a"}}
				hops := func(id string) int {
					t.Helper()
					j, err := s.Journey(ctx, a, id, journey.Both, 1)
					if errors.Is(err, journey.ErrNotFound) {
						return 0
					}
					if err != nil {
						t.Fatal(err)
					}
					return len(j.Hops)
				}
				id, table := storesrc.JobID(moved.Ref), storesrc.DatasetID(tableRef("t00003"))
				if hops(id) != 3 || hops(table) != 3 {
					t.Fatalf("at first: %d and %d hops", hops(id), hops(table))
				}
				fails.Store(true)
				if tc.what == loads {
					st.lose.Store(true)
				} else {
					run(3, 2)
				}
				time.Sleep(20 * time.Second) // it is stuck by now
				handed.Store(true)
				unknown.Store(tc.what == blind || tc.what == named)
				st.lose.Store(tc.what == named)
				st.away.Store(tc.what == gone)
				time.Sleep(tc.from)
				if tc.from > 0 && hops(id) == 0 {
					t.Errorf("hidden within %v", tc.from)
				}
				time.Sleep(tc.until - tc.from)
				if n := hops(id); n != 0 {
					t.Errorf("shown with %d hops after %v", n, tc.until)
				}
				if n := hops(table); n != 2 {
					t.Errorf("its table is shown with %d hops, want itself and its other job", n)
				}

				fails.Store(false)
				handed.Store(false)
				unknown.Store(false)
				st.away.Store(false)
				time.Sleep(3 * time.Minute)
				if hops(id) != 3 {
					t.Errorf("once read, it is shown with %d hops", hops(id))
				}
			})
		})
	}
}

// moving is a lab in which a job goes to team-b when moved is set.
type moving struct {
	*lab
	hop   storeHop
	moved atomic.Bool
}

func (m *moving) Hops(ctx context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	h, err := m.lab.Hops(ctx, refs, limit)
	if err != nil || !m.moved.Load() {
		return h, err
	}
	for i := range h.Jobs {
		if h.Jobs[i].Ref == m.hop.Ref {
			h.Jobs[i].Team = "team-b"
		}
	}
	if _, ok := h.Teams[m.hop]; ok {
		h.Teams[m.hop] = "team-b"
	}
	for _, runs := range h.Runs {
		for i := range runs {
			if runs[i].Reason != "" && runs[i].ReasonJob == m.hop.Ref {
				runs[i].ReasonTeam = "team-b"
			}
		}
	}
	return h, nil
}

// How long the old team of a job sees it, and the reason a job of theirs took
// from it, for each way in which the reads of the store fail.
func TestHowLongAnOldOwnerSeesAJob(t *testing.T) {
	const (
		works     = "works"
		cursor    = "fails from the cursor"
		one       = "fails for that job"
		all       = "fails"
		soon      = 3 * time.Second
		minute    = 63 * time.Second
		unsure    = 7 * time.Minute
		unbounded = time.Duration(0) // the store cannot say who owns what
	)
	for _, loading := range []bool{false, true} {
		for _, list := range []string{works, cursor, all} {
			for _, owners := range []string{works, all} {
				for _, hops := range []string{works, one, all} {
					if loading && hops == works {
						continue // the load is over at once
					}
					most := minute
					switch {
					case owners == works && list == works && hops == works:
						most = soon
					case owners == works:
					case list == works && hops == works:
						most = soon
					case list == works:
						most = unsure
					case loading && list == cursor:
						// The load goes on, and ends without the job.
						most = unsure
					default:
						most = unbounded
					}
					t.Run(fmt.Sprintf("loading %v, list %s, owners %s, hops %s", loading, list, owners, hops), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							st := &moving{lab: &lab{Store: memory.New()}, hop: storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}}
							run := row(t, st.lab, 6)
							at := boardNow.Add(-time.Minute)
							failed := func(job, id string, u store.RunUpdate) {
								u.ID, u.Type = id, lineage.Fail
								if _, err := st.Record(ctx, store.Record{Key: id, ReceivedAt: at, Time: at, Team: "team-a", Job: &store.JobClaim{Ref: jobRef("team-a", job), Kind: store.Batch}, Run: &u}); err != nil {
									t.Fatal(err)
								}
							}
							failed("job00003", storetest.RunID(1), store.RunUpdate{Error: "disk full"})
							failed("below", storetest.RunID(2), store.RunUpdate{Parent: storetest.RunID(1), ParentJob: st.hop.Ref})
							var fails, ofOne, unknown atomic.Bool
							st.hops = func(refs []store.HopRef) error {
								if fails.Load() || ofOne.Load() && slices.Contains(refs, st.hop) {
									return errRead
								}
								return nil
							}
							st.owners = func(owned map[store.HopRef]string) error {
								if unknown.Load() {
									return errRead
								}
								if st.moved.Load() {
									owned[st.hop] = "team-b"
								}
								return nil
							}
							s := keep(t, st, time.Hour)
							time.Sleep(2*time.Minute + 500*time.Millisecond)
							seen := func() (job, reason bool) {
								t.Helper()
								j, err := s.Journey(ctx, ofA, storesrc.JobID(st.hop.Ref), journey.Both, 1)
								if err != nil && !errors.Is(err, journey.ErrNotFound) {
									t.Fatal(err)
								}
								job = err == nil && len(j.Hops) > 0
								j, err = s.Journey(ctx, ofA, storesrc.JobID(jobRef("team-a", "below")), journey.Both, 1)
								if errors.Is(err, journey.ErrNotFound) {
									return job, false
								}
								return job, strings.Contains(text(t, j, err), "disk full")
							}
							if job, reason := seen(); !job || !reason {
								t.Fatalf("at first the job is seen %v, its reason %v", job, reason)
							}
							if loading {
								fails.Store(true)
								st.lose.Store(true)
								time.Sleep(time.Second)
							}
							st.moved.Store(true)
							run(3, 2)
							fails.Store(hops == all)
							ofOne.Store(hops == one)
							unknown.Store(owners == all)
							st.behind.Store(list == cursor)
							st.silent.Store(list == all)
							wait := most
							if most == unbounded {
								wait = 30 * time.Minute
							}
							time.Sleep(wait)
							job, reason := seen()
							if most == unbounded {
								list, err := s.Summaries(ctx, view.Everything())
								if err != nil {
									t.Fatal(err)
								}
								if old := time.Since(list.ObservedAt); old < wait-5*time.Second {
									t.Errorf("what is drawn says it is %v old", old)
								}
								return
							}
							if job || reason {
								t.Errorf("after %v its old owner sees the job %v, its reason %v", wait, job, reason)
							}
						})
					})
				}
			}
		}
	}
}

// A job that went to another team during a load is not shown to its old one
// again by the graph loaded, for longer than a turn.
func TestALoadDoesNotBringAnOldOwnerBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &moving{lab: &lab{Store: memory.New()}, hop: storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}}
		row(t, st.lab, 600)
		var slow atomic.Bool
		st.hops = func(refs []store.HopRef) error {
			if slow.Load() && !slices.Contains(refs, st.hop) {
				time.Sleep(20 * time.Second)
			}
			return nil
		}
		st.owners = func(owned map[store.HopRef]string) error {
			if st.moved.Load() {
				owned[st.hop] = "team-b"
			}
			return nil
		}
		s := keep(t, st, time.Hour)
		time.Sleep(3*time.Minute + 500*time.Millisecond)
		seen := func() bool {
			_, err := s.Journey(ctx, ofA, storesrc.JobID(st.hop.Ref), journey.Both, 1)
			return err == nil
		}
		slow.Store(true)
		st.lose.Store(true)
		shown := time.Duration(0)
		for i := range 4 * 120 {
			time.Sleep(250 * time.Millisecond)
			if i == 40 {
				st.moved.Store(true) // the load has read it, and goes on
			}
			if i > 40 && seen() {
				shown += 250 * time.Millisecond
			}
		}
		if shown == 0 || shown > 25*time.Second {
			t.Errorf("its old owner saw it for %v", shown)
		}
	})
}
