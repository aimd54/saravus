// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

func recordedEvents(t *testing.T) []recorded.Event {
	t.Helper()
	evs, err := recorded.Events(os.DirFS("../fixtures/recorded"))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 {
		t.Fatal("the recording holds no event")
	}
	return evs
}

// sendRecorded posts each event as its engine's team and checks that
// intake answers with status.
func (r *rig) sendRecorded(t *testing.T, evs []recorded.Event, status string) {
	t.Helper()
	for _, e := range evs {
		code, _, body := r.post(t, r.token(t, recorded.Teams[e.Engine]), e.Body)
		if code != http.StatusOK || strings.TrimSpace(body) != `{"status":"`+status+`"}` {
			t.Fatalf("%s: %d %s, want 200 %s", e.File, code, body, status)
		}
	}
}

// edgeNames lists a graph's edges as "job access dataset", sorted.
func edgeNames(g store.Graph) []string {
	var out []string
	for _, e := range g.Edges {
		out = append(out, e.Job.Name+" "+string(e.Access)+" "+e.Dataset.String())
	}
	slices.Sort(out)
	return out
}

var (
	ingestJob = lineage.Ref{Namespace: "team-ingest", Name: "ingest-orders"}
	failedJob = lineage.Ref{Namespace: "team-ingest", Name: "ingest-orders-failing"}
	dagJob    = lineage.Ref{Namespace: "team-sales", Name: "daily_revenue"}
	taskJob   = lineage.Ref{Namespace: "team-sales", Name: "daily_revenue.compute_revenue"}
	createJob = lineage.Ref{Namespace: "team-sales", Name: "daily_revenue.create_table.gold_revenue"}
	appendJob = lineage.Ref{Namespace: "team-sales", Name: "daily_revenue.append_data.lake_gold_revenue"}
)

const (
	trinoPrefix = "team-sales/2" // Trino names a job by its query's ID, which starts with the year
	failedRun   = "01a27a71-fdd8-755d-8d36-dc964b8870ac"
)

// outcomes counts a job's runs by how they ended.
func outcomes(t *testing.T, s store.Store, job lineage.Ref) map[store.Outcome]int {
	t.Helper()
	rs, err := s.Runs(context.Background(), job, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[store.Outcome]int{}
	for _, r := range rs {
		out[r.Outcome]++
	}
	return out
}

// The recording, each event sent as its engine's team, leaves the jobs,
// edges and outcomes the harness's scenario produced.
func TestTheRecordingThroughIntake(t *testing.T) {
	c, err := config.Load("../fixtures/recorded/testdata/saravus.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(o *intake.Options) {
		if o.Owners, err = owner.Compile(c.Ownership); err != nil {
			t.Fatal(err)
		}
		if o.Aliases, err = alias.Compile(c.Datasets.Aliases); err != nil {
			t.Fatal(err)
		}
	})
	evs := recordedEvents(t)
	r.sendRecorded(t, evs, "stored")
	g := graph(t, r.st)

	teams := map[string]string{}
	var queries []lineage.Ref
	for _, j := range g.Jobs {
		teams[j.String()] = j.Team
		if strings.HasPrefix(j.String(), trinoPrefix) {
			queries = append(queries, j.Ref)
		}
	}
	if len(g.Jobs) != 8 || len(queries) != 2 {
		t.Fatalf("%d jobs, %d of them queries; want 8 and 2: %v", len(g.Jobs), len(queries), teams)
	}
	for job, team := range teams {
		if want, _, _ := strings.Cut(job, "/"); team != want {
			t.Errorf("%s belongs to %s", job, team)
		}
	}
	created, failed := queries[0].Name, queries[1].Name
	want := []string{
		appendJob.Name + " reads iceberg://lakehouse/lake.ingest.orders",
		appendJob.Name + " writes iceberg://lakehouse/lake.gold.revenue",
		createJob.Name + " writes iceberg://lakehouse/lake.gold.revenue",
		ingestJob.Name + " reads kafka://kafka:9092/orders",
		ingestJob.Name + " writes iceberg://lakehouse/lake.ingest.orders",
		failedJob.Name + " reads kafka://kafka:9092/orders",
		failedJob.Name + " writes iceberg://lakehouse/lake.ingest.orders",
		created + " reads iceberg://lakehouse/lake.gold.revenue",
		created + " writes iceberg://lakehouse/lake.gold.revenue_by_day",
		failed + " reads iceberg://lakehouse/lake.gold.revenue",
		failed + " writes iceberg://lakehouse/lake.gold.revenue_by_day",
	}
	slices.Sort(want)
	if got := edgeNames(g); !slices.Equal(got, want) {
		t.Errorf("edges:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	owners := map[string]string{}
	for _, d := range g.Datasets {
		owners[d.String()] = d.Team
	}
	if want := map[string]string{
		"kafka://kafka:9092/orders":                    "team-ingest",
		"iceberg://lakehouse/lake.ingest.orders":       "team-ingest",
		"iceberg://lakehouse/lake.gold.revenue":        "team-sales",
		"iceberg://lakehouse/lake.gold.revenue_by_day": "team-sales",
	}; !reflect.DeepEqual(owners, want) {
		t.Errorf("datasets %v, want %v", owners, want)
	}
	for job, want := range map[lineage.Ref]map[store.Outcome]int{
		ingestJob:  {store.Aborted: 1},
		failedJob:  {store.Failed: 1},
		dagJob:     {store.Completed: 9, store.Failed: 1}, // five DAG runs and five Spark applications
		taskJob:    {store.Completed: 4, store.Failed: 1},
		createJob:  {store.Completed: 5},
		appendJob:  {store.Completed: 4, store.Failed: 1}, // Spark follows the failed run's FAIL with a COMPLETE
		queries[0]: {store.Completed: 1},
		queries[1]: {store.Failed: 1},
	} {
		if got := outcomes(t, r.st, job); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: outcomes %v, want %v", job, got, want)
		}
	}

	appends, err := r.st.Runs(context.Background(), appendJob, 100)
	if err != nil || len(appends) != 5 || appends[0].ID != failedRun || appends[0].Outcome != store.Failed {
		t.Errorf("the newest append is not the failed run %s: %v %+v", failedRun, err, appends)
	}

	// Flink's ABORT and FAIL carry no job type.
	type described struct {
		Kind        store.JobKind
		Integration string
	}
	for _, j := range g.Jobs {
		want := described{store.Batch, "SPARK"}
		switch j.Ref {
		case ingestJob, failedJob:
			want = described{store.Stream, "FLINK"}
		case dagJob, taskJob:
			want = described{store.Batch, "AIRFLOW"}
		case queries[0], queries[1]:
			want = described{store.Batch, "TRINO"}
		}
		if got := (described{j.Kind, j.Integration}); got != want {
			t.Errorf("%s: %+v, want %+v", j.Ref, got, want)
		}
	}

	// Only Airflow's scheduled runs have a schedule: three runs of the DAG
	// and three of its task. Trino's nominal time is the query's own.
	scheduled := map[lineage.Ref]int{}
	for _, j := range g.Jobs {
		rs, err := r.st.Runs(context.Background(), j.Ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range rs {
			if run.NominalStart != nil {
				scheduled[j.Ref]++
			}
		}
	}
	if want := map[lineage.Ref]int{dagJob: 3, taskJob: 3}; !reflect.DeepEqual(scheduled, want) {
		t.Errorf("runs with a schedule: %v, want %v", scheduled, want)
	}

	// Each parent is a run of the job its event names.
	parents := map[string]int{}
	for _, e := range evs {
		ev, err := lineage.Parse(e.Body)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Kind != lineage.KindRun || ev.RunFacets.ParentRunFacet == nil {
			continue
		}
		rs, err := r.st.Runs(context.Background(), ev.Job.Ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(rs, func(run store.Run) bool { return run.ID == ev.RunID })
		if i < 0 {
			t.Fatalf("%s: run %s of %s is not recorded", e.File, ev.RunID, ev.Job.Ref)
		}
		above, err := r.st.Runs(context.Background(), rs[i].ParentJob, 100)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(above, func(run store.Run) bool { return run.ID == rs[i].Parent }) {
			t.Errorf("%s: %s has no run %s", e.File, rs[i].ParentJob, rs[i].Parent)
		}
		parents[e.Engine]++
	}
	if want := map[string]int{"spark": 44, "airflow": 10}; !reflect.DeepEqual(parents, want) {
		t.Errorf("events with a parent: %v, want %v", parents, want)
	}

	// Every run carries the ID its engine gives it, Spark's that of the
	// application, kept from its START.
	dagRuns := []string{"AIRFLOW/manual__2026-12-15T16:03:32.342514+00:00", "AIRFLOW/manual__2026-12-15T16:03:18.908864+00:00",
		"AIRFLOW/scheduled__2026-12-15T00:00:00+00:00", "AIRFLOW/scheduled__2026-12-14T00:00:00+00:00", "AIRFLOW/scheduled__2026-12-13T00:00:00+00:00"}
	applications := []string{"SPARK/local-1797350616297", "SPARK/local-1797350602335", "SPARK/local-1797350582043", "SPARK/local-1797350571045", "SPARK/local-1797350559590"}
	engines := map[string][]string{}
	for _, j := range g.Jobs {
		rs, err := r.st.Runs(context.Background(), j.Ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range rs {
			if run.EngineID != "" {
				engines[j.Name] = append(engines[j.Name], run.EngineID)
			}
		}
	}
	if want := map[string][]string{
		"ingest-orders":               {"e3e2fec7cd98b33e3d5e1cf2e9445709"},
		"ingest-orders-failing":       {"1da86c97fc63565db558a06d91c1ad94"},
		"20261215_160357_00004_izzmi": {"TRINO/20261215_160357_00004_izzmi"},
		"20261215_160359_00005_izzmi": {"TRINO/20261215_160359_00005_izzmi"},
		taskJob.Name:                  dagRuns,
		createJob.Name:                applications,
		appendJob.Name:                applications,
		// A DAG and its Spark application have one name.
		dagJob.Name: slices.Concat(applications[:1], dagRuns[:1], applications[1:2], dagRuns[1:2], applications[2:3], dagRuns[2:3],
			applications[3:4], dagRuns[3:4], applications[4:], dagRuns[4:]),
	}; !reflect.DeepEqual(engines, want) {
		t.Errorf("engine IDs: %v, want %v", engines, want)
	}

	r.sendRecorded(t, evs, "duplicate")
	if !reflect.DeepEqual(graph(t, r.st), g) {
		t.Error("sending the recording again changed the graph")
	}

	// Refused: another team's job, and a token for another audience.
	first := evs[0]
	if first.Engine != "flink" {
		t.Fatalf("the first event is %s's, want flink's", first.Engine)
	}
	if code, _, body := r.post(t, r.token(t, "team-sales"), first.Body); code != http.StatusForbidden || !strings.Contains(body, "another team") {
		t.Errorf("flink's event from team-sales: %d %s, want 403", code, body)
	}
	if code, _, body := r.post(t, r.iss.Workload(t, "team-ingest", "catalog"), first.Body); code != http.StatusUnauthorized {
		t.Errorf("a token for another audience: %d %s, want 401", code, body)
	}
	if !reflect.DeepEqual(graph(t, r.st), g) {
		t.Error("a refused event changed the graph")
	}
	stored, err := r.st.Events(context.Background(), 1000)
	if err != nil || len(stored) != len(evs) {
		t.Fatalf("%d raw events kept, want %d: %v", len(stored), len(evs), err)
	}
	if i := slices.IndexFunc(stored, func(e store.Event) bool { return bytes.Equal(e.Raw, first.Body) }); i < 0 ||
		stored[i].Team != "team-ingest" || stored[i].Sender != r.iss.URL+" system:serviceaccount:team-ingest:sender" ||
		!stored[i].ReceivedAt.Equal(storetest.At(10, 0, 0, 0)) {
		t.Error("the first event is not kept byte for byte with its sender and receipt time")
	}
}

// A cancelled, a failed and a finished Flink job each end with their own
// outcome.
func TestHowFlinksJobsEnd(t *testing.T) {
	evs, err := recorded.Events(os.DirFS("../fixtures/ends"))
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	r.sendRecorded(t, evs, "stored")
	got := map[string]map[store.Outcome]int{}
	for _, j := range graph(t, r.st).Jobs {
		// OpenLineage calls a job whose sources are bounded a batch one.
		want := store.Stream
		if j.Name == "stream-finished" {
			want = store.Batch
		}
		if j.Kind != want || j.Team != "team-ingest" {
			t.Errorf("%s: a %s job of %s, want a %s one of team-ingest", j.Ref, j.Kind, j.Team, want)
		}
		got[j.Name] = outcomes(t, r.st, j.Ref)
	}
	if want := map[string]map[store.Outcome]int{
		"stream-cancelled": {store.Aborted: 1},
		"stream-failed":    {store.Failed: 1},
		"stream-finished":  {store.Completed: 1},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("outcomes %v, want %v", got, want)
	}
}

// The recording sent backwards leaves the same graph and runs: event
// times, not arrival, decide.
func TestTheRecordingInReverse(t *testing.T) {
	state := func(evs []recorded.Event) (store.Graph, map[lineage.Ref][]store.Run) {
		r := newRig(t)
		r.sendRecorded(t, evs, "stored")
		g, runs := graph(t, r.st), map[lineage.Ref][]store.Run{}
		for _, j := range g.Jobs {
			rs, err := r.st.Runs(context.Background(), j.Ref, 100)
			if err != nil || len(rs) == 0 {
				t.Fatalf("%s: %d runs: %v", j.Ref, len(rs), err)
			}
			runs[j.Ref] = rs
		}
		return g, runs
	}
	evs := recordedEvents(t)
	g, runs := state(evs)
	slices.Reverse(evs)
	rg, rruns := state(evs)
	if !reflect.DeepEqual(rg, g) {
		t.Errorf("graph:\n got %+v\nwant %+v", rg, g)
	}
	if !reflect.DeepEqual(rruns, runs) {
		t.Errorf("runs:\n got %+v\nwant %+v", rruns, runs)
	}
}

// A Flink job ID that cannot be recorded leaves the event's run without one.
func TestAFlinkJobIDThatCannotBeRecorded(t *testing.T) {
	for what, id := range map[string]string{"too long": strings.Repeat("a", 4<<10), "a NUL": `a\u0000`} {
		r := newRig(t)
		ev := bytes.ReplaceAll(body(t, "0001-flink"), []byte("e3e2fec7cd98b33e3d5e1cf2e9445709"), []byte(id))
		if code, _, answer := r.post(t, r.token(t, "team-ingest"), ev); code != http.StatusOK {
			t.Errorf("%s: %d %s", what, code, answer)
		}
		runs, err := r.st.Runs(context.Background(), ingestJob, 10)
		if err != nil || len(runs) != 1 || runs[0].EngineID != "" {
			t.Errorf("%s: %v %.200v", what, err, runs)
		}
		if !strings.Contains(r.logs.String(), "run.flink_job") {
			t.Errorf("%s: the log does not name the facet", what)
		}
	}
}

// The flink_job facet counts over another engine's in the same event.
func TestAFlinkJobIDCountsOverAnotherEngines(t *testing.T) {
	const id = "e3e2fec7cd98b33e3d5e1cf2e9445709"
	for facet, want := range map[string]string{
		`"flink_job":{"_producer":"https://p.internal","_schemaURL":"https://p.internal/s","jobId":"` + id + `"},`: id,
		"": "AIRFLOW/scheduled__2026-12-13T00:00:00+00:00",
	} {
		var doc map[string]any
		if err := json.Unmarshal(body(t, "0005-airflow"), &doc); err != nil {
			t.Fatal(err)
		}
		run := doc["run"].(map[string]any)
		facets, err := json.Marshal(run["facets"])
		if err != nil {
			t.Fatal(err)
		}
		run["facets"] = json.RawMessage("{" + facet + string(facets[1:]))
		ev, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		r := newRig(t)
		if code, _, answer := r.post(t, r.token(t, "team-sales"), ev); code != http.StatusOK {
			t.Fatalf("%d %s", code, answer)
		}
		runs, err := r.st.Runs(context.Background(), dagJob, 10)
		if err != nil || len(runs) != 1 || runs[0].EngineID != want {
			t.Errorf("with %q: %v %+v, want the ID %s", facet, err, runs, want)
		}
	}
}
