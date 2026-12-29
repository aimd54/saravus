// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// degraded is a journey whose evidence is partly unavailable: grey hops say
// why, and a known failure stays as a dated observation instead of
// vanishing when the metrics that would confirm it are missing.
func degraded(now time.Time) ([]journey.Hop, []journey.Edge) {
	const team = "team-care"
	monday := now.Add(-50 * time.Hour)
	hops := []journey.Hop{
		with(topic("support-ticket-events", "support.ticket_events", team), journey.StateUnknown, fig("no metrics"),
			brief("No metrics: the metrics query timed out", nil, []string{"churn-weekly"}),
			seen("metrics", now, "metrics unavailable: the query timed out after 10 s")),
		with(batch("churn-weekly", "churn-weekly", team, "SPARK · AIRFLOW"), journey.StateFailed, fig("failed Mon 03:12"),
			&journey.Detail{
				Status: "Failed on Monday at 03:12; no newer run is known",
				Reason: "AnalysisException: [TABLE_OR_VIEW_NOT_FOUND] support.ticket_events_v1",
				Runs:   runs14(journey.StateFailed), Cadence: "weekly, Mondays 03:00 (learned from 9 runs)",
				Numbers: []journey.Number{num("duration", "1 min 4 s"), num("rows written", "0"), num("next scheduled", "Mon 03:00"),
					{Label: "run id", Value: "app-20261012030801-0002", Machine: true}},
				Inputs: []string{"support.ticket_events"}, Outputs: []string{"gold.churn_weekly"},
			},
			seen("runs", monday, "the last known run failed"),
			seen("metrics", now, "metrics unavailable: the query timed out after 10 s")),
		risk(with(table("gold-churn-weekly", "gold.churn_weekly", team), journey.StateUnknown, fig("catalog unavailable"),
			brief("Unknown: the catalog did not answer", []string{"churn-weekly"}, []string{"Weekly churn"}),
			seen("catalog", now, "catalog unavailable: connection refused")), "churn-weekly"),
		risk(with(dashboard("weekly-churn", "Weekly churn", team), journey.StateFailed, since("query failed", now, 12*time.Minute),
			brief("A chart query failed 12 min ago", []string{"gold.churn_weekly"}, nil),
			seen("superset", now.Add(-12*time.Minute), "a chart query failed"),
			seen("superset", now.Add(-3*time.Minute), "viewed")), "churn-weekly"),
	}
	edges := []journey.Edge{
		edge("support-ticket-events", "churn-weekly", journey.FlowIdle),
		edge("churn-weekly", "gold-churn-weekly", journey.FlowIdle),
		edge("gold-churn-weekly", "weekly-churn", journey.FlowIdle),
	}
	return hops, edges
}

// lone is a table no sender has reported lineage for yet.
func lone() ([]journey.Hop, []journey.Edge) {
	return []journey.Hop{with(table("finance-margin-adjustments", "finance.margin_adjustments", "team-finance"),
		journey.StateUnknown, fig("no lineage yet"), brief("No lineage has been reported for this table yet", nil, nil))}, nil
}
