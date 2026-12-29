// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

func TestEvidenceOfAFailure(t *testing.T) {
	end := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC)
	for reason, want := range map[string]string{"": "run r failed", " \n": "run r failed: ", "disk full\n": "run r failed: disk full"} {
		run := store.JobRun{Run: store.Run{ID: "r", End: &end, Outcome: store.Failed}, Reason: reason}
		got := runEvidence(health.Defaults().NewJob("job", store.Batch, []store.JobRun{run}).Facts.Newest)
		if len(got) != 1 || got[0].Summary != want {
			t.Errorf("an error of %q gives %+v, want %q", reason, got, want)
		}
	}
}

// A hidden job is called by its team alone, wherever a link is named.
func TestCalled(t *testing.T) {
	job := lineage.Ref{Namespace: "a", Name: "load"}
	for _, tc := range []struct {
		link graph.Link
		want string
	}{
		{graph.Link{Edge: store.Edge{Job: job}, Team: "team-a", Full: true}, "load"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: "team-b"}, "a job of team-b"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: owner.Unowned}, "a job no team owns"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: owner.Unowned, Full: true}, "load"},
	} {
		if got := called(tc.link); got != tc.want {
			t.Errorf("%+v is called %q, want %q", tc.link, got, tc.want)
		}
	}
}

// answered is a Live that has something to say of everything.
type answered struct{}

func (answered) Stream(context.Context, view.Credential, string, string) (health.StreamAnswers, []journey.Number) {
	return health.StreamAnswers{Alerts: health.Answer{Asked: true, Series: []health.Series{{Name: "Down"}}}}, []journey.Number{{Label: "lag", Value: "7"}}
}

func (answered) Lag(context.Context, view.Credential, string, string) health.Answer {
	return health.Answer{Asked: true, Series: []health.Series{{Value: 9}}}
}

func (answered) Table(context.Context, view.Credential, lineage.Ref) health.Snapshots {
	return health.Snapshots{Asked: true, Err: errors.New("the catalog is down")}
}

// teams is a store that knows only who owns what.
type teams struct {
	store.Store
	of map[store.HopRef]string
}

func (t teams) Teams(context.Context, []store.HopRef) (map[store.HopRef]string, error) {
	return t.of, nil
}

// Live answers go into a drawing of their own: the one they were asked
// about, and a journey made of it, say what they did.
func TestLiveAnswersLeaveTheDrawingAsItWas(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	stream, topic, table := lineage.Ref{Namespace: "a", Name: "pump"}, lineage.Ref{Namespace: "kafka://k", Name: "topic"}, lineage.Ref{Namespace: "iceberg://l", Name: "table"}
	started, rows := now.Add(-time.Hour), int64(3)
	refs := []store.HopRef{{Kind: store.JobHop, Ref: stream}, {Kind: store.DatasetHop, Ref: topic}, {Kind: store.DatasetHop, Ref: table}}
	g := graph.New(health.Defaults())
	g.Apply(refs, store.Hops{
		Graph: store.Graph{
			Datasets: []store.Dataset{{Ref: topic, Team: "a", Topic: true, FirstSeen: started}, {Ref: table, Team: "a", FirstSeen: started}},
			Jobs:     []store.Job{{Ref: stream, Team: "a", Kind: store.Stream, FirstSeen: started, LastSeen: now}},
			Edges: []store.Edge{{Job: stream, Dataset: topic, Access: store.Reads, FirstSeen: started, LastSeen: now},
				{Job: stream, Dataset: table, Access: store.Writes, FirstSeen: started, LastSeen: now}},
		},
		Runs: map[lineage.Ref][]store.JobRun{stream: {{Run: store.Run{ID: "r", Job: stream, Start: &started, Rows: &rows}}}},
	})
	s := New(teams{of: map[store.HopRef]string{refs[0]: "a", refs[1]: "a", refs[2]: "a"}}, health.Defaults(), time.Hour, func() time.Time { return now }).Reading(answered{}, time.Second)
	q := graph.Query{Viewer: view.Everything(), Now: now, Root: JobID(stream), Direction: journey.Both, Depth: 3}
	d, err := g.Around(q)
	if err != nil {
		t.Fatal(err)
	}
	drawn := s.draw(d, now)
	text := func(j journey.Journey) string {
		b, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	made := s.journey(q, drawn)
	before := text(made)
	var live [2]string
	for i := range live {
		live[i] = text(s.journey(q, s.read(context.Background(), q.Viewer, now, drawn)))
	}
	if got := text(made); got != before {
		t.Errorf("the journey made before the answers:\n got %s\nwant %s", got, before)
	}
	if got := text(s.journey(q, drawn)); got != before {
		t.Errorf("a journey made of the drawing afterwards:\n got %s\nwant %s", got, before)
	}
	if live[0] == before || live[0] != live[1] || strings.Count(live[0], `"lag"`) != 1 {
		t.Errorf("read twice:\n %s\n %s", live[0], live[1])
	}
}

// A table goes to another team, and loses its edge, between two reads of one
// turn. The older one's edge must not show it to its old reader's team.
func TestReadsOfTwoMomentsAreJoinedOnTheTeamsBothGive(t *testing.T) {
	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	reader, table := store.HopRef{Kind: store.JobHop, Ref: lineage.Ref{Namespace: "a", Name: "reader"}}, store.HopRef{Kind: store.DatasetHop, Ref: lineage.Ref{Name: "table"}}
	other := store.HopRef{Kind: store.JobHop, Ref: lineage.Ref{Namespace: "b", Name: "other"}}
	job := func(r store.HopRef, team string) store.Job {
		return store.Job{Ref: r.Ref, Team: team, Kind: store.Batch, FirstSeen: at, LastSeen: at}
	}
	edge := func(j store.HopRef) store.Edge {
		return store.Edge{Job: j.Ref, Dataset: table.Ref, Access: store.Reads, FirstSeen: at, LastSeen: at}
	}
	before := store.Hops{Graph: store.Graph{Jobs: []store.Job{job(reader, "a")}, Edges: []store.Edge{edge(reader)}},
		Teams: map[store.HopRef]string{reader: "a", table: "a"}}
	after := store.Hops{Graph: store.Graph{Datasets: []store.Dataset{{Ref: table.Ref, Team: "b", FirstSeen: at, LastSeen: at}},
		Jobs: []store.Job{job(other, "b")}, Edges: []store.Edge{edge(other)}}, Teams: map[store.HopRef]string{other: "b", table: "b"}}
	for _, answers := range [][]store.Hops{{before, after}, {after, before}} {
		g := graph.New(health.Defaults())
		g.Apply([]store.HopRef{reader, table, other}, merge(answers))
		if _, err := g.Hop(view.Viewer{Teams: []string{"a"}}, at, at, graph.ID(table)); !errors.Is(err, journey.ErrNotFound) {
			t.Errorf("its old team sees the table: %v", err)
		}
	}
}
