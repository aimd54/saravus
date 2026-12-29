// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"fmt"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// Of the readers of gold.orders, how many are jobs, each writing a table of
// its own, and how many are dashboards.
const (
	readingJobs       = 260
	readingDashboards = 40
	// failingReader is the job that fails at step 1.
	failingReader = 147
)

var (
	wrSubjects = []string{"basket", "returns", "loyalty", "delivery", "margin", "forecast", "churn", "pricing", "promo", "fraud"}
	wrScopes   = []string{
		"north", "south", "east", "west", "central", "islands", "online", "outlet", "export", "partner", "wholesale", "b2b", "press",
		"kiosk", "app", "web", "store", "depot", "hub", "field", "lab", "pilot", "retail", "trade", "group", "local",
	}
	wrTeams = []string{"team-analytics", "team-marketing", "team-logistics", "team-finance"}
)

func readerJob(i int) string   { return fmt.Sprintf("wr-job-%03d", i) }
func readerTable(i int) string { return fmt.Sprintf("wr-mart-%03d", i) }

// isReader tells the readers of gold.orders and what they write from the few
// hops around them.
func isReader(id string) bool {
	return strings.HasPrefix(id, "wr-job-") || strings.HasPrefix(id, "wr-mart-") || strings.HasPrefix(id, "wr-dash-")
}

// readers is a table that 300 hops read. Five of the tables their jobs write
// feed one more job.
func readers(step int, now time.Time) ([]journey.Hop, []journey.Edge) {
	const team = "team-analytics"
	failed := step == 1
	var hops []journey.Hop
	var edges []journey.Edge
	link := func(a, b string, f journey.Flow) { edges = append(edges, edge(a, b, f)) }
	hops = append(hops,
		with(topic("wr-topic", "sales.order_events", team), journey.StateOK, fig("lag 120"),
			brief("Lag within its usual range", nil, []string{"orders-ingest"}), seen("metrics", now, "lag within range")),
		with(stream("wr-stream", "orders-ingest", team), journey.StateOK, fig("ckpt 6 s"),
			brief("Running", []string{"sales.order_events"}, []string{"gold.orders"}), seen("metrics", now, "checkpoint 6 s ago")),
		with(table("wr-orders", "gold.orders", team), journey.StateOK, since("written", now, 9*time.Second),
			brief("Written by the stream", []string{"orders-ingest"}, nil), seen("catalog", now, "snapshot 9 s ago")))
	link("wr-topic", "wr-stream", journey.FlowFlowing)
	link("wr-stream", "wr-orders", journey.FlowFlowing)

	for i := range readingJobs {
		job, out, flow := reader(i, failed && i == failingReader, now)
		hops = append(hops, job, out)
		link("wr-orders", job.ID, map[bool]journey.Flow{true: journey.FlowFlowing, false: journey.FlowIdle}[job.Kind == journey.KindStream])
		link(job.ID, out.ID, flow)
	}
	for i := range readingDashboards {
		id := fmt.Sprintf("wr-dash-%02d", i)
		name := fmt.Sprintf("Orders: %s, %s", wrSubjects[i%len(wrSubjects)], wrScopes[i/len(wrSubjects)])
		hops = append(hops, with(dashboard(id, name, wrTeams[i%len(wrTeams)]), journey.StateOK, since("viewed", now, time.Duration(i+2)*time.Minute),
			brief("Viewed recently", []string{"gold.orders"}, nil), seen("superset", now, "viewed")))
		link("wr-orders", id, journey.FlowIdle)
	}

	pack := with(batch("wr-board-job", "board-pack-daily", team, "SPARK · AIRFLOW"), journey.StateOK, fig("ended 03:10"),
		brief("Succeeded at 03:10", nil, []string{"gold.board_pack"}), seen("runs", now, "the last run succeeded"))
	board := with(table("wr-board", "gold.board_pack", team), journey.StateOK, since("written", now, 40*time.Minute),
		brief("Written on time", []string{"board-pack-daily"}, nil), seen("catalog", now, "last snapshot on time"))
	if failed {
		pack, board = risk(pack, readerJob(failingReader)), risk(board, readerJob(failingReader))
	}
	hops = append(hops, pack, board)
	for _, i := range []int{3, 50, 101, failingReader, 240} {
		link(readerTable(i), "wr-board-job", journey.FlowIdle)
	}
	link("wr-board-job", "wr-board", journey.FlowIdle)
	return hops, edges
}

// reader is the i-th job that reads gold.orders, the table it writes, and
// what flows between them.
func reader(i int, failed bool, now time.Time) (job, out journey.Hop, flow journey.Flow) {
	subject := wrSubjects[i%len(wrSubjects)] + "_" + wrScopes[i/len(wrSubjects)]
	target := "mart." + subject
	team := wrTeams[i%7%len(wrTeams)]
	reads := []string{"gold.orders"}
	flow = journey.FlowIdle
	if i%13 == 5 {
		job = with(stream(readerJob(i), subject+"-stream", team), journey.StateOK, fig("ckpt 5 s"),
			brief("Running", reads, []string{target}), seen("metrics", now, "checkpoint 5 s ago"))
		flow = journey.FlowFlowing
	} else {
		label := "SPARK · AIRFLOW"
		if i%4 == 3 {
			label = "TRINO WRITE"
		}
		at := fmt.Sprintf("02:%02d", i%60)
		job = with(batch(readerJob(i), subject+"-daily", team, label), journey.StateOK, fig("ended "+at),
			&journey.Detail{Status: "Succeeded at " + at, Runs: runs14(journey.StateOK), Inputs: reads, Outputs: []string{target}},
			seen("runs", now, "the last run succeeded"))
	}
	out = with(table(readerTable(i), target, team), journey.StateOK, since("written", now, time.Duration(20+i)*time.Minute),
		brief("Written on time", []string{job.Name}, nil), seen("catalog", now, "last snapshot on time"))
	switch i {
	case 31, 88, 202:
		job.State, job.Figure, job.Detail.Status = journey.StateLate, fig("due 02:30"), "Due at 02:30"
		job.Evidence = []journey.Evidence{seen("runs", now, "no run since the day before")}
	case 60, 61:
		job.State, job.Figure, job.Detail.Status, job.Detail.Runs = journey.StateUnknown, fig("no runs seen"), "No runs seen", nil
		job.Evidence = nil
	}
	if failed {
		at := fmt.Sprintf("02:%02d", i%60)
		job.State, job.Figure = journey.StateFailed, fig(at)
		job.Detail.Status, job.Detail.Reason, job.Detail.Runs = "Failed at "+at, "SparkException: job aborted, a stage failed 4 times", runs14(journey.StateFailed)
		job.Evidence = []journey.Evidence{seen("runs", now, "the last run failed")}
		out.State, out.Figure, out.Detail.Status = journey.StateLate, fig("due 02:45"), "Due at 02:45"
		out.Evidence = []journey.Evidence{seen("catalog", now, "no snapshot since the day before")}
		out = risk(out, job.ID)
		flow = journey.FlowMissing
	}
	return job, out, flow
}
