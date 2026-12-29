// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"strings"
	"testing"
	"time"
)

func valid() Journey {
	return Journey{
		Root: "dash", Direction: Upstream, Depth: 3,
		ObservedAt: time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC),
		Hops: []Hop{
			{ID: "box", Role: RoleCollapsed, Kind: KindTeam, KindLabel: "OTHER TEAM", Name: "team-ingest", Team: "team-ingest", Box: &Box{Side: Upstream}},
			{ID: "job", Role: RoleJob, Kind: KindBatch, KindLabel: "SPARK", Name: "daily", Team: "team-sales", State: StateFailed},
			{ID: "tbl", Role: RoleDataset, Kind: KindTable, KindLabel: "ICEBERG TABLE", Name: "gold.revenue", Team: "team-sales", State: StateLate, AtRisk: &AtRisk{Cause: "job"}},
			{ID: "dash", Role: RoleDashboard, Kind: KindDashboard, KindLabel: "DASHBOARD", Name: "Daily revenue", Team: "team-sales", State: StateOK, AtRisk: &AtRisk{Cause: ""}},
		},
		Edges: []Edge{
			{ID: "box>job", From: "box", To: "job", Flow: FlowIdle},
			{ID: "job>tbl", From: "job", To: "tbl", Flow: FlowMissing},
			{ID: "tbl>dash", From: "tbl", To: "dash", Flow: FlowFlowing},
		},
	}
}

func TestValidAccepted(t *testing.T) {
	if err := Validate(valid()); err != nil {
		t.Fatalf("a valid journey was refused: %v", err)
	}
}

func TestDefectsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*Journey)
	}{
		{"unknown direction", "direction", func(j *Journey) { j.Direction = "sideways" }},
		{"depth zero", "depth", func(j *Journey) { j.Depth = 0 }},
		{"root missing", "root", func(j *Journey) { j.Root = "nowhere" }},
		{"duplicate hop", "twice", func(j *Journey) { j.Hops = append(j.Hops, j.Hops[1]) }},
		{"empty id", "without an id", func(j *Journey) { j.Hops[1].ID = "" }},
		{"kind against role", "does not fit", func(j *Journey) { j.Hops[1].Kind = KindTable }},
		{"no state", "state", func(j *Journey) { j.Hops[2].State = "" }},
		{"unknown state", "state", func(j *Journey) { j.Hops[2].State = "green" }},
		{"no team", "team", func(j *Journey) { j.Hops[2].Team = "" }},
		{"collapsed with a state", "only its team", func(j *Journey) { j.Hops[0].State = StateOK }},
		{"collapsed with a count", "only its team", func(j *Journey) { j.Hops[0].Beyond = &Beyond{Upstream: 4} }},
		{"collapsed with a figure", "only its team", func(j *Journey) { j.Hops[0].Figure = &Figure{Text: "3 jobs"} }},
		{"collapsed naming a hop", "names only", func(j *Journey) { j.Hops[0].Name = "ingest-orders-job" }},
		{"cause is itself", "at-risk cause is the hop itself", func(j *Journey) { j.Hops[2].AtRisk.Cause = "tbl" }},
		{"cause absent", "at-risk cause", func(j *Journey) { j.Hops[2].AtRisk.Cause = "gone" }},
		{"edge to nowhere", "edge", func(j *Journey) { j.Edges[0].To = "gone" }},
		{"duplicate edge", "edge", func(j *Journey) { j.Edges = append(j.Edges, j.Edges[0]) }},
		{"unknown flow", "flow", func(j *Journey) { j.Edges[0].Flow = "dripping" }},
		{"no name", "has no name", func(j *Journey) { j.Hops[2].Name = "" }},
		{"edge from nowhere", "outside the journey", func(j *Journey) { j.Edges[0].From = "gone" }},
		{"edge without an id", "empty or appears twice", func(j *Journey) { j.Edges[0].ID = "" }},
		{"collapsed with evidence", "only its team", func(j *Journey) { j.Hops[0].Evidence = []Evidence{{Source: "metrics", Summary: "late"}} }},
		{"collapsed at risk", "only its team", func(j *Journey) { j.Hops[0].AtRisk = &AtRisk{Cause: "job"} }},
		{"collapsed with a detail", "only its team", func(j *Journey) { j.Hops[0].Detail = &Detail{Status: "failed"} }},
		{"collapsed without a side", "upstream or downstream", func(j *Journey) { j.Hops[0].Box = nil }},
		{"collapsed on both sides", "upstream or downstream", func(j *Journey) { j.Hops[0].Box.Side = Both }},
		{"a card with a side", "only a collapsed box", func(j *Journey) { j.Hops[1].Box = &Box{Side: Upstream} }},
		{"null edges", "not null", func(j *Journey) { j.Edges = nil }},
		{"null hops", "not null", func(j *Journey) { j.Hops = nil }},
		{"a run without a state", "run 1: state", func(j *Journey) {
			j.Hops[1].Detail = &Detail{Status: "failed", Runs: []Run{{State: StateOK}, {}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := valid()
			tc.edit(&j)
			err := Validate(j)
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func validSummaries() Summaries {
	return Summaries{
		ObservedAt: time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC),
		Journeys: []Summary{
			{ID: "dash", Role: RoleDashboard, Kind: KindDashboard, KindLabel: "DASHBOARD", Name: "Daily revenue", Team: "team-sales", State: StateOK, AtRisk: &AtRisk{Cause: "job"}},
			{ID: "tbl", Role: RoleDataset, Kind: KindTable, KindLabel: "ICEBERG TABLE", Name: "gold.revenue", Team: "team-sales", State: StateLate},
		},
	}
}

func TestValidSummariesAccepted(t *testing.T) {
	if err := ValidateSummaries(validSummaries()); err != nil {
		t.Fatalf("valid summaries were refused: %v", err)
	}
	if err := ValidateSummaries(Summaries{Journeys: []Summary{}}); err != nil {
		t.Fatalf("an empty list was refused: %v", err)
	}
}

func TestSummaryDefectsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*Summaries)
	}{
		{"empty id", "without an id", func(s *Summaries) { s.Journeys[0].ID = "" }},
		{"duplicate id", "appears twice", func(s *Summaries) { s.Journeys[1].ID = "dash" }},
		{"no role", "does not fit", func(s *Summaries) { s.Journeys[0].Role = "" }},
		{"kind against role", "does not fit", func(s *Summaries) { s.Journeys[1].Kind = KindDashboard }},
		{"no name", "has no name", func(s *Summaries) { s.Journeys[0].Name = "" }},
		{"no team", "has no team", func(s *Summaries) { s.Journeys[1].Team = "" }},
		{"no state", "state", func(s *Summaries) { s.Journeys[1].State = "" }},
		{"unknown state", "state", func(s *Summaries) { s.Journeys[1].State = "green" }},
		{"cause is itself", "at-risk cause is the hop itself", func(s *Summaries) { s.Journeys[0].AtRisk.Cause = "dash" }},
		{"null journeys", "not null", func(s *Summaries) { s.Journeys = nil }},
		{"a job", "not listed", func(s *Summaries) { s.Journeys[1].Role, s.Journeys[1].Kind = RoleJob, KindBatch }},
		{"a collapsed box", "not listed", func(s *Summaries) {
			s.Journeys[1] = Summary{ID: "box", Role: RoleCollapsed, Kind: KindTeam, KindLabel: "OTHER TEAM", Name: "team-ingest", Team: "team-ingest"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := validSummaries()
			tc.edit(&s)
			err := ValidateSummaries(s)
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func validHistory() History {
	return History{
		Hop:        Hop{ID: "job", Role: RoleJob, Kind: KindBatch, KindLabel: "SPARK", Name: "daily", Team: "team-sales", State: StateFailed},
		ObservedAt: time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC),
		Runs:       []HistoryRun{{ID: "r1", State: StateFailed}},
	}
}

func TestValidHistoryAccepted(t *testing.T) {
	if err := ValidateHistory(validHistory()); err != nil {
		t.Fatalf("a valid history was refused: %v", err)
	}
}

func TestHistoryDefectsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*History)
	}{
		{"hop without an id", "without a hop id", func(h *History) { h.Hop.ID = "" }},
		{"kind against role", "does not fit", func(h *History) { h.Hop.Kind = KindTable }},
		{"no team", "has no team", func(h *History) { h.Hop.Team = "" }},
		{"no state", "state", func(h *History) { h.Hop.State = "" }},
		{"no name", "has no name", func(h *History) { h.Hop.Name = "" }},
		{"null runs", "not null", func(h *History) { h.Runs = nil }},
		{"a run without an id", "run 0 has no id", func(h *History) { h.Runs[0].ID = "" }},
		{"a run without a state", "run r1: state", func(h *History) { h.Runs[0].State = "" }},
		{"a detail run without a state", "run 0: state", func(h *History) { h.Hop.Detail = &Detail{Status: "failed", Runs: []Run{{}}} }},
		{"cause is itself", "at-risk cause is the hop itself", func(h *History) { h.Hop.AtRisk = &AtRisk{Cause: "job"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := validHistory()
			tc.edit(&h)
			err := ValidateHistory(h)
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}
