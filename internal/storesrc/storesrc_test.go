// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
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
	return storesrc.New(st, time.Hour, func() time.Time { return storetest.At(5, 0, 0, 0) })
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

// Nothing recorded is judged: every hop is unknown with the same figure,
// none at risk, every edge idle. Checked here in code as well as by the
// golden files, so a regenerated file cannot hide a state.
func unjudged(t *testing.T, hops []journey.Hop, edges []journey.Edge) {
	t.Helper()
	for _, h := range hops {
		if h.State != journey.StateUnknown || h.AtRisk != nil || h.Figure == nil || h.Figure.Text != "not assessed" {
			t.Errorf("hop %s: state %q, at risk %v, figure %+v", h.ID, h.State, h.AtRisk, h.Figure)
		}
		if h.Detail == nil || h.Detail.Status != "unknown" || !strings.Contains(h.Detail.Reason, "does not compute health") {
			t.Errorf("hop %s: detail %+v", h.ID, h.Detail)
		}
	}
	for _, e := range edges {
		if e.Flow != journey.FlowIdle {
			t.Errorf("edge %s: flow %q", e.ID, e.Flow)
		}
	}
}

func TestTheDashboardsJourney(t *testing.T) {
	s := recorded(t)
	j, err := s.Journey(ctx, storesrc.JobID(storetest.Dash), journey.Upstream, 5)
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
	unjudged(t, j.Hops, j.Edges)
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
	sum, err := s.Summaries(ctx)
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
		if j.State != journey.StateUnknown || j.Figure == nil || j.Figure.Text != "not assessed" {
			t.Errorf("summary %s: state %q, figure %+v", j.ID, j.State, j.Figure)
		}
	}
	golden(t, "summaries.json", sum)
	h, err := s.History(ctx, storesrc.JobID(storetest.Spark))
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.ValidateHistory(h); err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 3 || h.Runs[1].State != journey.StateFailed || h.Runs[1].Reason != "Table not found: ingest.orders_v2" {
		t.Fatalf("history %+v", h.Runs)
	}
	unjudged(t, []journey.Hop{h.Hop}, nil)
	golden(t, "history-daily.json", h)
	if _, err := s.History(ctx, "j-nothing"); !errors.Is(err, journey.ErrNotFound) {
		t.Fatalf("an unknown hop: %v", err)
	}
}

type down struct{ store.Store }

func (down) Graph(context.Context) (store.Graph, error) { return store.Graph{}, store.ErrUnavailable }

func TestAStoreThatCannotBeReached(t *testing.T) {
	s := storesrc.New(down{memory.New()}, time.Hour, time.Now)
	if _, err := s.Journey(ctx, "j-x", journey.Upstream, 3); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("journey: %v", err)
	}
	if _, err := s.Summaries(ctx); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("summaries: %v", err)
	}
	if _, err := s.History(ctx, "j-x"); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("history: %v", err)
	}
}

// runsDown answers the graph but not the runs: every read of runs fails,
// or with long set, only the long reads a hop's history makes.
type runsDown struct {
	store.Store
	long bool
}

func (r runsDown) Runs(ctx context.Context, job lineage.Ref, n int) ([]store.Run, error) {
	if !r.long || n > 100 {
		return nil, store.ErrUnavailable
	}
	return r.Store.Runs(ctx, job, n)
}

func TestAStoreThatLosesTheRunsIsUnavailable(t *testing.T) {
	st := memory.New()
	for _, r := range storetest.Sales() {
		if _, err := st.Record(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	s := storesrc.New(runsDown{Store: st}, time.Hour, time.Now)
	if _, err := s.Journey(ctx, storesrc.JobID(storetest.Dash), journey.Upstream, 3); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("journey: %v", err)
	}
	if _, err := s.Summaries(ctx); !errors.Is(err, journey.ErrUnavailable) {
		t.Fatalf("summaries: %v", err)
	}
	long := storesrc.New(runsDown{Store: st, long: true}, time.Hour, time.Now)
	if _, err := long.Journey(ctx, storesrc.JobID(storetest.Dash), journey.Upstream, 3); err != nil {
		t.Fatalf("journey with short reads answered: %v", err)
	}
	for _, id := range []string{storesrc.JobID(storetest.Spark), storesrc.DatasetID(storetest.Gold)} {
		if _, err := long.History(ctx, id); !errors.Is(err, journey.ErrUnavailable) {
			t.Fatalf("history of %s: %v", id, err)
		}
	}
}

func TestSubscribeTicksOnChangesAndOnTheRefresh(t *testing.T) {
	st := memory.New()
	s := storesrc.New(st, time.Hour, time.Now)
	ch, stop := s.Subscribe()
	defer stop()
	if _, err := st.Record(ctx, storetest.Sales()[0]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no tick after a recorded event")
	}
	quick := storesrc.New(memory.New(), 50*time.Millisecond, time.Now)
	qch, qstop := quick.Subscribe()
	defer qstop()
	select {
	case <-qch:
	case <-time.After(5 * time.Second):
		t.Fatal("no tick on the refresh")
	}
}
