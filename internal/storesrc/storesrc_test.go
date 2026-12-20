// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

var update = flag.Bool("update", false, "rewrite the golden files")

var ctx = context.Background()

func recorded(t *testing.T) *storesrc.Source {
	t.Helper()
	st := memory.New()
	for _, r := range storetest.Sales() {
		if _, err := st.Record(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	return storesrc.New(st, health.Defaults(), time.Hour, func() time.Time { return storetest.At(5, 0, 0, 0) })
}

func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/storesrc -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the golden file; if the change is intended, run go test ./internal/storesrc -update and review the diff", name)
	}
}

// judged checks every hop's state and figure by name, in code as well as by
// the golden files, so a regenerated file cannot hide a state.
func judged(t *testing.T, hops []journey.Hop, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for _, h := range hops {
		word := string(h.State)
		if h.Figure != nil {
			word = strings.TrimSpace(word + " " + h.Figure.Text)
		}
		got[h.KindLabel+" "+h.Name] = word
		if h.State != journey.StateOK && h.Detail.Reason == "" {
			t.Errorf("%s is %s without a reason", h.Name, h.State)
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("states:\n got %v\nwant %v", got, want)
	}
}

func TestTheDashboardsJourney(t *testing.T) {
	s := recorded(t)
	j, err := s.Journey(ctx, view.Everything(), storesrc.JobID(storetest.Dash), journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.Validate(j); err != nil {
		t.Fatal(err)
	}
	// Dashboard, gold.revenue, the daily job, the ingest table, the stream
	// job, the topic: the topic is five steps up.
	if len(j.Hops) != 6 || len(j.Edges) != 5 {
		t.Fatalf("%d hops, %d edges", len(j.Hops), len(j.Edges))
	}
	// Three nights are too few for a cadence, and no metrics are read.
	judged(t, j.Hops, map[string]string{
		"DASHBOARD revenue": "ok viewed", "ICEBERG TABLE gold.revenue": "unknown",
		"SPARK gold-revenue-daily": "unknown", "ICEBERG TABLE ingest.orders": "unknown no write",
		"FLINK ingest-orders": "unknown", "KAFKA TOPIC ingest.orders": "unknown no metrics",
	})
	byID := map[string]journey.Hop{}
	for _, h := range j.Hops {
		byID[h.ID] = h
	}
	dash, daily, gold := byID[storesrc.JobID(storetest.Dash)], byID[storesrc.JobID(storetest.Spark)], byID[storesrc.DatasetID(storetest.Gold)]
	if dash.Role != journey.RoleDashboard || daily.Role != journey.RoleJob || daily.Kind != journey.KindBatch || daily.KindLabel != "SPARK" {
		t.Fatalf("dashboard %+v, daily %+v", dash, daily)
	}
	if gold.Team != "team-sales" || gold.Kind != journey.KindTable || gold.KindLabel != "ICEBERG TABLE" {
		t.Fatalf("gold %+v", gold)
	}
	// The newest run is R4, completed; the failure of R3 is in the bars.
	ev := daily.Evidence
	if len(ev) != 1 || ev[0].Source != "openlineage" || !ev[0].ObservedAt.Equal(storetest.At(4, 2, 11, 0)) ||
		ev[0].Summary != "run "+storetest.RunID(4)+" completed" {
		t.Fatalf("daily evidence %+v", ev)
	}
	bars := daily.Detail.Runs
	if len(bars) != 3 || bars[0].State != journey.StateOK || bars[1].State != journey.StateFailed || bars[2].State != journey.StateOK ||
		bars[0].DurationSeconds != 720 {
		t.Fatalf("daily runs %+v", bars)
	}
	if ev := gold.Evidence; len(ev) != 1 || ev[0].Summary != "written by gold-revenue-daily" || !ev[0].ObservedAt.Equal(storetest.At(4, 2, 11, 0)) {
		t.Fatalf("gold evidence %+v", ev)
	}
	golden(t, "journey-dashboard.json", j)
}

func TestSummariesAndHistory(t *testing.T) {
	s := recorded(t)
	sum, err := s.Summaries(ctx, view.Everything())
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.ValidateSummaries(sum); err != nil {
		t.Fatal(err)
	}
	// The dashboard, and gold.revenue is read, so it is no end table; the
	// dashboard is the only end. The ingest table and topic are read too.
	if len(sum.Journeys) != 1 || sum.Journeys[0].ID != storesrc.JobID(storetest.Dash) {
		t.Fatalf("summaries %+v", sum.Journeys)
	}
	for _, j := range sum.Journeys {
		if j.State != journey.StateOK || j.Figure == nil || j.Figure.Text != "viewed" {
			t.Errorf("summary %s: state %q, figure %+v", j.ID, j.State, j.Figure)
		}
	}
	golden(t, "summaries.json", sum)
	h, err := s.History(ctx, view.Everything(), storesrc.JobID(storetest.Spark))
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.ValidateHistory(h); err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 3 || h.Runs[1].State != journey.StateFailed || h.Runs[1].Reason != "Table not found: ingest.orders_v2" {
		t.Fatalf("history %+v", h.Runs)
	}
	judged(t, []journey.Hop{h.Hop}, map[string]string{"SPARK gold-revenue-daily": "unknown"})
	golden(t, "history-daily.json", h)
	if _, err := s.History(ctx, view.Everything(), "j-nothing"); !errors.Is(err, journey.ErrNotFound) {
		t.Fatalf("an unknown hop: %v", err)
	}
}

type down struct{ store.Store }

func (down) Graph(context.Context) (store.Graph, error) { return store.Graph{}, store.ErrUnavailable }

func TestAStoreThatCannotBeReached(t *testing.T) {
	s := storesrc.New(down{memory.New()}, health.Defaults(), time.Hour, time.Now)
	if _, err := s.Journey(ctx, view.Everything(), "j-x", journey.Upstream, 3); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("journey: %v", err)
	}
	if _, err := s.Summaries(ctx, view.Everything()); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("summaries: %v", err)
	}
	if _, err := s.History(ctx, view.Everything(), "j-x"); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("history: %v", err)
	}
}

// runsDown answers the graph but not the runs: every read of runs fails,
// or with long set, only the long reads a hop's history makes.
type runsDown struct {
	store.Store
	long bool
}

func (r runsDown) JobRuns(ctx context.Context, job lineage.Ref, n int) ([]store.JobRun, error) {
	if !r.long || n > 100 {
		return nil, store.ErrUnavailable
	}
	return r.Store.JobRuns(ctx, job, n)
}

func (r runsDown) AllJobRuns(ctx context.Context, n int) (map[lineage.Ref][]store.JobRun, error) {
	if !r.long || n > 100 {
		return nil, store.ErrUnavailable
	}
	return r.Store.AllJobRuns(ctx, n)
}

func TestAStoreThatLosesTheRunsIsUnavailable(t *testing.T) {
	st := memory.New()
	for _, r := range storetest.Sales() {
		if _, err := st.Record(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	s := storesrc.New(runsDown{Store: st}, health.Defaults(), time.Hour, time.Now)
	if _, err := s.Journey(ctx, view.Everything(), storesrc.JobID(storetest.Dash), journey.Upstream, 3); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("journey: %v", err)
	}
	if _, err := s.Summaries(ctx, view.Everything()); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("summaries: %v", err)
	}
	long := storesrc.New(runsDown{Store: st, long: true}, health.Defaults(), time.Hour, time.Now)
	if _, err := long.Journey(ctx, view.Everything(), storesrc.JobID(storetest.Dash), journey.Upstream, 3); err != nil {
		t.Fatalf("journey with short reads answered: %v", err)
	}
	for _, id := range []string{storesrc.JobID(storetest.Spark), storesrc.DatasetID(storetest.Gold)} {
		if _, err := long.History(ctx, view.Everything(), id); !errors.Is(err, journey.ErrUnavailable) {
			t.Fatalf("history of %s: %v", id, err)
		}
	}
}

func TestSubscribeTellsEventsFromRefreshes(t *testing.T) {
	st := memory.New()
	s := storesrc.New(st, health.Defaults(), time.Hour, time.Now)
	refreshes, events, stop := s.Subscribe()
	defer stop()
	if _, err := st.Record(ctx, storetest.Sales()[0]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-refreshes:
		t.Fatal("a recorded event was told as a refresh")
	case <-time.After(5 * time.Second):
		t.Fatal("not told of a recorded event")
	}
	// An event nobody has taken yet must not hide the refresh.
	st = memory.New()
	quick := storesrc.New(st, health.Defaults(), 50*time.Millisecond, time.Now)
	refreshes, events, qstop := quick.Subscribe()
	defer qstop()
	if _, err := st.Record(ctx, storetest.Sales()[0]); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-refreshes:
		case <-time.After(5 * time.Second):
			t.Fatal("not told of the refresh")
		}
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("the recorded event was lost to the refreshes")
	}
}

// A nightly job fails, its table falls due, the dashboard is at risk, and a
// run by hand brings everything back.
func TestAnIncident(t *testing.T) {
	st := memory.New()
	n := 0
	send := func(job lineage.Ref, kind store.JobKind, id string, typ lineage.Type, at time.Time, change func(*store.Record)) {
		t.Helper()
		n++
		r := store.Record{Key: fmt.Sprint(n), ReceivedAt: at, Time: at, Team: "team-sales",
			Job: &store.JobClaim{Ref: job, Kind: kind}, Run: &store.RunUpdate{ID: id, Type: typ}}
		gold := store.Dataset{Ref: storetest.Gold, Team: "team-sales"}
		access := store.Writes
		if kind == store.Dashboard {
			access = store.Reads
		}
		r.Datasets, r.Edges = []store.Dataset{gold}, []store.EdgeClaim{{Dataset: gold.Ref, Access: access}}
		if change != nil {
			change(&r)
		}
		if ok, err := st.Record(ctx, r); err != nil || !ok {
			t.Fatalf("event %d: %v %v", n, ok, err)
		}
	}
	night := func(day int, typ lineage.Type) {
		at, id := storetest.At(day, 2, 0, 0), storetest.RunID(day)
		send(storetest.Spark, store.Batch, id, lineage.Start, at, func(r *store.Record) { r.Run.NominalStart = &at })
		send(storetest.Spark, store.Batch, id, typ, at.Add(10*time.Minute), func(r *store.Record) {
			if typ == lineage.Fail {
				r.Run.Error = "executor lost"
				return
			}
			rows := int64(100)
			r.Run.Rows = &rows
		})
	}
	var now time.Time
	s := storesrc.New(st, health.Defaults(), 15*time.Second, func() time.Time { return now })
	see := func(at time.Time, want map[string]string, risk string, flow journey.Flow) {
		t.Helper()
		now = at
		j, err := s.Journey(ctx, view.Everything(), storesrc.JobID(storetest.Dash), journey.Upstream, 3)
		if err != nil {
			t.Fatal(err)
		}
		if err := journey.Validate(j); err != nil {
			t.Fatal(err)
		}
		judged(t, j.Hops, want)
		for _, h := range j.Hops {
			cause := ""
			if h.AtRisk != nil {
				cause = h.AtRisk.Cause
			}
			if h.ID == storesrc.JobID(storetest.Spark) && cause != "" || h.ID != storesrc.JobID(storetest.Spark) && cause != risk {
				t.Errorf("at %v, %s is at risk from %q", at, h.Name, cause)
			}
		}
		for _, e := range j.Edges {
			if e.From == storesrc.JobID(storetest.Spark) && e.Flow != flow {
				t.Errorf("at %v, the job's write is %s, want %s", at, e.Flow, flow)
			}
		}
	}
	states := func(daily, gold string) map[string]string {
		return map[string]string{"BATCH gold-revenue-daily": daily, "ICEBERG TABLE gold.revenue": gold, "DASHBOARD revenue": "ok viewed"}
	}
	for day := 1; day <= 7; day++ {
		night(day, lineage.Complete)
	}
	send(storetest.Dash, store.Dashboard, storetest.RunID(90), lineage.Complete, storetest.At(8, 1, 0, 0), nil)
	daily := storesrc.JobID(storetest.Spark)
	see(storetest.At(8, 1, 0, 0), states("ok ended", "ok written"), "", journey.FlowIdle)
	night(8, lineage.Fail)
	see(storetest.At(8, 2, 10, 5), states("failed 02:10", "ok written"), daily, journey.FlowMissing)
	see(storetest.At(8, 2, 20, 1), states("failed 02:10", "late due 02:10"), daily, journey.FlowMissing)
	// On the home view the dashboard at risk comes before a table nothing
	// is known about, whose name sorts first.
	lone := store.Dataset{Ref: lineage.Ref{Namespace: "iceberg://lakehouse", Name: "lake.lone"}, Team: "team-sales"}
	if _, err := st.Record(ctx, store.Record{Key: "lone", ReceivedAt: now, Time: now, Team: "team-sales", Datasets: []store.Dataset{lone}}); err != nil {
		t.Fatal(err)
	}
	sum, err := s.Summaries(ctx, view.Everything())
	if err != nil || len(sum.Journeys) != 2 || sum.Journeys[0].Name != "revenue" || sum.Journeys[0].AtRisk == nil ||
		sum.Journeys[0].AtRisk.Cause != daily || sum.Journeys[1].AtRisk != nil {
		t.Fatalf("summaries: %v %+v", err, sum.Journeys)
	}
	by := storetest.RunID(80)
	send(storetest.Spark, store.Batch, by, lineage.Start, storetest.At(8, 3, 0, 0), nil)
	send(storetest.Spark, store.Batch, by, lineage.Complete, storetest.At(8, 3, 10, 0), nil)
	see(storetest.At(8, 3, 10, 5), states("ok ended", "ok written"), "", journey.FlowFlowing)
	see(storetest.At(8, 3, 11, 0), states("ok ended", "ok written"), "", journey.FlowIdle)

	// Two weeks without a run or a view: the edges fade, and the job stays late.
	now = storetest.At(22, 4, 0, 0)
	j, err := s.Journey(ctx, view.Everything(), daily, journey.Both, 3)
	if err != nil || len(j.Edges) != 0 {
		t.Fatalf("two weeks on: %v, edges %+v", err, j.Edges)
	}
	judged(t, j.Hops, map[string]string{"BATCH gold-revenue-daily": "late due 9 Nov"})
}
