// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

var update = flag.Bool("update", false, "rewrite the golden files")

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

func TestEveryJourneyIsValid(t *testing.T) {
	for step := range steps {
		d := newDemo(t, Options{Step: step})
		g, _ := d.graph()
		for _, h := range g.Hops {
			for _, dir := range []journey.Direction{journey.Upstream, journey.Downstream, journey.Both} {
				for depth := 1; depth <= 5; depth++ {
					j, err := d.Journey(h.ID, dir, depth)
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
	j, err := newDemo(t, Options{Step: 1}).Journey("daily-revenue-dashboard", journey.Upstream, 5)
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
		j, _ := newDemo(t, Options{Step: step}).Journey("daily-revenue-dashboard", journey.Upstream, 5)
		for _, h := range j.Hops {
			if h.AtRisk != nil || (h.State != "" && h.State != journey.StateOK) {
				t.Fatalf("step %d: %s is %q, at risk %v", step, h.ID, h.State, h.AtRisk)
			}
		}
	}
}

func TestLargeJourneySize(t *testing.T) {
	d := newDemo(t, Options{})
	j, err := d.Journey("lg-dash-0", journey.Upstream, 10)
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

func TestAdvanceAfterEveryNRefreshes(t *testing.T) {
	d := newDemo(t, Options{Advance: true, AdvanceEvery: 2, Refresh: time.Minute})
	ticks, stop := d.Subscribe()
	defer stop()
	first := d.Summaries().ObservedAt
	d.refresh()
	<-ticks
	if d.step() != 0 {
		t.Fatalf("advanced after one refresh of two")
	}
	if got := d.Summaries().ObservedAt.Sub(first); got != time.Minute {
		t.Fatalf("observation time moved by %v, want one refresh", got)
	}
	d.refresh()
	<-ticks
	if d.step() != 1 {
		t.Fatalf("step %d after two refreshes, want 1", d.step())
	}
	if !d.Summaries().ObservedAt.Equal(steps[1]) {
		t.Fatalf("step 1 observed at %v, want %v", d.Summaries().ObservedAt, steps[1])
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

func TestSummariesWorstFirst(t *testing.T) {
	s := newDemo(t, Options{Step: 1}).Summaries()
	if len(s.Journeys) < 5 {
		t.Fatalf("only %d summaries", len(s.Journeys))
	}
	for i := 1; i < len(s.Journeys); i++ {
		if journey.Severity(s.Journeys[i-1].State) > journey.Severity(s.Journeys[i].State) {
			t.Fatalf("%s (%s) sorted after %s (%s)", s.Journeys[i].ID, s.Journeys[i].State, s.Journeys[i-1].ID, s.Journeys[i-1].State)
		}
	}
	for _, j := range s.Journeys {
		if j.Role == journey.RoleCollapsed || j.Role == journey.RoleJob {
			t.Fatalf("summary %s has role %s", j.ID, j.Role)
		}
	}
}

func TestHistory(t *testing.T) {
	d := newDemo(t, Options{Step: 1})
	h, err := d.History("daily-revenue")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 90 || h.Runs[0].State != journey.StateFailed {
		t.Fatalf("%d runs, newest %q; want 90, newest failed", len(h.Runs), h.Runs[0].State)
	}
	if _, err := d.History("nowhere"); !errors.Is(err, journey.ErrNotFound) {
		t.Fatalf("unknown hop: %v", err)
	}
	if t2, _ := d.History("gold-revenue"); len(t2.Runs) != 0 {
		t.Fatalf("a table has %d runs", len(t2.Runs))
	}
}

func TestGolden(t *testing.T) {
	d := newDemo(t, Options{Step: 1})
	j, err := d.Journey("daily-revenue-dashboard", journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.History("daily-revenue")
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{"journey.json": j, "summaries.json": d.Summaries(), "history.json": h} {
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
