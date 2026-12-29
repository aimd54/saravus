// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/view"
)

// crossing is a journey as team-logistics sees it: another team's job sits
// between two of their own tables, so opening its box shows the first of
// them, and a job no team owns, with nothing behind it, writes their report.
func crossing(now time.Time) ([]journey.Hop, []journey.Edge) {
	const team = "team-logistics"
	hops := []journey.Hop{
		with(topic("logistics-scans", "logistics.scans", team), journey.StateOK, fig("lag 40"),
			brief("Consumed by scans-ingest, lag within its usual range", nil, []string{"scans-ingest"}, num("lag", "40 records")),
			seen("metrics", now, "consumer lag 40 records")),
		with(stream("scans-ingest", "scans-ingest", team), journey.StateOK, fig("ckpt 6 s"),
			brief("Running; last checkpoint 6 s ago", []string{"logistics.scans"}, []string{"logistics.parcel_scans"}, num("checkpoint age", "6 s")),
			seen("metrics", now, "checkpoint completed 6 s ago")),
		with(table("logistics-parcel-scans", "logistics.parcel_scans", team), journey.StateOK, since("written", now, 6*time.Second),
			brief("Written 6 s ago by scans-ingest", []string{"scans-ingest"}, []string{"a job of team-finance"}, num("last write", "6 s ago")),
			seen("catalog", now, "snapshot committed by scans-ingest")),
		with(table("gold-delivery-costs", "gold.delivery_costs", "team-finance"), journey.StateOK, since("written", now, 52*time.Minute),
			brief("Written 52 min ago", nil, []string{"delivery-report"}, num("last write", "52 min ago")),
			seen("catalog", now, "snapshot committed 52 min ago")),
		with(batch("delivery-report", "delivery-report", team, "SPARK · AIRFLOW"), journey.StateOK, since("ended", now, 21*time.Minute),
			&journey.Detail{Status: "Succeeded 21 min ago", Runs: runs14(journey.StateOK), Cadence: "hourly (learned from 14 runs)",
				Inputs: []string{"gold.delivery_costs"}, Outputs: []string{"logistics.delivery_report"}},
			seen("runs", now.Add(-21*time.Minute), "the last run succeeded")),
		with(table("logistics-delivery-report", "logistics.delivery_report", team), journey.StateOK, since("written", now, 21*time.Minute),
			brief("Written 21 min ago by delivery-report", []string{"delivery-report", "a job no team owns"}, []string{"Delivery performance"}, num("last write", "21 min ago")),
			seen("catalog", now, "snapshot committed by delivery-report")),
		with(dashboard("delivery-performance", "Delivery performance", team), journey.StateOK, since("viewed", now, 5*time.Minute),
			brief("Viewed 5 min ago; every chart query succeeded", []string{"logistics.delivery_report"}, nil),
			seen("superset", now.Add(-5*time.Minute), "viewed, every chart query succeeded")),
		view.Box("finance-costs", "team-finance"),
		view.Box("adhoc-query", owner.Unowned),
	}
	edges := []journey.Edge{
		edge("logistics-scans", "scans-ingest", journey.FlowFlowing),
		edge("scans-ingest", "logistics-parcel-scans", journey.FlowFlowing),
		edge("gold-delivery-costs", "delivery-report", journey.FlowIdle),
		edge("delivery-report", "logistics-delivery-report", journey.FlowIdle),
		edge("logistics-delivery-report", "delivery-performance", journey.FlowIdle),
		edge("finance-costs", "gold-delivery-costs", journey.FlowIdle),
		edge("adhoc-query", "logistics-delivery-report", journey.FlowIdle),
		edge("logistics-parcel-scans", "finance-costs", journey.FlowIdle),
	}
	return hops, edges
}
