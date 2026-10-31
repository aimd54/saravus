// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
			{ID: "box", Role: RoleCollapsed, Kind: KindTeam, KindLabel: "OTHER TEAM", Name: "team-ingest", Team: "team-ingest"},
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
		{"cause is itself", "at-risk cause", func(j *Journey) { j.Hops[2].AtRisk.Cause = "tbl" }},
		{"cause absent", "at-risk cause", func(j *Journey) { j.Hops[2].AtRisk.Cause = "gone" }},
		{"edge to nowhere", "edge", func(j *Journey) { j.Edges[0].To = "gone" }},
		{"duplicate edge", "edge", func(j *Journey) { j.Edges = append(j.Edges, j.Edges[0]) }},
		{"unknown flow", "flow", func(j *Journey) { j.Edges[0].Flow = "dripping" }},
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
