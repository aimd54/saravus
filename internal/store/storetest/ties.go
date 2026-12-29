// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// tieAt is the event time tied events share.
var tieAt = At(6, 9, 0, 0)

// tied is one event of a group that names the same dataset, job and run.
// Zero fields say nothing, except that the dataset is unowned and the
// event is RUNNING.
type tied struct {
	before      time.Duration // how long before tieAt the event is, or after when negative
	team        string
	topic       bool
	kind        store.JobKind
	integration string
	run         store.RunUpdate
}

// tiedRow is what a group of tied events leaves in the rows it names.
type tiedRow struct {
	Dataset store.Dataset
	Job     store.Job
	Edge    store.Edge
	Run     store.Run
}

// Values that differ in case sort one way by bytes and the other under
// ICU's en-US, which the Postgres tests use.
var tiedCases = []struct {
	name   string
	events []tied
	want   func(*tiedRow)
}{
	{"a dataset's team", []tied{{team: "Team-b"}, {team: "team-a"}, {}, {team: "team-c", before: time.Second}},
		func(w *tiedRow) { w.Dataset.Team = "team-a" }},
	{"a dataset's topic", []tied{{team: "team-a", topic: true}, {team: "team-a"}},
		func(w *tiedRow) { w.Dataset.Team, w.Dataset.Topic = "team-a", true }},
	{"a dataset's team and topic come from one event", []tied{{team: "team-a", topic: true}, {team: "team-b"}, {topic: true}},
		func(w *tiedRow) { w.Dataset.Team = "team-b" }},
	{"a dataset's team in one minute", []tied{{team: "team-b", topic: true}, {team: "team-a", before: -30 * time.Second}, {before: -59 * time.Second}},
		func(w *tiedRow) { w.Dataset.Team, w.Dataset.Topic = "team-b", true }},
	{"a dataset's team in the next minute", []tied{{team: "team-b", before: -59 * time.Second}, {team: "team-a", before: -time.Minute}},
		func(w *tiedRow) { w.Dataset.Team = "team-a" }},
	{"the kind of a job that Airflow and its Spark application name in one minute, Airflow last", []tied{
		{kind: store.Batch, integration: "AIRFLOW"}, {kind: store.Batch, integration: "SPARK", before: -10 * time.Second},
		{kind: store.Batch, integration: "SPARK", before: -30 * time.Second}, {kind: store.Batch, integration: "AIRFLOW", before: -40 * time.Second},
	}, func(w *tiedRow) { w.Job.Integration = "AIRFLOW" }},
	{"the kind of a job that Airflow and its Spark application name in one minute, Spark last", []tied{
		{kind: store.Batch, integration: "AIRFLOW"}, {kind: store.Batch, integration: "SPARK", before: -10 * time.Second},
		{kind: store.Batch, integration: "AIRFLOW", before: -30 * time.Second}, {kind: store.Batch, integration: "SPARK", before: -40 * time.Second},
	}, func(w *tiedRow) { w.Job.Integration = "SPARK" }},
	{"a job's kind, before events of its minute that give none", []tied{
		{kind: store.Stream, integration: "FLINK"}, {kind: store.Batch, integration: "SPARK", before: -30 * time.Second}, {before: -40 * time.Second},
	}, func(w *tiedRow) { w.Job.Integration = "SPARK" }},
	{"a run's parent in one minute", []tied{{run: store.RunUpdate{Parent: "run-b"}}, {run: store.RunUpdate{Parent: "run-a"}, before: -30 * time.Second}},
		func(w *tiedRow) { w.Run.Parent = "run-a" }},
	{"a job's kind", []tied{{kind: store.Batch}, {kind: store.Stream}, {kind: store.Dashboard}, {}},
		func(w *tiedRow) { w.Job.Kind = store.Stream }},
	{"a job's integration", []tied{
		{kind: store.Stream, integration: "FLINK"}, {kind: store.Stream, integration: "flink"}, {kind: store.Stream},
		{kind: store.Stream, integration: "spark", before: time.Second},
	}, func(w *tiedRow) { w.Job.Kind, w.Job.Integration = store.Stream, "flink" }},
	{"a job's kind and integration come from one event", []tied{
		{kind: store.Batch, integration: "SPARK"}, {kind: store.Dashboard}, {kind: store.Batch, integration: "TRINO"},
	}, func(w *tiedRow) { w.Job.Kind = store.Dashboard }},
	{"a run's parent", []tied{
		{run: store.RunUpdate{Parent: "Run-b"}}, {run: store.RunUpdate{Parent: "run-a"}}, {},
		{run: store.RunUpdate{Parent: "run-c"}, before: time.Second},
	}, func(w *tiedRow) { w.Run.Parent = "run-a" }},
	{"a run's parent's job", []tied{
		{run: store.RunUpdate{Parent: "run-a", ParentJob: lineage.Ref{Namespace: "ns", Name: "Job-b"}}},
		{run: store.RunUpdate{Parent: "run-a", ParentJob: lineage.Ref{Namespace: "ns", Name: "job-a"}}},
		{run: store.RunUpdate{Parent: "run-a", ParentJob: lineage.Ref{Namespace: "Other", Name: "job-c"}}},
		{run: store.RunUpdate{Parent: "run-a"}},
		{run: store.RunUpdate{Parent: "run-a", ParentJob: lineage.Ref{Namespace: "ns", Name: "job-z"}}, before: time.Second},
	}, func(w *tiedRow) {
		w.Run.Parent, w.Run.ParentJob = "run-a", lineage.Ref{Namespace: "ns", Name: "job-a"}
	}},
	{"a run's parent and its job come from one event", []tied{
		{run: store.RunUpdate{Parent: "run-a", ParentJob: lineage.Ref{Namespace: "z", Name: "z"}}},
		{run: store.RunUpdate{Parent: "run-b", ParentJob: lineage.Ref{Namespace: "a", Name: "z"}}},
		{run: store.RunUpdate{Parent: "run-b", ParentJob: lineage.Ref{Namespace: "b", Name: "a"}}},
		{},
	}, func(w *tiedRow) { w.Run.Parent, w.Run.ParentJob = "run-b", lineage.Ref{Namespace: "b", Name: "a"} }},
	{"a run's nominal start", []tied{
		{run: store.RunUpdate{NominalStart: ptr(At(6, 2, 0, 0))}}, {run: store.RunUpdate{NominalStart: ptr(At(6, 3, 0, 0))}}, {},
		{run: store.RunUpdate{NominalStart: ptr(At(6, 4, 0, 0))}, before: time.Second},
	}, func(w *tiedRow) { w.Run.NominalStart = ptr(At(6, 3, 0, 0)) }},
	{"a run's engine ID", []tied{
		{run: store.RunUpdate{EngineID: "Job-b"}}, {run: store.RunUpdate{EngineID: "job-a"}}, {},
		{run: store.RunUpdate{EngineID: "job-c"}, before: time.Second},
	}, func(w *tiedRow) { w.Run.EngineID = "job-a" }},
	{"a run's outcome", []tied{
		{run: store.RunUpdate{Type: lineage.Start}},
		{run: store.RunUpdate{Type: lineage.Complete, Rows: ptr(int64(9))}},
		{run: store.RunUpdate{Type: lineage.Abort}},
		{run: store.RunUpdate{Type: lineage.Fail}},
	}, func(w *tiedRow) { w.Run.Start, w.Run.End, w.Run.Outcome = &tieAt, &tieAt, store.Failed }},
	{"a run's error", []tied{
		{run: store.RunUpdate{Type: lineage.Fail}},
		{run: store.RunUpdate{Type: lineage.Fail, Error: "Table not found"}},
		{run: store.RunUpdate{Type: lineage.Fail, Error: "disk full"}},
	}, func(w *tiedRow) { w.Run.End, w.Run.Outcome, w.Run.Error = &tieAt, store.Failed, "disk full" }},
	{"a run's rows", []tied{
		{run: store.RunUpdate{Type: lineage.Complete}},
		{run: store.RunUpdate{Type: lineage.Complete, Rows: ptr(int64(10))}},
		{run: store.RunUpdate{Type: lineage.Complete, Rows: ptr(int64(9))}},
	}, func(w *tiedRow) { w.Run.End, w.Run.Outcome, w.Run.Rows = &tieAt, store.Completed, ptr(int64(10)) }},
	{"any count of rows over none", []tied{
		{run: store.RunUpdate{Type: lineage.Complete}},
		{run: store.RunUpdate{Type: lineage.Complete, Rows: ptr(int64(-1))}},
	}, func(w *tiedRow) { w.Run.End, w.Run.Outcome, w.Run.Rows = &tieAt, store.Completed, ptr(int64(-1)) }},
	{"a run's end comes from one event", []tied{
		{run: store.RunUpdate{Type: lineage.Fail, Error: "a", Rows: ptr(int64(5))}},
		{run: store.RunUpdate{Type: lineage.Fail, Error: "b"}},
		{run: store.RunUpdate{Type: lineage.Complete, Rows: ptr(int64(9))}},
	}, func(w *tiedRow) { w.Run.End, w.Run.Outcome, w.Run.Error = &tieAt, store.Failed, "b" }},
	{"every field at once", []tied{
		{team: "team-a", kind: store.Stream, integration: "FLINK", run: store.RunUpdate{Type: lineage.Start, Parent: "p2", EngineID: "e1"}},
		{team: "team-b", topic: true, kind: store.Batch, integration: "SPARK", run: store.RunUpdate{Type: lineage.Complete, Parent: "p1", Rows: ptr(int64(3))}},
		{kind: store.Stream, integration: "AIRFLOW", run: store.RunUpdate{Type: lineage.Fail, Error: "no", EngineID: "e2", NominalStart: ptr(At(6, 2, 0, 0))}},
		{team: "team-b", run: store.RunUpdate{Type: lineage.Abort, Parent: "p3", NominalStart: ptr(At(6, 1, 0, 0))}},
	}, func(w *tiedRow) {
		w.Dataset.Team, w.Dataset.Topic = "team-b", true
		w.Job.Kind, w.Job.Integration = store.Stream, "FLINK"
		w.Run.Parent, w.Run.EngineID, w.Run.NominalStart = "p3", "e2", ptr(At(6, 2, 0, 0))
		w.Run.Start, w.Run.End, w.Run.Outcome, w.Run.Error = &tieAt, &tieAt, store.Failed, "no"
	}},
}

// Events of one time or one minute that disagree leave the same rows in every
// order of arrival. Each order names a dataset, a job and a run of its own.
func tiedEventsGiveTheSameRowsInAnyOrder(t *testing.T, s store.Store) {
	n := 1000
	for _, tc := range tiedCases {
		t.Run(tc.name, func(t *testing.T) {
			events := make([]store.Record, len(tc.events))
			first := tieAt.Add(-tc.events[0].before)
			last := first
			for i, e := range tc.events {
				at := tieAt.Add(-e.before)
				first = minTime(first, at)
				if at.After(last) {
					last = at
				}
				u := e.run
				if u.Type == "" {
					u.Type = lineage.Running
				}
				events[i] = rec(fmt.Sprintf("tied-%d", i), at, "team-sales", store.JobClaim{Kind: e.kind, Integration: e.integration}, &u, nil, gold)
				team := e.team
				if team == "" {
					team = owner.Unowned
				}
				events[i].Datasets = []store.Dataset{{Team: team, Topic: e.topic}}
			}
			for _, order := range permutations(events) {
				n++
				ds := lineage.Ref{Namespace: "tied", Name: RunID(n)}
				job := lineage.Ref{Namespace: "team-sales", Name: RunID(n)}
				keys := make([]string, len(order))
				for i, r := range order {
					keys[i] = r.Key
					claim, u := *r.Job, *r.Run
					claim.Ref, u.ID = job, RunID(n)
					r.Key, r.Job, r.Run = r.Key+RunID(n), &claim, &u
					r.Datasets = []store.Dataset{{Ref: ds, Team: r.Datasets[0].Team, Topic: r.Datasets[0].Topic}}
					r.Edges = []store.EdgeClaim{{Dataset: ds, Access: store.Writes}}
					order[i] = r
				}
				recordAll(t, s, order)
				want := tiedRow{
					Dataset: store.Dataset{Ref: ds, Team: owner.Unowned, FirstSeen: first, LastSeen: store.Minute(last)},
					Job:     store.Job{Ref: job, Team: "team-sales", Kind: store.Batch, FirstSeen: first, LastSeen: store.Minute(last)},
					Edge:    store.Edge{Job: job, Dataset: ds, Access: store.Writes, FirstSeen: first, LastSeen: last},
					Run:     store.Run{ID: RunID(n), Job: job},
				}
				tc.want(&want)
				if got := tiedRows(t, s, ds, job); !reflect.DeepEqual(got, want) {
					g, _ := json.Marshal(got)
					w, _ := json.Marshal(want)
					t.Fatalf("rows after %v:\n got %s\nwant %s", keys, g, w)
				}
			}
		})
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// tiedRows reads the rows of one dataset and one job, which has one run.
func tiedRows(t *testing.T, s store.Store, ds, job lineage.Ref) tiedRow {
	t.Helper()
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := s.Runs(ctx, job, 2)
	if err != nil || len(rs) != 1 {
		t.Fatalf("%d runs of %s, want 1: %v", len(rs), job, err)
	}
	row := tiedRow{Run: rs[0]}
	for _, d := range g.Datasets {
		if d.Ref == ds {
			row.Dataset = d
		}
	}
	for _, j := range g.Jobs {
		if j.Ref == job {
			row.Job = j
		}
	}
	for _, e := range g.Edges {
		if e.Job == job {
			row.Edge = e
		}
	}
	return row
}
