// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

// The incident's timeline.
var day = time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)

var steps = []time.Time{
	day.Add(1*time.Hour + 50*time.Minute), // before the nightly run
	day.Add(2*time.Hour + 40*time.Minute), // the run failed, the table is late
	day.Add(3*time.Hour + 10*time.Minute), // re-run, recovered
}

func incident(step int, now time.Time) ([]journey.Hop, []journey.Edge) {
	const sales = "team-sales"
	links := []journey.Link{
		{Label: "Airflow", URL: "https://airflow.internal/dags/daily_revenue/grid"},
		{Label: "Spark History", URL: "https://spark-history.internal/history/app-20261016021402-0007"},
		{Label: "Grafana", URL: "https://grafana.internal/d/saravus-job?var-job=daily-revenue"},
	}
	reads := []string{"ingest.orders", "silver.customers", "sales.events_raw"}

	daily := batch("daily-revenue", "daily-revenue", sales, "SPARK · AIRFLOW")
	gold := table("gold-revenue", "gold.revenue", sales)
	dash := dashboard("daily-revenue-dashboard", "Daily revenue", sales)
	toGold := journey.FlowIdle

	switch step {
	case 1:
		daily = with(daily, journey.StateFailed, fig("02:14"), &journey.Detail{
			Status:  "Failed at 02:14 · attempt 3 of 3",
			Reason:  "ExecutorLostFailure: executor 4 exited, OOMKilled (exit code 137)",
			Runs:    runs14(journey.StateFailed),
			Cadence: "usually ends 02:10 ± 4 min (learned) · scheduled daily 02:00",
			Numbers: []journey.Number{num("duration", "6 min 12 s"), num("rows written", "0"), num("next scheduled", "02:00"),
				{Label: "run id", Value: "app-20261016021402-0007", Machine: true}},
			Inputs: reads, Outputs: []string{"gold.revenue"}, Links: links,
		}, seen("runs", day.Add(2*time.Hour+14*time.Minute), "the run failed after 3 attempts"))
		toGold = journey.FlowMissing
		gold = risk(with(gold, journey.StateLate, fig("due 02:30"),
			brief("Late: expected by 02:30, last written yesterday at 02:10", []string{"daily-revenue"}, []string{"Daily revenue"},
				num("last write", "yesterday 02:10"), num("records added", "48 112"), num("expected by", "02:30"), num("writer", "daily-revenue")),
			seen("catalog", now, "no snapshot since yesterday 02:10")), "daily-revenue")
		dash = risk(with(dash, journey.StateOK, since("viewed", now, 3*time.Minute),
			brief("Viewed 3 min ago; every chart query succeeded", []string{"gold.revenue"}, nil, num("charts", "6"), num("views today", "14")),
			seen("superset", now.Add(-3*time.Minute), "viewed, every chart query succeeded")), "daily-revenue")
	default:
		end := "02:09"
		if step == 2 {
			end = "03:02"
		}
		daily = with(daily, journey.StateOK, fig("ended "+end), &journey.Detail{
			Status: "Succeeded at " + end, Runs: runs14(journey.StateOK),
			Cadence: "usually ends 02:10 ± 4 min (learned) · scheduled daily 02:00",
			Numbers: []journey.Number{num("duration", "6 min 3 s"), num("rows written", "48 390"), num("next scheduled", "02:00"),
				{Label: "run id", Value: "app-20261016025601-0008", Machine: true}},
			Inputs: reads, Outputs: []string{"gold.revenue"}, Links: links,
		}, seen("runs", now.Add(-8*time.Minute), "the last run succeeded"))
		gold = with(gold, journey.StateOK, since("written", now, 8*time.Minute),
			brief("Written 8 min ago by daily-revenue", []string{"daily-revenue"}, []string{"Daily revenue"},
				num("last write", "8 min ago"), num("records added", "48 390"), num("expected by", "02:30"), num("writer", "daily-revenue")),
			seen("catalog", now, "snapshot committed by daily-revenue"))
		dash = with(dash, journey.StateOK, since("viewed", now, 3*time.Minute),
			brief("Viewed 3 min ago; every chart query succeeded", []string{"gold.revenue"}, nil, num("charts", "6"), num("views today", "14")),
			seen("superset", now.Add(-3*time.Minute), "viewed, every chart query succeeded"))
	}

	hops := []journey.Hop{
		with(topic("sales-events", "sales.events", sales), journey.StateOK, fig("lag 120"),
			brief("Consumed by events-ingest, lag within its usual range", nil, []string{"events-ingest"}, num("lag", "120 records"), num("partitions", "12")),
			seen("metrics", now, "consumer lag 120 records")),
		with(stream("events-ingest", "events-ingest", sales), journey.StateOK, fig("ckpt 9 s"),
			brief("Running; last checkpoint 9 s ago", []string{"sales.events"}, []string{"sales.events_raw"},
				num("checkpoint age", "9 s"), num("restarts", "0"), num("throughput", "1 840 rec/s"), num("uptime", "6 d")),
			seen("metrics", now, "checkpoint completed 9 s ago")),
		with(table("sales-events-raw", "sales.events_raw", sales), journey.StateOK, since("written", now, 9*time.Second),
			brief("Written 9 s ago by events-ingest", []string{"events-ingest"}, []string{"daily-revenue"},
				num("last write", "9 s ago"), num("records added", "1 802"), num("commits", "every 10 s"), num("writer", "events-ingest")),
			seen("catalog", now, "snapshot committed by events-ingest")),
		view.Box("team-ingest", "team-ingest"),
		with(table("ingest-orders", "ingest.orders", "team-ingest"), journey.StateOK, since("written", now, 38*time.Second),
			brief("Written 38 s ago; upstream owned by team-ingest", nil, []string{"daily-revenue"},
				num("last write", "38 s ago"), num("records added", "311"), num("owner", "team-ingest"), num("access", "read grant")),
			seen("catalog", now, "snapshot committed 38 s ago")),
		with(table("silver-customers", "silver.customers", sales), journey.StateOK, since("written", now, 37*time.Minute),
			brief("Written 37 min ago by customers-refresh", []string{"customers-refresh"}, []string{"daily-revenue"},
				num("last write", "37 min ago"), num("records added", "1 204"), num("commits", "hourly"), num("writer", "customers-refresh")),
			seen("catalog", now, "snapshot committed 37 min ago")),
		daily, gold, dash,
	}
	edges := []journey.Edge{
		edge("sales-events", "events-ingest", journey.FlowFlowing),
		edge("events-ingest", "sales-events-raw", journey.FlowFlowing),
		edge("team-ingest", "ingest-orders", journey.FlowIdle),
		edge("ingest-orders", "daily-revenue", journey.FlowIdle),
		edge("silver-customers", "daily-revenue", journey.FlowIdle),
		edge("sales-events-raw", "daily-revenue", journey.FlowIdle),
		edge("daily-revenue", "gold-revenue", toGold),
		edge("gold-revenue", "daily-revenue-dashboard", journey.FlowIdle),
	}
	return hops, edges
}
