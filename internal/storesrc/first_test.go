// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// heavy is a store in which a read of some jobs takes all the 5 seconds that
// Postgres is given, and fails: with their runs, or in any way when rows is
// set.
type heavy struct {
	store.Store
	jobs func(store.HopRef) bool
	on   atomic.Bool
	rows bool
}

func (h *heavy) Hops(ctx context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	if h.on.Load() && (limit > 0 || h.rows) && slices.ContainsFunc(refs, h.jobs) {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return store.Hops{}, errRead
	}
	time.Sleep(200 * time.Millisecond)
	return h.Store.Hops(ctx, refs, limit)
}

// However many jobs cannot be read, everything is served within a minute of
// when it would have been, what is missing is said where it is, and the other
// jobs are read soon after.
func TestTheFirstLoadDoesNotWaitForJobsThatCannotBeRead(t *testing.T) {
	const jobs = 3000
	load := func(t *testing.T, st store.Store) (*storesrc.Source, time.Duration) {
		start := time.Now()
		s := keep(t, st, time.Hour)
		for s.Ready(ctx) != nil {
			if time.Since(start) > 20*time.Minute {
				t.Fatal("not ready after 20 minutes")
			}
			time.Sleep(100 * time.Millisecond)
		}
		return s, time.Since(start)
	}
	for _, tc := range []struct {
		name string
		bad  func(i int) bool
		rows bool
		// within is how long after that the other hops are all read.
		within time.Duration
	}{
		{"one", func(i int) bool { return i == 3 }, false, 0},
		{"twenty", func(i int) bool { return i%150 == 3 }, false, time.Minute},
		{"half", func(i int) bool { return i%2 == 1 }, false, 5 * time.Minute},
		{"all but one", func(i int) bool { return i != 200 }, false, 3 * time.Minute},
		{"all", func(int) bool { return true }, false, 3 * time.Minute},
		{"one, its row too", func(i int) bool { return i == 3 }, true, 0},
		{"twenty, their rows too", func(i int) bool { return i%150 == 3 }, true, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := &heavy{Store: memory.New(), rows: tc.rows}
				run := row(t, st, jobs)
				st.jobs = func(r store.HopRef) bool {
					var i int
					_, err := fmt.Sscanf(r.Name, "job%d", &i)
					return err == nil && r.Kind == store.JobHop && tc.bad(i)
				}
				_, usual := load(t, st)
				st.on.Store(true)
				s, took := load(t, st)
				ready := time.Now()
				if late := took - usual; late > time.Minute || late < 10*time.Second {
					t.Errorf("ready %v later than without such a job, want a minute at most", late)
				}
				j, err := s.Journey(ctx, view.Everything(), storesrc.JobID(jobRef("team-a", "job00003")), journey.Both, 2)
				if err != nil {
					t.Fatal(err)
				}
				var said, drawn []string
				for _, h := range j.Hops {
					drawn = append(drawn, h.Name)
					if h.State == journey.StateUnknown && strings.HasSuffix(h.Detail.Reason, "not been read yet") {
						said = append(said, h.Name)
					}
				}
				for _, n := range []string{"job00002", "t00003", "job00003", "t00004", "job00004"} {
					if !slices.Contains(drawn, n) {
						t.Errorf("%s is not drawn, in %v", n, drawn)
					}
				}
				if len(j.Edges) != 4 {
					t.Errorf("%d edges, want 4", len(j.Edges))
				}
				for _, n := range []string{"job00003", "t00004"} {
					if !slices.Contains(said, n) {
						t.Errorf("%s does not say that runs were not read: %v do", n, said)
					}
				}
				label := map[bool]string{false: "BATCH", true: "JOB"}[tc.rows]
				if i := slices.IndexFunc(j.Hops, func(h journey.Hop) bool { return h.Name == "job00003" }); i < 0 || j.Hops[i].KindLabel != label {
					t.Errorf("the job is not drawn as %s", label)
				}
				if k := s.Kept(); k.Unread < 1 || k.Loads != 1 {
					t.Errorf("%+v, want some unread after one load", k)
				}

				bad := 0
				for i := range jobs {
					if tc.bad(i) {
						bad++
					}
				}
				for s.Kept().Unread > bad && time.Since(ready) < time.Hour {
					time.Sleep(time.Second)
				}
				t.Logf("served %v later, the other hops read %v after that", took-usual, time.Since(ready))
				if since := time.Since(ready); since > tc.within || s.Kept().Unread != bad {
					t.Errorf("%d jobs unread after %v, want the %d that cannot be read within %v", s.Kept().Unread, since, bad, tc.within)
				}

				// Others are followed meanwhile, and what is shown is not
				// held to be old.
				time.Sleep(2 * time.Minute)
				if old := time.Since(s.Kept().Level); old > 2*time.Minute {
					t.Errorf("drawn as %v ago", old)
				}
				if !tc.bad(200) {
					run(200, 2)
					time.Sleep(15 * time.Second) // two turns, each as long as its slowest read
					id := storesrc.JobID(jobRef("team-a", "job00200"))
					j, err := s.Journey(ctx, view.Everything(), id, journey.Both, 1)
					if err != nil {
						t.Fatal(err)
					}
					for _, h := range j.Hops {
						if h.ID == id && runOf(h) != 2 {
							t.Errorf("job 200 shows run %d, want 2", runOf(h))
						}
					}
				}
				st.on.Store(false)
				time.Sleep(25 * time.Minute)
				// Between two turns, so that both are of one time.
				for old := time.Duration(0); old < 500*time.Millisecond || old > 800*time.Millisecond; old = time.Since(s.Kept().Level) {
					time.Sleep(100 * time.Millisecond)
				}
				if got, want := shown(t, s), asLevel(t, s); got != want {
					t.Errorf("once they can be read:\n got %s\nwant %s", got, want)
				}
				if k := s.Kept(); k.Unread != 0 {
					t.Errorf("%d unread at the end", k.Unread)
				}
			})
		})
	}
}

// asLevel is what the reference shows as of the time s is level with.
func asLevel(t testing.TB, s *storesrc.Source) string {
	t.Helper()
	return shownBy(t, storesrc.Reference{Source: s}.At(s.Kept().Level))
}

// A team is told that a job of another, which writes its table, was not read
// yet, by the name it always reads for it. Neither that name nor what lies
// behind it is in any answer or in the log.
func TestWhatATeamIsToldOfHopsNotReadYet(t *testing.T) {
	for _, rows := range []bool{false, true} {
		t.Run(fmt.Sprintf("rows too %v", rows), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &board{t: t, st: memory.New(), topics: map[string]bool{}, team: map[string]string{"a.fed": "team-a", "b.secret": "team-b", "a.apart": "team-a"}}
				at := boardNow.Add(-time.Hour)
				b.run("team-b", "bcanary", store.Batch, storetest.RunID(1), at, []string{"b.secret"}, []string{"a.fed"}, lineage.Fail, "bcanary-reason", "")
				b.run("team-a", "mine", store.Batch, storetest.RunID(2), at, []string{"a.fed"}, []string{"a.apart"}, lineage.Complete, "", "")
				st := &heavy{Store: b.st, rows: rows, jobs: func(r store.HopRef) bool { return r.Kind == store.JobHop && r.Name == "bcanary" }}
				st.on.Store(true)
				var log strings.Builder
				s := storesrc.New(st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
				c, stop := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { defer close(done); s.Keep(c, slog.New(slog.NewTextHandler(&log, nil))) }()
				time.Sleep(20 * time.Minute)
				stop()
				<-done

				var all []string
				reasons := map[string]string{}
				boxes := 0
				for _, n := range []string{"a.fed", "a.apart"} {
					j, err := s.Journey(ctx, ofA, storesrc.DatasetID(tableRef(n)), journey.Both, 5)
					all = append(all, text(t, j, err))
					for _, h := range j.Hops {
						if h.Box != nil {
							boxes++
							continue
						}
						reasons[h.Name] = h.Detail.Reason
					}
				}
				list, err := s.Summaries(ctx, ofA)
				all = append(all, text(t, list, err))
				if want := "the runs of a job of team-b have not been read yet"; reasons["a.fed"] != want {
					t.Errorf("a.fed says %q, want %q", reasons["a.fed"], want)
				}
				if strings.Contains(reasons["a.apart"], "read yet") || boxes != 2 {
					t.Errorf("a.apart says %q, and %d boxes are drawn, want one in each journey", reasons["a.apart"], boxes)
				}
				for _, id := range []string{storesrc.JobID(jobRef("team-b", "bcanary")), storesrc.DatasetID(tableRef("b.secret"))} {
					if _, err := s.Journey(ctx, ofA, id, journey.Both, 1); !errors.Is(err, journey.ErrNotFound) {
						t.Errorf("a hidden hop: %v, want ErrNotFound", err)
					}
					all = append(all, "")
					if strings.Contains(strings.Join(all, ""), id) {
						t.Errorf("an answer holds the ID %s", id)
					}
				}
				for _, secret := range []string{"bcanary", "b.secret"} {
					if strings.Contains(strings.Join(all, "")+log.String(), secret) {
						t.Errorf("an answer or the log holds %q", secret)
					}
				}
				if !strings.Contains(log.String(), "not read yet") {
					t.Errorf("the log does not say that a hop was left:\n%s", &log)
				}
			})
		})
	}
}

// The five minutes after which a hop that cannot be read is hidden count from
// when its owner was last known, though a load ends in between.
func TestALoadDoesNotLengthenHowLongAnOwnerIsTrusted(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 6)
	broken := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}
	var fails, unknown bool
	var takes time.Duration
	st.hops = func(refs []store.HopRef) error {
		c.add(takes)
		if fails && slices.Contains(refs, broken) {
			return errRead
		}
		return nil
	}
	st.owners = func(map[store.HopRef]string) error {
		if unknown {
			return errRead
		}
		return nil
	}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	turn := func(d time.Duration) { c.add(d); s.Turn(ctx) }
	seen := func() bool {
		_, err := s.Source.Journey(ctx, ofA, storesrc.JobID(broken.Ref), journey.Both, 1)
		return err == nil
	}
	s.Level(ctx)
	turn(0)
	fails = true
	run(3, 2)
	for range 20 {
		turn(time.Second)
	}
	turn(time.Minute) // the owners are known here for the last time
	known := c.now()
	turn(time.Second)
	st.lose.Store(true)
	turn(time.Second) // the load names its hops
	unknown, takes = true, 15*time.Second
	for loads := s.Kept().Loads; s.Kept().Loads == loads; {
		turn(time.Second)
	}
	takes = 0
	if since := c.now().Sub(known); since < 2*time.Minute || since > 4*time.Minute+50*time.Second {
		t.Fatalf("the load ended %v after the owners were known: the test shows nothing", since)
	}
	turn(time.Second)
	if !seen() {
		t.Fatal("the hop is hidden before 5 minutes")
	}
	for c.now().Sub(known) < 5*time.Minute+4*time.Second {
		turn(2 * time.Second)
	}
	if seen() {
		t.Error("the hop is still seen, 5 minutes after its owner was last known")
	}
}

// A load that starts over in its middle does not hold the first journeys back
// for longer.
func TestALoadThatStartsOverDoesNotWaitLonger(t *testing.T) {
	took := func(again bool) time.Duration {
		st, c := &lab{Store: memory.New()}, &clock{}
		row(t, st, 6)
		var slow atomic.Bool
		st.hops = func([]store.HopRef) error {
			if slow.CompareAndSwap(true, false) {
				c.add(8 * time.Second)
			}
			return errRead
		}
		s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
		for n := 0; s.Ready(ctx) != nil && n < 20; n++ {
			if n == 3 {
				st.lose.Store(again)
			}
			slow.Store(true)
			s.Turn(ctx)
		}
		return time.Duration(c.Load())
	}
	once, twice := took(false), took(true)
	if once < 30*time.Second || once > 50*time.Second || twice > once+10*time.Second {
		t.Errorf("served after %v, and after %v when the load starts over", once, twice)
	}
}

// A job that goes to another team while the first load is under way, and cannot
// be read, is not shown to the team it had when the load began.
func TestAJobHandedOverDuringTheFirstLoadIsHidden(t *testing.T) {
	for _, handed := range []bool{false, true} {
		st, c := &lab{Store: memory.New()}, &clock{}
		row(t, st, 6)
		moved := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}
		asked := 0
		st.owners = func(owners map[store.HopRef]string) error {
			if asked++; handed && asked > 1 {
				owners[moved] = "team-b"
			}
			return nil
		}
		st.hops = func(refs []store.HopRef) error {
			if slices.Contains(refs, moved) {
				c.add(20 * time.Second)
				return errRead
			}
			return nil
		}
		s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
		for n := 0; s.Ready(ctx) != nil; n++ {
			if n == 20 {
				t.Fatal("not ready after 20 turns")
			}
			s.Turn(ctx)
		}
		_, err := s.Source.Journey(ctx, ofA, storesrc.JobID(moved.Ref), journey.Both, 1)
		if handed != errors.Is(err, journey.ErrNotFound) || !handed && err != nil {
			t.Errorf("handed over %v: its old team is given it with %v", handed, err)
		}
		j, err := s.Source.Journey(ctx, ofA, storesrc.DatasetID(tableRef("t00003")), journey.Both, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(j.Hops, func(h journey.Hop) bool { return h.Name == moved.Name }); got == handed {
			t.Errorf("handed over %v: drawn beside its table: %v", handed, got)
		}
	}
}

// A job not read yet links to other tools by what is known of it alone.
func TestLinksOfAJobNotReadYet(t *testing.T) {
	links, err := config.CompileLinks([]config.Link{
		{Label: "Job", Integration: "SPARK", URL: "https://tool.internal/job/{{job.name}}/{{team}}"},
		{Label: "Run", Integration: "SPARK", URL: "https://tool.internal/run/{{run.id}}"},
		{Label: "Engine", Integration: "SPARK", URL: "https://tool.internal/engine/{{run.engineID}}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const job = "https://tool.internal/job/build/team-a"
	for _, tc := range []struct {
		name   string
		on     bool
		rows   bool
		expect []string
	}{
		{"read", false, false, []string{job, "https://tool.internal/run/" + storetest.RunID(4), "https://tool.internal/engine/engine%20of%20build"}},
		{"its runs not read", true, false, []string{job}},
		{"its row not read either", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := &heavy{Store: shared(t), rows: tc.rows, jobs: func(r store.HopRef) bool { return r.Kind == store.JobHop }}
				st.on.Store(tc.on)
				s := keep(t, st, time.Hour).Linking(links)
				time.Sleep(2 * time.Minute)
				for _, c := range []struct {
					v    view.Viewer
					want []string
				}{{ofA, tc.expect}, {ofB, nil}} {
					j, err := s.Journey(ctx, c.v, storesrc.DatasetID(tableRef("b.shared")), journey.Both, 2)
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					drawn := false
					for _, h := range j.Hops {
						if h.Name == "build" {
							drawn = true
							for _, l := range h.Detail.Links {
								got = append(got, l.URL)
							}
						}
					}
					if drawn != slices.Contains(c.v.Teams, "team-a") || !slices.Equal(got, c.want) {
						t.Errorf("drawn %v to %v, build links to %v, want %v", drawn, c.v.Teams, got, c.want)
					}
				}
			})
		})
	}
}
