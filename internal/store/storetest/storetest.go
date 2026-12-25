// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package storetest is the contract every store implementation passes.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// Run runs the contract against stores from open, one per test: with the
// events of each test recorded one at a time, in one group, and in groups cut
// at random with repeats.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	tests := []struct {
		name string
		f    func(t *testing.T, s store.Store)
	}{
		{"RecordsASmallHistory", recordsASmallHistory},
		{"ARepeatIsRecordedOnce", aRepeatIsRecordedOnce},
		{"ConcurrentRepeatsAreRecordedOnce", concurrentRepeatsAreRecordedOnce},
		{"ConcurrentEventsThatShareDatasetsAreAllRecorded", concurrentEventsThatShareDatasetsAreAllRecorded},
		{"OrderDoesNotMatter", orderDoesNotMatter},
		{"AnOlderEventArrivingLaterOverwritesNothing", anOlderEventArrivingLaterOverwritesNothing},
		{"TiedEventsGiveTheSameRowsInAnyOrder", tiedEventsGiveTheSameRowsInAnyOrder},
		{"AFailedRunStaysFailed", aFailedRunStaysFailed},
		{"AnEventWithoutAJobTypeKeepsTheKind", anEventWithoutAJobTypeKeepsTheKind},
		{"AClaimedJobRefusesAnotherTeam", aClaimedJobRefusesAnotherTeam},
		{"AnUnownedJobTakesATeamFromItsOwnSender", anUnownedJobTakesATeamFromItsOwnSender},
		{"NamingATeamBeforeOrAfterNoneGivesTheSameJob", namingATeamBeforeOrAfterNoneGivesTheSameJob},
		{"ARepeatNeverChangesAJobsTeam", aRepeatNeverChangesAJobsTeam},
		{"AnEmptySenderMatchesNone", anEmptySenderMatchesNone},
		{"ASenderNoLongerListedHasNoUnownedJob", aSenderNoLongerListedHasNoUnownedJob},
		{"AnUnlistedSenderIsNotKept", anUnlistedSenderIsNotKept},
		{"ARefusedSenderGainsNothing", aRefusedSenderGainsNothing},
		{"ConcurrentTeamsGiveAnUnownedJobOne", concurrentTeamsGiveAnUnownedJobOne},
		{"TwoJobsEachRecordARunUnderOneID", twoJobsEachRecordARunUnderOneID},
		{"ARunIsFoundByItsWholeKey", aRunIsFoundByItsWholeKey},
		{"ARepeatUnderAnotherKeyChangesNoRow", aRepeatUnderAnotherKeyChangesNoRow},
		{"AnEventNotesItsHops", anEventNotesItsHops},
		{"ARefusedOrRepeatedEventNotesNothing", aRefusedOrRepeatedEventNotesNothing},
		{"ARunNotesTheJobsBelowIt", aRunNotesTheJobsBelowIt},
		{"PruneNotesWhatItDeletes", pruneNotesWhatItDeletes},
		{"PruneNotesTheJobsBelowADeletedRun", pruneNotesTheJobsBelowADeletedRun},
		{"ACursorIsReadAgain", aCursorIsReadAgain},
		{"HopsReadsTheSameAsEverything", hopsReadsTheSameAsEverything},
		{"OwnersNameEveryHop", ownersNameEveryHop},
		{"AReadSeesOneMoment", aReadSeesOneMoment},
		{"PruneRemovesWhatIsPastRetention", pruneRemovesWhatIsPastRetention},
		{"RunsAreNewestFirstAndLimited", runsAreNewestFirstAndLimited},
		{"APartOfARunOfTheSameJobIsLeftOut", aPartOfARunOfTheSameJobIsLeftOut},
		{"ARunTakesItsScheduleAndReasonFromAbove", aRunTakesItsScheduleAndReasonFromAbove},
		{"AParentThatNamesNoRunEndsTheClimb", aParentThatNamesNoRunEndsTheClimb},
		{"EveryJobsRunsAreReadAtOnce", everyJobsRunsAreReadAtOnce},
		{"ARunKeepsTheLatestEngineID", aRunKeepsTheLatestEngineID},
		{"ARunKeepsTheIDOfAnyEngine", aRunKeepsTheIDOfAnyEngine},
		{"AnEventItCannotHoldIsRefused", anEventItCannotHoldIsRefused},
		{"TheLongestNamesAreHeld", theLongestNamesAreHeld},
		{"GroupsChangeNothing", groupsChangeNothing},
		{"ARefusedEventFailsAlone", aRefusedEventFailsAlone},
		{"AGroupNotesItsHops", aGroupNotesItsHops},
		{"PingAnswers", func(t *testing.T, s store.Store) {
			if err := s.Ping(context.Background()); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, way := range ways {
		t.Run(way.name, func(t *testing.T) {
			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					s := open(t)
					t.Cleanup(s.Close)
					tc.f(t, sent{s, way.groups(t)})
				})
			}
		})
	}
}

var ctx = context.Background()

// recordAll records events in the groups s is given them in, and returns how
// many were stored.
func recordAll(t *testing.T, s store.Store, rs []store.Record) (stored int) {
	t.Helper()
	for _, group := range s.(sent).groups(rs) {
		for i, o := range s.RecordAll(ctx, group) {
			if o.Err != nil {
				t.Fatalf("record %s: %v", group[i].Key, o.Err)
			}
			if o.Stored {
				stored++
			}
		}
	}
	return stored
}

// The topic and the ingest table are first seen together; the namespace
// breaks the tie, and "iceberg://" sorts before "kafka://".
var wantDatasets = []store.Dataset{
	{Ref: Ingest, Team: "team-ingest", FirstSeen: At(1, 0, 0, 0), LastSeen: At(4, 2, 11, 0)},
	{Ref: Topic, Team: "team-ingest", Topic: true, FirstSeen: At(1, 0, 0, 0), LastSeen: At(3, 12, 0, 0)},
	{Ref: Gold, Team: "team-sales", FirstSeen: At(2, 2, 0, 0), LastSeen: At(4, 8, 30, 0)},
}

var wantJobs = []store.Job{
	{Ref: Flink, Team: "team-ingest", Kind: store.Stream, Integration: "FLINK", FirstSeen: At(1, 0, 0, 0), LastSeen: At(3, 12, 0, 0)},
	{Ref: Spark, Team: "team-sales", Kind: store.Batch, Integration: "SPARK", FirstSeen: At(2, 2, 0, 0), LastSeen: At(4, 2, 11, 0)},
	{Ref: Dash, Team: "team-sales", Kind: store.Dashboard, Integration: "SUPERSET", FirstSeen: At(4, 8, 30, 0), LastSeen: At(4, 8, 30, 0)},
}

var wantEdges = []store.Edge{
	{Job: Flink, Dataset: Ingest, Access: store.Writes, FirstSeen: At(1, 0, 0, 0), LastSeen: At(3, 12, 0, 0)},
	{Job: Flink, Dataset: Topic, Access: store.Reads, FirstSeen: At(1, 0, 0, 0), LastSeen: At(3, 12, 0, 0)},
	{Job: Spark, Dataset: Ingest, Access: store.Reads, FirstSeen: At(2, 2, 0, 0), LastSeen: At(4, 2, 11, 0)},
	{Job: Spark, Dataset: Gold, Access: store.Writes, FirstSeen: At(2, 2, 0, 0), LastSeen: At(4, 2, 11, 0)},
	{Job: Dash, Dataset: Gold, Access: store.Reads, FirstSeen: At(4, 8, 30, 0), LastSeen: At(4, 8, 30, 0)},
}

// wantSparkRuns is newest first: R4 started on the 4th, R3 on the 3rd,
// R2 on the 2nd. R3 failed at 02:09:30; the older ABORT changed nothing.
// R4's end arrived before its start.
var wantSparkRuns = []store.Run{
	{ID: RunID(4), Job: Spark, Parent: "01970000-0000-7000-9000-000000000004", Start: ptr(At(4, 2, 0, 0)), End: ptr(At(4, 2, 11, 0)),
		Outcome: store.Completed, NominalStart: ptr(At(4, 2, 0, 0)), Rows: ptr(int64(48877))},
	{ID: RunID(3), Job: Spark, Parent: "01970000-0000-7000-9000-000000000003", Start: ptr(At(3, 2, 0, 0)), End: ptr(At(3, 2, 9, 30)),
		Outcome: store.Failed, Error: "Table not found: ingest.orders_v2", NominalStart: ptr(At(3, 2, 0, 0))},
	{ID: RunID(2), Job: Spark, Parent: "01970000-0000-7000-9000-000000000002", Start: ptr(At(2, 2, 0, 0)), End: ptr(At(2, 2, 12, 0)),
		Outcome: store.Completed, NominalStart: ptr(At(2, 2, 0, 0)), Rows: ptr(int64(48211))},
}

// WantGraph is the graph Sales leaves behind.
func WantGraph() store.Graph {
	return store.Graph{Datasets: slices.Clone(wantDatasets), Jobs: slices.Clone(wantJobs), Edges: slices.Clone(wantEdges)}
}

// WantRuns are the runs it leaves behind, by job, newest first.
func WantRuns() map[lineage.Ref][]store.Run {
	return map[lineage.Ref][]store.Run{
		Flink: {{ID: RunID(1), Job: Flink, Start: ptr(At(1, 0, 0, 0)), EngineID: FlinkJobID}},
		Spark: slices.Clone(wantSparkRuns),
		Dash:  {{ID: RunID(5), Job: Dash, End: ptr(At(4, 8, 30, 0)), Outcome: store.Completed}},
	}
}

type snapshot struct {
	Graph  store.Graph
	Runs   map[string][]store.Run
	Events []string
}

func snap(t *testing.T, s store.Store) snapshot {
	t.Helper()
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sn := snapshot{Graph: g, Runs: map[string][]store.Run{}}
	for _, j := range g.Jobs {
		rs, err := s.Runs(ctx, j.Ref, 100)
		if err != nil {
			t.Fatal(err)
		}
		sn.Runs[j.String()] = rs
	}
	evs, err := s.Events(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		sn.Events = append(sn.Events, e.Key)
	}
	slices.Sort(sn.Events)
	return sn
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func recordsASmallHistory(t *testing.T, s store.Store) {
	if n := recordAll(t, s, Sales()); n != 10 {
		t.Fatalf("%d events stored, want 10 (11 sent, one a repeat)", n)
	}
	sn := snap(t, s)
	equal(t, "datasets", sn.Graph.Datasets, wantDatasets)
	equal(t, "jobs", sn.Graph.Jobs, wantJobs)
	equal(t, "edges", sn.Graph.Edges, wantEdges)
	for job, want := range WantRuns() {
		equal(t, job.String()+" runs", sn.Runs[job.String()], want)
	}
	if len(sn.Events) != 10 {
		t.Fatalf("%d raw events, want 10", len(sn.Events))
	}
	evs, err := s.Events(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	// The newest received is the dashboard's, the last sent.
	if len(evs) != 1 || evs[0].Key != "s8" || string(evs[0].Raw) != `{"key":"s8"}` || evs[0].Team != "team-sales" {
		t.Fatalf("newest raw event %+v", evs)
	}
}

func aRepeatIsRecordedOnce(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	before := snap(t, s)
	if n := recordAll(t, s, Sales()); n != 0 {
		t.Fatalf("a second pass stored %d events", n)
	}
	equal(t, "after a second pass", snap(t, s), before)
}

func concurrentRepeatsAreRecordedOnce(t *testing.T, s store.Store) {
	r := Sales()[0]
	var stored atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.Record(ctx, r)
			if err != nil {
				t.Error(err)
			}
			if ok {
				stored.Add(1)
			}
		}()
	}
	wg.Wait()
	if stored.Load() != 1 {
		t.Fatalf("%d of 20 concurrent repeats stored, want 1", stored.Load())
	}
	sn := snap(t, s)
	if len(sn.Events) != 1 || len(sn.Graph.Jobs) != 1 {
		t.Fatalf("after concurrent repeats: %d events, %d jobs", len(sn.Events), len(sn.Graph.Jobs))
	}
}

// concurrentEventsThatShareDatasetsAreAllRecorded has eight jobs name the
// same six datasets, each event in another order.
func concurrentEventsThatShareDatasetsAreAllRecorded(t *testing.T, s store.Store) {
	const jobs, each, sets = 8, 10, 6
	var wg sync.WaitGroup
	for j := range jobs {
		wg.Go(func() {
			for i := range each {
				var reads []lineage.Ref
				for d := range sets {
					reads = append(reads, lineage.Ref{Namespace: "ns", Name: fmt.Sprint((d + i + j) % sets)})
				}
				if j%2 == 1 {
					slices.Reverse(reads)
				}
				at := At(5, j, i, 0)
				r := store.Record{Key: fmt.Sprint(j, " ", i), ReceivedAt: at, Time: at, Sender: "s", Team: "team-sales", Raw: []byte("{}"),
					Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "ns", Name: fmt.Sprint("job", j)}}, Run: run(j*each+i, lineage.Complete)}
				for _, d := range reads {
					r.Datasets = append(r.Datasets, store.Dataset{Ref: d, Team: "team-sales"})
					r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d, Access: store.Reads})
				}
				if ok, err := s.Record(ctx, r); err != nil || !ok {
					t.Errorf("event %s: stored %v, %v", r.Key, ok, err)
				}
			}
		})
	}
	wg.Wait()
	sn := snap(t, s)
	if len(sn.Events) != jobs*each || len(sn.Graph.Datasets) != sets || len(sn.Graph.Edges) != jobs*sets {
		t.Fatalf("%d events, %d datasets, %d edges; want %d, %d, %d", len(sn.Events), len(sn.Graph.Datasets), len(sn.Graph.Edges),
			jobs*each, sets, jobs*sets)
	}
}

// orderDoesNotMatter records the events backwards: event times, not
// arrival, decide every row. FirstSeen, and with it the graph's order, is
// the earliest event time, so the snapshot matches the forward one.
func orderDoesNotMatter(t *testing.T, s store.Store) {
	rs := Sales()
	slices.Reverse(rs)
	recordAll(t, s, rs)
	sn := snap(t, s)
	equal(t, "datasets", sn.Graph.Datasets, wantDatasets)
	equal(t, "jobs", sn.Graph.Jobs, wantJobs)
	equal(t, "edges", sn.Graph.Edges, wantEdges)
	equal(t, "daily runs", sn.Runs[Spark.String()], wantSparkRuns)
}

// The events below arrive out of order, so that neither the first nor the
// last to arrive is the latest. A run keeps its earliest start; a job its
// latest kind and integration; a dataset its latest team and topic; a run
// its parent and nominal start from the latest event carrying them.
func anOlderEventArrivingLaterOverwritesNothing(t *testing.T, s store.Store) {
	stream := store.JobClaim{Ref: Spark, Kind: store.Stream, Integration: "FLINK"}
	board := store.JobClaim{Ref: Spark, Kind: store.Dashboard, Integration: "SUPERSET"}
	ev := func(key string, at time.Time, job store.JobClaim, run int, typ lineage.Type, parent int, team string, topic bool) store.Record {
		u := &store.RunUpdate{ID: RunID(run), Type: typ}
		if parent != 0 {
			u.Parent, u.NominalStart = parentID(parent), ptr(at)
		}
		r := rec(key, at, "team-sales", job, u, nil, gold)
		r.Datasets[0].Team, r.Datasets[0].Topic = team, topic
		return r
	}
	// only gives r's run a parent, or with parent 0 a nominal start.
	only := func(r store.Record, parent int) store.Record {
		if parent == 0 {
			r.Run.NominalStart = ptr(r.Time)
		} else {
			r.Run.Parent = parentID(parent)
		}
		return r
	}
	recordAll(t, s, []store.Record{
		ev("a", At(5, 10, 0, 0), stream, 90, lineage.Start, 91, "team-ingest", false),
		ev("b", At(5, 10, 15, 0), stream, 90, lineage.Running, 94, "team-sales", false),
		ev("c", At(5, 9, 0, 0), spark, 90, lineage.Start, 90, "team-sales", false),
		ev("d", At(5, 9, 30, 0), spark, 90, lineage.Start, 93, "team-sales", false),
		ev("e", At(5, 11, 0, 0), board, 92, lineage.Running, 0, "team-ops", true),
		ev("f", At(5, 10, 30, 0), stream, 92, lineage.Start, 92, "team-sales", false),
		// Run 95 carries only a nominal start, run 96 only a parent, the
		// newer event first.
		only(ev("g", At(5, 10, 0, 0), spark, 95, lineage.Running, 0, "team-sales", false), 0),
		only(ev("h", At(5, 9, 0, 0), spark, 95, lineage.Running, 0, "team-sales", false), 0),
		only(ev("i", At(5, 10, 0, 0), spark, 96, lineage.Running, 0, "team-sales", false), 97),
		only(ev("j", At(5, 9, 0, 0), spark, 96, lineage.Running, 0, "team-sales", false), 98),
		// Runs 88 and 89 get the same, the older event first.
		only(ev("k", At(5, 9, 0, 0), spark, 88, lineage.Running, 0, "team-sales", false), 0),
		only(ev("l", At(5, 10, 0, 0), spark, 88, lineage.Running, 0, "team-sales", false), 0),
		only(ev("m", At(5, 9, 0, 0), spark, 89, lineage.Running, 0, "team-sales", false), 86),
		only(ev("n", At(5, 10, 0, 0), spark, 89, lineage.Running, 0, "team-sales", false), 87),
	})

	sn := snap(t, s)
	equal(t, "jobs", sn.Graph.Jobs, []store.Job{{Ref: Spark, Team: "team-sales", Kind: store.Dashboard, Integration: "SUPERSET",
		FirstSeen: At(5, 9, 0, 0), LastSeen: At(5, 11, 0, 0)}})
	equal(t, "datasets", sn.Graph.Datasets, []store.Dataset{{Ref: Gold, Team: "team-ops", Topic: true,
		FirstSeen: At(5, 9, 0, 0), LastSeen: At(5, 11, 0, 0)}})
	equal(t, "runs", sn.Runs[Spark.String()], []store.Run{
		{ID: RunID(92), Job: Spark, Parent: parentID(92), Start: ptr(At(5, 10, 30, 0)), NominalStart: ptr(At(5, 10, 30, 0))},
		{ID: RunID(90), Job: Spark, Parent: parentID(94), Start: ptr(At(5, 9, 0, 0)), NominalStart: ptr(At(5, 10, 15, 0))},
		{ID: RunID(96), Job: Spark, Parent: parentID(97)},
		{ID: RunID(95), Job: Spark, NominalStart: ptr(At(5, 10, 0, 0))},
		{ID: RunID(89), Job: Spark, Parent: parentID(87)},
		{ID: RunID(88), Job: Spark, NominalStart: ptr(At(5, 10, 0, 0))},
	})
}

// permutations returns every order of rs.
func permutations(rs []store.Record) [][]store.Record {
	if len(rs) <= 1 {
		return [][]store.Record{slices.Clone(rs)}
	}
	var out [][]store.Record
	for i := range rs {
		rest := slices.Delete(slices.Clone(rs), i, i+1)
		for _, p := range permutations(rest) {
			out = append(out, append([]store.Record{rs[i]}, p...))
		}
	}
	return out
}

// A COMPLETE of a run that failed or was aborted changes nothing, in any
// order of arrival; between a FAIL and an ABORT the later one counts.
func aFailedRunStaysFailed(t *testing.T, s store.Store) {
	end := func(key string, sec, n int, typ lineage.Type) store.Record {
		u := run(n, typ)
		switch typ {
		case lineage.Complete:
			u.Rows = ptr(int64(7))
		case lineage.Fail:
			u.Error = "division by zero"
		}
		return rec(key, At(5, 9, 0, sec), "team-sales", spark, u, in, gold)
	}
	for i, order := range permutations([]store.Record{
		end("start", 0, 0, lineage.Start), end("fail", 10, 0, lineage.Fail), end("complete", 11, 0, lineage.Complete),
	}) {
		n := 70 + i
		for j := range order {
			u := *order[j].Run
			u.ID = RunID(n)
			order[j].Run, order[j].Key = &u, order[j].Key+RunID(n)
		}
		recordAll(t, s, order)
	}
	rs, err := s.Runs(ctx, Spark, 100)
	if err != nil || len(rs) != 6 {
		t.Fatalf("%d runs, want 6: %v", len(rs), err)
	}
	for _, r := range rs {
		equal(t, "a run that failed, then completed", r, store.Run{ID: r.ID, Job: Spark, Start: ptr(At(5, 9, 0, 0)), End: ptr(At(5, 9, 0, 10)),
			Outcome: store.Failed, Error: "division by zero"})
	}

	recordAll(t, s, []store.Record{
		end("f1", 20, 80, lineage.Fail), end("a1", 21, 80, lineage.Abort),
		end("a2", 21, 81, lineage.Abort), end("f2", 20, 81, lineage.Fail),
		end("c3", 20, 82, lineage.Complete), end("a3", 19, 82, lineage.Abort),
	})
	ended := map[string]store.Run{}
	rs, err = s.Runs(ctx, Spark, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		ended[r.ID] = r
	}
	for n, sec := range map[int]int{80: 21, 81: 21, 82: 19} {
		equal(t, "a run that was aborted", ended[RunID(n)], store.Run{ID: RunID(n), Job: Spark, End: ptr(At(5, 9, 0, sec)), Outcome: store.Aborted})
	}
}

// An event that gives no job type leaves the job's kind and integration
// as the latest event giving one set them, in any order of arrival. A job
// no event describes is a batch job.
func anEventWithoutAJobTypeKeepsTheKind(t *testing.T, s store.Store) {
	for i, order := range permutations([]store.Record{
		rec("batch", At(5, 9, 0, 0), "team-sales", spark, nil, nil, nil),
		rec("stream", At(5, 9, 1, 0), "team-sales", store.JobClaim{Kind: store.Stream, Integration: "FLINK"}, nil, nil, nil),
		rec("silent", At(5, 9, 2, 0), "team-sales", store.JobClaim{}, nil, nil, nil),
	}) {
		job := lineage.Ref{Namespace: "team-sales", Name: RunID(i)}
		for j := range order {
			claim := *order[j].Job
			claim.Ref = job
			order[j].Job, order[j].Key = &claim, order[j].Key+job.Name
		}
		recordAll(t, s, order)
	}
	recordAll(t, s, []store.Record{rec("alone", At(5, 9, 0, 0), "team-sales", store.JobClaim{Ref: Dash}, nil, nil, nil)})
	g, err := s.Graph(ctx)
	if err != nil || len(g.Jobs) != 7 {
		t.Fatalf("%d jobs, want 7: %v", len(g.Jobs), err)
	}
	for _, j := range g.Jobs {
		want := store.Job{Ref: j.Ref, Team: "team-sales", Kind: store.Stream, Integration: "FLINK", FirstSeen: At(5, 9, 0, 0), LastSeen: At(5, 9, 2, 0)}
		if j.Ref == Dash {
			want.Kind, want.Integration, want.LastSeen = store.Batch, "", At(5, 9, 0, 0)
		}
		facts := func(j store.Job) []any { return []any{j.Team, j.Kind, j.Integration, j.FirstSeen, j.LastSeen} }
		equal(t, j.String(), facts(j), facts(want))
	}
}

func aClaimedJobRefusesAnotherTeam(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	before := snap(t, s)
	r := Sales()[0]
	r.Key, r.Team, r.Time = "other", "team-sales", At(5, 2, 0, 0)
	r.Run = &store.RunUpdate{ID: RunID(98), Type: lineage.Start}
	if _, err := s.Record(ctx, r); !errors.Is(err, store.ErrClaimed) {
		t.Fatalf("err %v, want ErrClaimed", err)
	}
	// A recorded event sent again by another team is refused, not
	// answered as a duplicate.
	dup := Sales()[0]
	dup.Team = "team-elsewhere"
	if _, err := s.Record(ctx, dup); !errors.Is(err, store.ErrClaimed) {
		t.Fatalf("a duplicate from another team: err %v, want ErrClaimed", err)
	}
	equal(t, "after a refused claim", snap(t, s), before)
}

// under is a run of job with a parent, which is a run of parentJob.
func under(id int, typ lineage.Type, parent int, parentJob lineage.Ref) *store.RunUpdate {
	u := run(id, typ)
	u.Parent, u.ParentJob = RunID(parent), parentJob
	return u
}

// Two jobs each record run 1, and each run is the parent of runs of its own.
// The jobs without a name have a run 1 too, which a parent named without its
// job must not lead to.
func twoJobsEachRecordARunUnderOneID(t *testing.T, s store.Store) {
	job := func(name string) store.JobClaim {
		return store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: name}, Kind: store.Batch}
	}
	one, two, belowOne, belowTwo := job("one"), job("two"), job("below-one"), job("below-two")
	sameID, noJob, noName, noRun := job("same-id"), job("no-job"), job("no-name"), job("no-run")
	nameless, noJobAtAll := job(""), store.JobClaim{Kind: store.Batch}
	above := func(text string, nominal time.Time) *store.RunUpdate {
		u := run(1, lineage.Fail)
		u.Error, u.NominalStart = text, &nominal
		return u
	}
	n := 0
	send := func(claim store.JobClaim, day int, u *store.RunUpdate) {
		t.Helper()
		n++
		recordAll(t, s, []store.Record{rec(fmt.Sprintf("two-jobs-%d", n), At(day, 9, n, 0), "team-sales", claim, u, nil, nil)})
	}
	send(one, 9, above("one failed", At(9, 1, 0, 0)))
	send(two, 2, above("two failed", At(2, 2, 0, 0)))
	send(nameless, 9, above("the nameless failed", At(9, 3, 0, 0)))
	send(noJobAtAll, 9, above("nobody's failed", At(9, 4, 0, 0)))
	send(belowOne, 9, under(2, lineage.Fail, 1, one.Ref))
	send(belowTwo, 9, under(2, lineage.Fail, 1, two.Ref))
	send(sameID, 9, under(1, lineage.Fail, 1, one.Ref))
	send(noJob, 9, under(3, lineage.Fail, 1, lineage.Ref{}))
	send(noName, 9, under(3, lineage.Fail, 1, nameless.Ref))
	send(noRun, 9, under(3, lineage.Fail, 1, Dash))

	type said struct {
		ID, Own, Reason string
		ReasonJob       lineage.Ref
		Scheduled       *time.Time
		ScheduledJob    lineage.Ref
	}
	check := func(what string, want map[lineage.Ref]said) {
		t.Helper()
		all, err := s.AllJobRuns(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		for ref, w := range want {
			rs, err := s.Runs(ctx, ref, 10)
			if err != nil || len(rs) != 1 || rs[0].ID != w.ID || rs[0].Error != w.Own {
				t.Errorf("%s: runs of %s: %+v, %v", what, ref, rs, err)
			}
			h, err := s.Hops(ctx, []store.HopRef{jobHop(ref)}, 10)
			if err != nil {
				t.Fatal(err)
			}
			for from, rs := range map[string][]store.JobRun{"JobRuns": jobRuns(t, s, ref, 10), "AllJobRuns": all[ref], "Hops": h.Runs[ref]} {
				if len(rs) != 1 {
					t.Errorf("%s: %s of %s: %+v", what, from, ref, rs)
					continue
				}
				if want := map[bool]string{true: "team-sales"}[w.Reason != ""]; rs[0].ReasonTeam != want {
					t.Errorf("%s: %s of %s: a reason of team %q, want %q", what, from, ref, rs[0].ReasonTeam, want)
				}
				equal(t, what+": "+from+" of "+ref.String(), said{rs[0].ID, rs[0].Error, rs[0].Reason, rs[0].ReasonJob, rs[0].Scheduled, rs[0].ScheduledJob}, w)
			}
		}
	}
	want := map[lineage.Ref]said{
		one.Ref:        {RunID(1), "one failed", "one failed", one.Ref, ptr(At(9, 1, 0, 0)), one.Ref},
		two.Ref:        {RunID(1), "two failed", "two failed", two.Ref, ptr(At(2, 2, 0, 0)), two.Ref},
		nameless.Ref:   {RunID(1), "the nameless failed", "the nameless failed", nameless.Ref, ptr(At(9, 3, 0, 0)), nameless.Ref},
		noJobAtAll.Ref: {RunID(1), "nobody's failed", "nobody's failed", lineage.Ref{}, ptr(At(9, 4, 0, 0)), lineage.Ref{}},
		belowOne.Ref:   {RunID(2), "", "one failed", one.Ref, ptr(At(9, 1, 0, 0)), one.Ref},
		belowTwo.Ref:   {RunID(2), "", "two failed", two.Ref, ptr(At(2, 2, 0, 0)), two.Ref},
		sameID.Ref:     {RunID(1), "", "one failed", one.Ref, ptr(At(9, 1, 0, 0)), one.Ref},
		noJob.Ref:      {ID: RunID(3)},
		noName.Ref:     {ID: RunID(3)},
		noRun.Ref:      {ID: RunID(3)},
	}
	check("recorded", want)

	at := now(t, s)
	send(one, 9, run(1, lineage.Other))
	at = wantChanged(t, s, "the run of one", at, jobHop(one.Ref), jobHop(belowOne.Ref), jobHop(sameID.Ref))
	send(two, 2, run(1, lineage.Other))
	at = wantChanged(t, s, "the run of two", at, jobHop(two.Ref), jobHop(belowTwo.Ref))
	send(nameless, 9, run(1, lineage.Other))
	send(noJobAtAll, 9, run(1, lineage.Other))
	at = wantChanged(t, s, "the runs of jobs without a name", at, jobHop(nameless.Ref), jobHop(noJobAtAll.Ref))

	if p, err := s.Prune(ctx, At(5, 0, 0, 0).Add(store.RunRetention)); err != nil || p.Runs != 1 {
		t.Fatalf("pruned %+v, %v; want one run", p, err)
	}
	wantChanged(t, s, "the run of two deleted", at, jobHop(two.Ref), jobHop(belowTwo.Ref))
	delete(want, two.Ref)
	want[belowTwo.Ref] = said{ID: RunID(2)}
	check("pruned", want)
	if rs, err := s.Runs(ctx, two.Ref, 10); err != nil || len(rs) != 0 {
		t.Errorf("runs of two after pruning: %+v, %v", rs, err)
	}
}

// A parent is the run that has its ID, its job's namespace and its job's
// name, all three, at every step up and down, and an event changes the run
// that has all three.
func aRunIsFoundByItsWholeKey(t *testing.T, s store.Store) {
	job := func(namespace, name string) store.JobClaim {
		return store.JobClaim{Ref: lineage.Ref{Namespace: namespace, Name: name}, Kind: store.Batch}
	}
	// Run 7 of solo and run 5 of once are the next in the order of their keys
	// after the parents that are like them and are not recorded.
	solo, once := job("team-sales", "solo"), job("team-sales", "once")
	parents := map[string]struct {
		id  int
		job lineage.Ref
	}{
		"its own":           {7, solo.Ref},
		"another ID":        {4, once.Ref},
		"another namespace": {7, lineage.Ref{Namespace: "team-other", Name: "solo"}},
		"another name":      {7, lineage.Ref{Namespace: "team-sales", Name: "sol"}},
		"no job":            {7, lineage.Ref{}},
	}
	n := 0
	send := func(claim store.JobClaim, at time.Time, u *store.RunUpdate) {
		t.Helper()
		n++
		recordAll(t, s, []store.Record{rec(fmt.Sprintf("whole-key-%d", n), at, "team-sales", claim, u, nil, nil)})
	}
	failed := run(7, lineage.Fail)
	failed.Error, failed.NominalStart = "solo failed", ptr(At(9, 1, 0, 0))
	send(solo, At(9, 2, 0, 0), failed)
	failed = run(5, lineage.Fail)
	failed.Error, failed.NominalStart = "once failed", ptr(At(9, 1, 0, 0))
	send(once, At(9, 2, 0, 0), failed)
	// A job without a namespace or a name has a run 7 too, which a parent
	// named without its job must not lead to.
	failed = run(7, lineage.Fail)
	failed.Error, failed.NominalStart = "nobody's failed", ptr(At(9, 1, 0, 0))
	send(job("", ""), At(9, 2, 0, 0), failed)
	for name, p := range parents {
		send(job("below", name), At(9, 3, 0, 0), under(20, lineage.Fail, p.id, p.job))
		send(job("two below", name), At(9, 4, 0, 0), under(30, lineage.Fail, 20, lineage.Ref{Namespace: "below", Name: name}))
	}
	all, err := s.AllJobRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name := range parents {
		want := ""
		if name == "its own" {
			want = "solo failed"
		}
		for _, namespace := range []string{"below", "two below"} {
			ref := lineage.Ref{Namespace: namespace, Name: name}
			for from, rs := range map[string][]store.JobRun{"JobRuns": jobRuns(t, s, ref, 10), "AllJobRuns": all[ref]} {
				if len(rs) != 1 || rs[0].Reason != want || (rs[0].Scheduled != nil) != (want != "") {
					t.Errorf("%s of %s, whose parent has %s: %+v, want the reason %q", from, namespace, name, rs, want)
				}
			}
		}
	}

	at := now(t, s)
	send(solo, At(9, 2, 0, 0), run(7, lineage.Other))
	wantChanged(t, s, "solo's run", at, jobHop(solo.Ref), jobHop(lineage.Ref{Namespace: "below", Name: "its own"}),
		jobHop(lineage.Ref{Namespace: "two below", Name: "its own"}))

	// Runs 7 of three jobs, two by two with a namespace or a name in common.
	other, twin := job("team-other", "solo"), job("team-sales", "twin")
	for i, claim := range []store.JobClaim{other, twin, solo} {
		send(claim, At(9, 1, i, 0), run(7, lineage.Start))
	}
	for i, claim := range []store.JobClaim{other, twin, solo} {
		if rs, err := s.Runs(ctx, claim.Ref, 10); err != nil || len(rs) != 1 || rs[0].Start == nil || !rs[0].Start.Equal(At(9, 1, i, 0)) {
			t.Errorf("runs of %s: %+v, %v; want one started at %v", claim.Ref, rs, err, At(9, 1, i, 0))
		}
	}
}

// An event sent again under another key is kept as a second raw event, and
// changes no other row.
func aRepeatUnderAnotherKeyChangesNoRow(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	before := snap(t, s)
	again := Sales()
	for i := range again {
		again[i].Key += " again"
	}
	if n := recordAll(t, s, again); n != len(before.Events) {
		t.Fatalf("%d events recorded again, want %d", n, len(before.Events))
	}
	after := snap(t, s)
	equal(t, "raw events", len(after.Events), 2*len(before.Events))
	equal(t, "the graph", after.Graph, before.Graph)
	equal(t, "the runs", after.Runs, before.Runs)
}

func pruneRemovesWhatIsPastRetention(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	// Fifteen days after the last receipt every raw event is past
	// retention; nothing else is.
	p, err := s.Prune(ctx, At(4, 8, 30, 1).Add(15*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "pruned at 15 days", p, store.Pruned{Events: 10})
	sn := snap(t, s)
	if len(sn.Events) != 0 || len(sn.Graph.Jobs) != 3 || len(sn.Runs[Spark.String()]) != 3 {
		t.Fatalf("after 15 days: %d events, %d jobs, %d daily runs", len(sn.Events), len(sn.Graph.Jobs), len(sn.Runs[Spark.String()]))
	}
	// A year after the 3rd at 12:00: R2 (ended the 2nd) and R3 (ended the
	// 3rd at 02:09:30) and R1 (started the 1st, never ended) are gone; the
	// stream job's two edges, last seen the 3rd at 12:00, are not yet.
	p, err = s.Prune(ctx, At(3, 12, 0, 0).Add(store.RunRetention))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "pruned at a year", p, store.Pruned{Runs: 3})
	// A year after the 4th at 08:30:01, everything is gone.
	p, err = s.Prune(ctx, At(4, 8, 30, 1).Add(store.RunRetention))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "pruned at a year and a day", p, store.Pruned{Runs: 2, Edges: 5, Jobs: 3, Datasets: 3})
	sn = snap(t, s)
	if len(sn.Graph.Datasets)+len(sn.Graph.Jobs)+len(sn.Graph.Edges) != 0 {
		t.Fatalf("left after pruning everything: %+v", sn.Graph)
	}
}

func runsAreNewestFirstAndLimited(t *testing.T, s store.Store) {
	recordAll(t, s, Sales())
	rs, err := s.Runs(ctx, Spark, 2)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "two newest daily runs", rs, wantSparkRuns[:2])
	rs, err = s.Runs(ctx, lineage.Ref{Namespace: "team-sales", Name: "nothing"}, 5)
	if err != nil || len(rs) != 0 {
		t.Fatalf("runs of an unknown job: %v, %v", rs, err)
	}
}

var (
	dagJob    = store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: "daily_revenue"}, Kind: store.Batch, Integration: "AIRFLOW"}
	taskJob   = store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: "daily_revenue.compute"}, Kind: store.Batch, Integration: "AIRFLOW"}
	appendJob = store.JobClaim{Ref: lineage.Ref{Namespace: "team-sales", Name: "daily_revenue.append"}, Kind: store.Batch, Integration: "SPARK"}
)

// night records one night as Airflow and Spark send it: the DAG's run n0,
// its task's n1, the Spark application's n2, which has the DAG's job, and
// the append's n3. The append and what Airflow runs end as outcome; the
// application always completes.
func night(t *testing.T, s store.Store, n, day int, outcome lineage.Type) {
	t.Helper()
	send := func(job store.JobClaim, id, parent int, typ lineage.Type, at time.Time, change func(*store.RunUpdate)) {
		u := run(id, typ)
		if parent != 0 {
			// The task's run ends in 1; the other parents are runs of the DAG's job.
			u.Parent, u.ParentJob = RunID(parent), dagJob.Ref
			if parent%10 == 1 {
				u.ParentJob = taskJob.Ref
			}
		}
		if change != nil {
			change(u)
		}
		recordAll(t, s, []store.Record{rec(RunID(id)+string(typ), at, "team-sales", job, u, nil, nil)})
	}
	dag, task, app, write := n*10, n*10+1, n*10+2, n*10+3
	scheduled := func(u *store.RunUpdate) { u.NominalStart = ptr(At(day, 2, 0, 0)) }
	failed := func(text string) func(*store.RunUpdate) {
		return func(u *store.RunUpdate) {
			if typ := u.Type; typ == lineage.Fail {
				u.Error = text
			}
		}
	}
	send(dagJob, dag, 0, lineage.Start, At(day, 2, 0, 5), scheduled)
	send(taskJob, task, dag, lineage.Start, At(day, 2, 0, 10), nil)
	send(dagJob, app, task, lineage.Start, At(day, 2, 0, 20), nil)
	send(appendJob, write, app, lineage.Start, At(day, 2, 1, 0), nil)
	send(appendJob, write, app, outcome, At(day, 2, 9, 0), nil)
	send(dagJob, app, task, lineage.Complete, At(day, 2, 9, 30), nil)
	send(taskJob, task, dag, outcome, At(day, 2, 9, 40), failed("spark-submit failed"))
	send(dagJob, dag, 0, outcome, At(day, 2, 9, 50), failed("task_failure"))
}

func jobRuns(t *testing.T, s store.Store, job lineage.Ref, limit int) []store.JobRun {
	t.Helper()
	rs, err := s.JobRuns(ctx, job, limit)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func aPartOfARunOfTheSameJobIsLeftOut(t *testing.T, s store.Store) {
	night(t, s, 1, 2, lineage.Complete)
	night(t, s, 2, 3, lineage.Fail)
	// The application started last and completed; the DAG's run decides.
	all, err := s.Runs(ctx, dagJob.Ref, 10)
	if err != nil || len(all) != 4 || all[0].ID != RunID(22) || all[0].Outcome != store.Completed {
		t.Fatalf("every run: %v %+v", err, all)
	}
	got := jobRuns(t, s, dagJob.Ref, 10)
	if len(got) != 2 || got[0].ID != RunID(20) || got[0].Outcome != store.Failed || got[1].ID != RunID(10) || got[1].Outcome != store.Completed {
		t.Fatalf("outermost runs: %+v", got)
	}
	// The limit counts outermost runs only.
	if got := jobRuns(t, s, dagJob.Ref, 1); len(got) != 1 || got[0].ID != RunID(20) {
		t.Fatalf("one outermost run: %+v", got)
	}
	if got := jobRuns(t, s, lineage.Ref{Namespace: "team-sales", Name: "nothing"}, 10); got == nil || len(got) != 0 {
		t.Fatalf("a job without runs: %#v, want an empty list", got)
	}
}

func aRunTakesItsScheduleAndReasonFromAbove(t *testing.T, s store.Store) {
	night(t, s, 1, 2, lineage.Complete)
	night(t, s, 2, 3, lineage.Fail)
	got := jobRuns(t, s, appendJob.Ref, 10)
	if len(got) != 2 {
		t.Fatalf("%d runs of the append", len(got))
	}
	// The nearest error above is the task's, not the DAG's.
	equal(t, "the failed append's schedule", got[0].Scheduled, ptr(At(3, 2, 0, 0)))
	equal(t, "the job that gave the schedule", got[0].ScheduledJob, dagJob.Ref)
	equal(t, "the failed append's own schedule", got[0].NominalStart, (*time.Time)(nil))
	equal(t, "the failed append's reason", got[0].Reason, "spark-submit failed")
	equal(t, "the failed append's own error", got[0].Error, "")
	equal(t, "the job that gave the reason", got[0].ReasonJob, taskJob.Ref)
	equal(t, "the first append's schedule", got[1].Scheduled, ptr(At(2, 2, 0, 0)))
	equal(t, "the first append's reason", got[1].Reason, "")
	equal(t, "the job that gave no reason", got[1].ReasonJob, lineage.Ref{})
	// A job that completed under the failed task has no reason.
	create := spark
	create.Name = "daily_revenue.create"
	u := under(24, lineage.Complete, 22, dagJob.Ref)
	recordAll(t, s, []store.Record{rec("create", At(3, 2, 0, 50), "team-sales", create, u, nil, nil)})
	if got := jobRuns(t, s, create.Ref, 1); len(got) != 1 || got[0].Reason != "" || got[0].Scheduled == nil {
		t.Fatalf("the completed create: %+v", got)
	}
	dag := jobRuns(t, s, dagJob.Ref, 1)[0]
	equal(t, "the job of the DAG's own schedule", dag.ScheduledJob, dagJob.Ref)
	equal(t, "the DAG's own reason", dag.Reason, "task_failure")
	equal(t, "the job of the DAG's own reason", dag.ReasonJob, dagJob.Ref)
	// The reason's team is that of the job it comes from.
	theirs := store.JobClaim{Ref: lineage.Ref{Namespace: "team-other", Name: "below"}, Kind: store.Batch}
	recordAll(t, s, []store.Record{rec("theirs", At(3, 2, 0, 50), "team-other", theirs, under(25, lineage.Fail, 22, dagJob.Ref), nil, nil)})
	h, err := s.Hops(ctx, []store.HopRef{jobHop(theirs.Ref)}, 1)
	if err != nil || len(h.Runs[theirs.Ref]) != 1 {
		t.Fatalf("their runs: %+v, %v", h.Runs, err)
	}
	for _, r := range []store.JobRun{jobRuns(t, s, theirs.Ref, 1)[0], h.Runs[theirs.Ref][0]} {
		if r.Reason == "" || r.ReasonTeam != "team-sales" {
			t.Errorf("a reason %q of %q, want one of team-sales", r.Reason, r.ReasonTeam)
		}
	}
	equal(t, "the teams of the reasons", []string{got[0].ReasonTeam, got[1].ReasonTeam, dag.ReasonTeam}, []string{"team-sales", "", "team-sales"})
}

func aParentThatNamesNoRunEndsTheClimb(t *testing.T, s store.Store) {
	for i, parent := range []string{"", RunID(99), "not-a-run", RunID(3)} {
		u := run(i, lineage.Start)
		u.Parent, u.ParentJob = parent, Spark
		recordAll(t, s, []store.Record{rec(RunID(i), At(2, i, 0, 0), "team-sales", spark, u, nil, nil)})
	}
	// Run 3 names itself as its parent.
	if got := jobRuns(t, s, Spark, 10); len(got) != 4 {
		t.Fatalf("%d runs, want 4: %+v", len(got), got)
	}
}

// AllJobRuns answers what JobRuns answers for each job, including a job
// whose newest runs are all parts of an older run, parents that name no run
// or name one in another spelling, and runs that share a start, have only
// an end, or have neither.
func everyJobsRunsAreReadAtOnce(t *testing.T, s store.Store) {
	night(t, s, 1, 2, lineage.Complete)
	night(t, s, 2, 3, lineage.Fail)
	night(t, s, 3, 4, lineage.Complete)
	parts := spark
	parts.Name = "daily_revenue.parts"
	for i := range 6 {
		u := run(40+i, lineage.Start)
		if i > 0 {
			u.Parent, u.ParentJob = RunID(40), parts.Ref
		}
		recordAll(t, s, []store.Record{rec(RunID(40+i), At(5, 2, i, 0), "team-sales", parts, u, nil, nil)})
	}
	odd := spark
	odd.Name = "daily_revenue.odd"
	for i, parent := range []string{"", "not-a-run", RunID(50), "{" + RunID(50) + "}", strings.ToUpper(RunID(50)),
		strings.ReplaceAll(RunID(50), "-", "")} {
		u := run(50+i, lineage.Start)
		u.Parent, u.ParentJob = parent, odd.Ref
		recordAll(t, s, []store.Record{rec(RunID(50+i), At(6, 2, i, 0), "team-sales", odd, u, nil, nil)})
	}
	tied := spark
	tied.Name = "daily_revenue.tied"
	for i, typ := range []lineage.Type{lineage.Running, lineage.Start, lineage.Complete, lineage.Start, lineage.Running, lineage.Start} {
		at := At(7, 2, 0, 0)
		if i == 5 {
			at = At(7, 1, 0, 0)
		}
		recordAll(t, s, []store.Record{rec(RunID(60+i), at, "team-sales", tied, run(60+i, typ), nil, nil)})
	}
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{1, 2, 3, 10} {
		all, err := s.AllJobRuns(ctx, limit)
		if err != nil {
			t.Fatal(err)
		}
		var some int
		for _, j := range g.Jobs {
			want := jobRuns(t, s, j.Ref, limit)
			if len(want) == 0 {
				want = nil
			}
			some += len(want)
			equal(t, fmt.Sprintf("%s's %d runs", j.Name, limit), all[j.Ref], want)
		}
		if some == 0 || len(all) == 0 {
			t.Fatalf("limit %d: no runs read", limit)
		}
	}
	var order []string
	for _, r := range jobRuns(t, s, tied.Ref, 10) {
		order = append(order, r.ID)
	}
	equal(t, "tied runs", order, []string{RunID(63), RunID(62), RunID(61), RunID(65), RunID(64), RunID(60)})
	// The newest five runs of parts are parts of the first.
	if got := jobRuns(t, s, parts.Ref, 1); len(got) != 1 || got[0].ID != RunID(40) {
		t.Fatalf("parts: %+v", got)
	}
}

// The ID an engine gave a run, whatever its characters, comes back from every
// read of the run, and an end that does not repeat it keeps it.
func aRunKeepsTheIDOfAnyEngine(t *testing.T, s store.Store) {
	for i, id := range []string{
		store.EngineID("SPARK", "app-20261016021402-0007"), store.EngineID("AIRFLOW", "scheduled__2026-12-13T00:00:00+00:00"),
		store.EngineID("AIRFLOW", `by hand/"é" %2F\`), store.EngineID("TRINO", "20261215_160357_00004_izzmi"), FlinkJobID,
	} {
		job := lineage.Ref{Namespace: "team-ingest", Name: fmt.Sprint("job-", i)}
		at := At(5, 10, i, 0)
		end := at.Add(time.Second)
		recordAll(t, s, []store.Record{
			rec(fmt.Sprint(i, "a"), at, "team-ingest", store.JobClaim{Ref: job, Kind: store.Batch}, &store.RunUpdate{ID: RunID(1), Type: lineage.Start, EngineID: id}, nil, in),
			rec(fmt.Sprint(i, "b"), end, "team-ingest", store.JobClaim{Ref: job, Kind: store.Batch}, &store.RunUpdate{ID: RunID(1), Type: lineage.Complete}, nil, in),
		})
		want := store.Run{ID: RunID(1), Job: job, Start: &at, End: &end, Outcome: store.Completed, EngineID: id}
		runs, err := s.Runs(ctx, job, 10)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "runs", runs, []store.Run{want})
		equal(t, "outermost runs", jobRuns(t, s, job, 10), []store.JobRun{{Run: want}})
		all, err := s.AllJobRuns(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "the runs of every job", all[job], []store.JobRun{{Run: want}})
		hops, err := s.Hops(ctx, []store.HopRef{{Kind: store.JobHop, Ref: job}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "a hop's runs", hops.Runs[job], []store.JobRun{{Run: want}})
	}
}

// A run's engine ID comes from the latest event carrying one, whatever the
// order of arrival; an event without one changes nothing.
func aRunKeepsTheLatestEngineID(t *testing.T, s store.Store) {
	ev := func(key string, at time.Time, id string) store.Record {
		return rec(key, at, "team-ingest", flink, &store.RunUpdate{ID: RunID(1), Type: lineage.Running, EngineID: id}, nil, in)
	}
	recordAll(t, s, []store.Record{
		ev("b", At(5, 10, 0, 0), "bbbb"),
		ev("a", At(5, 9, 0, 0), "aaaa"),
		ev("c", At(5, 11, 0, 0), ""),
	})
	runs, err := s.Runs(ctx, Flink, 10)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "runs", runs, []store.Run{{ID: RunID(1), Job: Flink, EngineID: "bbbb"}})
	equal(t, "outermost runs", jobRuns(t, s, Flink, 10), []store.JobRun{{Run: store.Run{ID: RunID(1), Job: Flink, EngineID: "bbbb"}}})
}
