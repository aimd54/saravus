// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var ctx = context.Background()

// summaries reads the home view, failing the test on an error.
func summaries(t *testing.T, d *Demo) journey.Summaries {
	t.Helper()
	s, err := d.Summaries(ctx, view.Everything())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newDemo(t *testing.T, o Options) *Demo {
	t.Helper()
	if o.Refresh == 0 {
		o.Refresh = time.Hour
	}
	if o.AdvanceEvery == 0 {
		o.AdvanceEvery = 1
	}
	d, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func find(j journey.Journey, id string) journey.Hop {
	for _, h := range j.Hops {
		if h.ID == id {
			return h
		}
	}
	return journey.Hop{}
}

// roots are the hops whose journeys a test walks: all of them, but only a few
// of the 560 that differ in little more than their names.
func roots(g journey.Graph) []journey.Hop {
	return slices.DeleteFunc(slices.Clone(g.Hops), func(h journey.Hop) bool {
		return h.Role == journey.RoleCollapsed ||
			isReader(h.ID) && !slices.Contains([]string{readerJob(0), readerJob(failingReader), readerTable(3), readerTable(4), "wr-dash-00"}, h.ID)
	})
}

func TestEveryJourneyIsValid(t *testing.T) {
	for step := range steps {
		d := newDemo(t, Options{Step: step})
		g, now := d.graph()
		for _, h := range roots(g) {
			for _, dir := range []journey.Direction{journey.Upstream, journey.Downstream, journey.Both} {
				for depth := 1; depth <= 5; depth++ {
					j, err := g.Walk(h.ID, dir, depth, now)
					if err != nil {
						t.Fatalf("step %d, %s %s %d: %v", step, h.ID, dir, depth, err)
					}
					if err := journey.Validate(j); err != nil {
						t.Fatalf("step %d, %s %s %d: %v", step, h.ID, dir, depth, err)
					}
				}
			}
		}
	}
}

func TestIncidentAtStepOne(t *testing.T) {
	j, err := newDemo(t, Options{Step: 1}).Journey(ctx, view.Everything(), "daily-revenue-dashboard", journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	if s := find(j, "daily-revenue").State; s != journey.StateFailed {
		t.Fatalf("daily-revenue is %q, want failed", s)
	}
	if s := find(j, "gold-revenue").State; s != journey.StateLate {
		t.Fatalf("gold-revenue is %q, want late", s)
	}
	if r := find(j, "daily-revenue-dashboard").AtRisk; r == nil || r.Cause != "daily-revenue" {
		t.Fatalf("the dashboard should be at risk from daily-revenue, got %+v", r)
	}
	missing := 0
	for _, e := range j.Edges {
		if e.Flow == journey.FlowMissing {
			missing++
			if e.ID != "daily-revenue>gold-revenue" {
				t.Fatalf("unexpected missing write %s", e.ID)
			}
		}
	}
	if missing != 1 {
		t.Fatalf("%d missing writes, want 1", missing)
	}
	if got := len(j.Hops); got != 9 {
		t.Fatalf("%d hops at depth 5, want 9", got)
	}
}

func TestIncidentOutsideStepOneIsHealthy(t *testing.T) {
	for _, step := range []int{0, 2} {
		j, err := newDemo(t, Options{Step: step}).Journey(ctx, view.Everything(), "daily-revenue-dashboard", journey.Upstream, 5)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if got := len(j.Hops); got != 9 {
			t.Fatalf("step %d: %d hops at depth 5, want 9", step, got)
		}
		for _, h := range j.Hops {
			if h.AtRisk != nil || (h.State != "" && h.State != journey.StateOK) {
				t.Fatalf("step %d: %s is %q, at risk %v", step, h.ID, h.State, h.AtRisk)
			}
		}
	}
}

func TestLargeJourneySize(t *testing.T) {
	d := newDemo(t, Options{})
	j, err := d.Journey(ctx, view.Everything(), "lg-dash-0", journey.Upstream, 10)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := d.graph()
	n := 0
	for _, h := range g.Hops {
		if strings.HasPrefix(h.ID, "lg-") || h.ID == "team-payments" {
			n++
		}
	}
	if n < 30 || n > 50 {
		t.Fatalf("the large scenario has %d hops, want 30 to 50", n)
	}
	if len(j.Hops) < 15 {
		t.Fatalf("lg-dash-0's journey has only %d hops", len(j.Hops))
	}
}

// A table with 300 readers, of which one fails at step 1 and is on its own in
// doing so.
func TestReadersOfOneTable(t *testing.T) {
	for step := range steps {
		j, err := newDemo(t, Options{Step: step}).Journey(ctx, view.Everything(), "wr-orders", journey.Both, 4)
		if err != nil {
			t.Fatal(err)
		}
		if err := journey.Validate(j); err != nil {
			t.Fatal(err)
		}
		readers, failed := 0, []string{}
		for _, e := range j.Edges {
			if e.From == "wr-orders" {
				readers++
			}
		}
		for _, h := range j.Hops {
			if h.State == journey.StateFailed {
				failed = append(failed, h.Name)
			}
		}
		want := []string{}
		if step == 1 {
			want = append(want, "pricing_app-daily")
		}
		if readers != 300 || len(j.Hops) != 565 || !slices.Equal(failed, want) {
			t.Fatalf("step %d: %d readers, %d hops, failed %v; want 300, 565, %v", step, readers, len(j.Hops), failed, want)
		}
	}
}

func TestSummariesLeaveTheReadersOut(t *testing.T) {
	board := false
	for _, j := range summaries(t, newDemo(t, Options{Step: 1})).Journeys {
		if isReader(j.ID) {
			t.Fatalf("%s is in the list", j.ID)
		}
		board = board || j.ID == "wr-board"
	}
	if !board {
		t.Fatal("gold.board_pack, which the readers' tables feed, is not in the list")
	}
}

// The release takes four hops out and puts eight in, in the middle of the
// journey; its rollback leaves the journey as it was.
func TestReleaseChangesTheHops(t *testing.T) {
	walk := func(step int) ([]string, []string) {
		j, err := newDemo(t, Options{Step: step}).Journey(ctx, view.Everything(), "rl-dash", journey.Upstream, 10)
		if err != nil {
			t.Fatal(err)
		}
		var hops, edges []string
		for _, h := range j.Hops {
			if h.Beyond != nil {
				t.Fatalf("step %d: %s has more beyond depth 10: %+v", step, h.ID, *h.Beyond)
			}
			hops = append(hops, h.ID)
		}
		for _, e := range j.Edges {
			edges = append(edges, e.ID)
		}
		return hops, edges
	}
	without := func(a, b []string) []string {
		out := slices.DeleteFunc(slices.Clone(a), func(id string) bool { return slices.Contains(b, id) })
		slices.Sort(out)
		return out
	}
	before, edgesBefore := walk(0)
	during, _ := walk(1)
	after, edgesAfter := walk(2)
	if len(before) != 46 || len(during) != 50 {
		t.Fatalf("%d hops before the release and %d during it, want 46 and 50", len(before), len(during))
	}
	if got, want := without(before, during), []string{"rl-legacy-codes", "rl-legacy-export", "rl-legacy-import", "rl-legacy-stock"}; !slices.Equal(got, want) {
		t.Fatalf("the release removes %v, want %v", got, want)
	}
	if got, want := without(during, before), []string{"rl-build-calais", "rl-daily-calais", "rl-raw-calais", "rl-raw-returns",
		"rl-stream-calais", "rl-stream-returns", "rl-topic-calais", "rl-topic-returns"}; !slices.Equal(got, want) {
		t.Fatalf("the release adds %v, want %v", got, want)
	}
	if !slices.Equal(before, after) || !slices.Equal(edgesBefore, edgesAfter) {
		t.Fatal("the rollback does not leave the journey as it was before the release")
	}
}

// told fails unless the subscription hears of a refresh within a second.
func told(t *testing.T, ticks <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ticks:
	case <-time.After(time.Second):
		t.Fatalf("%s: the subscriber was not told of the refresh", what)
	}
}

func TestStoppedSubscriptionIsForgotten(t *testing.T) {
	d := newDemo(t, Options{Refresh: time.Minute})
	ticks, stop := d.subscribe()
	_, other := d.subscribe()
	defer other()
	d.refresh()
	told(t, ticks, "before stopping")
	stop()
	d.mu.Lock()
	n := len(d.subs)
	d.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d subscribers after stopping one of two, want 1", n)
	}
	d.refresh()
	select {
	case <-ticks:
		t.Fatal("a stopped subscription was still told of a refresh")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestAdvanceAfterEveryNRefreshes(t *testing.T) {
	d := newDemo(t, Options{Advance: true, AdvanceEvery: 2, Refresh: time.Minute})
	ticks, stop := d.subscribe()
	defer stop()
	first := summaries(t, d).ObservedAt
	d.refresh()
	told(t, ticks, "first refresh")
	if d.step() != 0 {
		t.Fatalf("advanced after one refresh of two")
	}
	if got := summaries(t, d).ObservedAt.Sub(first); got != time.Minute {
		t.Fatalf("observation time moved by %v, want one refresh", got)
	}
	d.refresh()
	told(t, ticks, "second refresh")
	if d.step() != 1 {
		t.Fatalf("step %d after two refreshes, want 1", d.step())
	}
	if !summaries(t, d).ObservedAt.Equal(steps[1]) {
		t.Fatalf("step 1 observed at %v, want %v", summaries(t, d).ObservedAt, steps[1])
	}
}

func TestHoldStaysOnItsStep(t *testing.T) {
	d := newDemo(t, Options{Step: 1, AdvanceEvery: 1})
	d.refresh()
	if d.step() != 1 {
		t.Fatalf("a demo without Advance moved to step %d", d.step())
	}
}

func TestOptionsRefused(t *testing.T) {
	for _, o := range []Options{
		{Step: 3, Refresh: time.Second, AdvanceEvery: 1},
		{Step: -1, Refresh: time.Second, AdvanceEvery: 1},
		{Refresh: 0, AdvanceEvery: 1},
		{Refresh: time.Second, AdvanceEvery: 0},
	} {
		if _, err := New(o); err == nil {
			t.Fatalf("options %+v accepted", o)
		}
	}
}

// class ranks a summary the way the home view reads: failed, late, at risk,
// unknown, ok.
func class(s journey.Summary) int {
	switch {
	case s.State == journey.StateFailed:
		return 0
	case s.State == journey.StateLate:
		return 1
	case s.AtRisk != nil:
		return 2
	case s.State == journey.StateUnknown:
		return 3
	}
	return 4
}

func TestSummariesWorstFirst(t *testing.T) {
	s := summaries(t, newDemo(t, Options{Step: 1}))
	if len(s.Journeys) < 5 {
		t.Fatalf("only %d summaries", len(s.Journeys))
	}
	for i := 1; i < len(s.Journeys); i++ {
		a, b := s.Journeys[i-1], s.Journeys[i]
		if class(a) > class(b) {
			t.Fatalf("%s (class %d) sorted after %s (class %d)", b.ID, class(b), a.ID, class(a))
		}
	}
	first := -1 // the first summary that is neither failed nor late
	for i, j := range s.Journeys {
		if class(j) > 1 {
			first = i
			break
		}
	}
	if first < 1 || class(s.Journeys[0]) != 0 {
		t.Fatalf("the failed and late summaries should come first, the first other is at %d", first)
	}
	if j := s.Journeys[first]; j.AtRisk == nil {
		t.Fatalf("%s comes right after the failed and late ones but is not at risk", j.ID)
	}
	atRisk := -1
	for i, j := range s.Journeys {
		if j.ID == "daily-revenue-dashboard" {
			atRisk = i
		}
	}
	if atRisk < first || class(s.Journeys[atRisk]) != 2 {
		t.Fatalf("daily-revenue-dashboard is at %d, want among the at-risk ones from %d", atRisk, first)
	}
	if r := s.Journeys[atRisk].AtRisk; r == nil || r.Cause != "daily-revenue" || s.Journeys[atRisk].State != journey.StateOK {
		t.Fatalf("the dashboard is %q and should be ok and at risk from daily-revenue, got %+v", s.Journeys[atRisk].State, r)
	}
	for _, j := range s.Journeys {
		if j.Role == journey.RoleCollapsed || j.Role == journey.RoleJob {
			t.Fatalf("summary %s has role %s", j.ID, j.Role)
		}
	}
}

func TestSummariesAndHistoriesAreValid(t *testing.T) {
	for step := range steps {
		d := newDemo(t, Options{Step: step})
		if err := journey.ValidateSummaries(summaries(t, d)); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		g, _ := d.graph()
		for _, h := range g.Hops {
			hist, err := d.History(ctx, view.Everything(), h.ID)
			if h.Role == journey.RoleCollapsed {
				if !errors.Is(err, journey.ErrNotFound) {
					t.Fatalf("step %d, the history of hidden %s: %v", step, h.ID, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("step %d, %s: %v", step, h.ID, err)
			}
			if err := journey.ValidateHistory(hist); err != nil {
				t.Fatalf("step %d, %s: %v", step, h.ID, err)
			}
		}
	}
}

func TestHistory(t *testing.T) {
	d := newDemo(t, Options{Step: 1})
	h, err := d.History(ctx, view.Everything(), "daily-revenue")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 90 || h.Runs[0].State != journey.StateFailed {
		t.Fatalf("%d runs, newest %q; want 90, newest failed", len(h.Runs), h.Runs[0].State)
	}
	if _, err := d.History(ctx, view.Everything(), "nowhere"); !errors.Is(err, journey.ErrNotFound) {
		t.Fatalf("unknown hop: %v", err)
	}
	table, err := d.History(ctx, view.Everything(), "gold-revenue")
	if err != nil {
		t.Fatal(err)
	}
	if table.Hop.ID != "gold-revenue" || len(table.Runs) != 0 {
		t.Fatalf("history of %q has %d runs, want gold-revenue with none", table.Hop.ID, len(table.Runs))
	}
}

// Every count a walk reports is one more depth away: at the next depth, the
// hop that offered it has nothing left on that side.
func TestEveryCountIsReachedByTheNextDepth(t *testing.T) {
	d := newDemo(t, Options{Step: 1})
	g, now := d.graph()
	counts := 0
	for _, root := range roots(g) {
		for _, dir := range []journey.Direction{journey.Upstream, journey.Downstream, journey.Both} {
			for depth := 1; depth < 10; depth++ {
				j, err := g.Walk(root.ID, dir, depth, now)
				if err != nil {
					t.Fatal(err)
				}
				next, err := g.Walk(root.ID, dir, depth+1, now)
				if err != nil {
					t.Fatal(err)
				}
				after := map[string]*journey.Beyond{}
				for _, h := range next.Hops {
					after[h.ID] = h.Beyond
				}
				for _, h := range j.Hops {
					if h.Beyond == nil {
						continue
					}
					counts++
					a := after[h.ID]
					if a != nil && (h.Beyond.Upstream > 0 && a.Upstream > 0 || h.Beyond.Downstream > 0 && a.Downstream > 0) {
						t.Fatalf("%s %s depth %d: %s still counts %+v one depth further, was %+v", root.ID, dir, depth, h.ID, *a, *h.Beyond)
					}
				}
			}
		}
	}
	if counts == 0 {
		t.Fatal("no walk reported a count, so this checked nothing")
	}
}

func TestGolden(t *testing.T) {
	d := newDemo(t, Options{Step: 1})
	j, err := d.Journey(ctx, view.Everything(), "daily-revenue-dashboard", journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.History(ctx, view.Everything(), "daily-revenue")
	if err != nil {
		t.Fatal(err)
	}
	// A walk cut short by its depth carries beyond counts and an at-risk
	// cause outside it.
	cut, err := d.Journey(ctx, view.Everything(), "daily-revenue-dashboard", journey.Upstream, 1)
	if err != nil {
		t.Fatal(err)
	}
	// One walk in each of the other directions pins their wire values.
	down, err := d.Journey(ctx, view.Everything(), "gold-revenue", journey.Downstream, 1)
	if err != nil {
		t.Fatal(err)
	}
	both, err := d.Journey(ctx, view.Everything(), "gold-revenue", journey.Both, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Two boxes, one of a job no team owns, and the other one opened.
	across, err := d.Journey(ctx, view.Everything(), "delivery-performance", journey.Upstream, 7)
	if err != nil {
		t.Fatal(err)
	}
	behind, err := d.Journey(ctx, view.Everything(), "delivery-performance", journey.Upstream, 7, journey.Through{Side: journey.Upstream, Team: "team-finance"})
	if err != nil {
		t.Fatal(err)
	}
	// The two largest, whose layouts the interface's tests check.
	wide, err := d.Journey(ctx, view.Everything(), "lg-dash-1", journey.Upstream, 10)
	if err != nil {
		t.Fatal(err)
	}
	during, err := d.Journey(ctx, view.Everything(), "rl-dash", journey.Upstream, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{
		"journey.json": j, "journey-depth1.json": cut, "journey-downstream.json": down, "journey-both.json": both,
		"journey-crossing.json": across, "journey-through.json": behind,
		"journey-large.json": wide, "journey-release.json": during,
		"summaries.json": summaries(t, d), "history.json": h,
	} {
		got, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, '\n')
		path := filepath.Join("testdata", name)
		if *update {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (run go test ./internal/demo -update)", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s differs from the golden file; if the change is intended, run go test ./internal/demo -update and review the diff", name)
		}
	}
}

func TestNowIsWhenJourneysAreObserved(t *testing.T) {
	d := newDemo(t, Options{Step: 1, AdvanceEvery: 2, Refresh: time.Minute})
	for range 3 {
		if got := summaries(t, d).ObservedAt; !got.Equal(d.Now()) {
			t.Errorf("observed at %v, want %v", got, d.Now())
		}
		d.refresh()
	}
}
