// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// A site's stock reaches the forecast through five hops. The sites named in
// rlDirect are also read straight from their raw table by the replenishment
// job, an edge that passes the hops between the two.
var (
	rlSites  = []string{"antwerp", "bilbao", "cork", "dresden", "esbjerg", "faro", "gdansk"}
	rlDirect = map[string]bool{"bilbao": true, "dresden": true, "faro": true}
)

// rlFailed is the site whose daily build failed.
const rlFailed = "esbjerg"

// release is a journey whose hops change while it is open. At step 1 a
// release takes the legacy stock import out, four hops, and puts in a new
// site and the returns feed, eight hops; at step 2 it is rolled back. The
// rest of the journey, 42 hops, is the same at every step.
func release(step int, now time.Time) ([]journey.Hop, []journey.Edge) {
	const team = "team-supply"
	const cause = "rl-build-" + rlFailed
	var hops []journey.Hop
	var edges []journey.Edge
	link := func(a, b string, f journey.Flow) { edges = append(edges, edge(a, b, f)) }
	written := func(h journey.Hop, writer string, ago time.Duration) journey.Hop {
		var by []string
		if writer != "" {
			by = []string{writer}
		}
		return with(h, journey.StateOK, since("written", now, ago), brief("Written on time", by, nil), seen("catalog", now, "last snapshot on time"))
	}
	nightly := func(id, name, end string, reads, writes []string) journey.Hop {
		return with(batch(id, name, team, "SPARK · AIRFLOW"), journey.StateOK, fig("ended "+end),
			&journey.Detail{Status: "Succeeded at " + end, Runs: runs14(journey.StateOK), Inputs: reads, Outputs: writes},
			seen("runs", now, "the last run succeeded"))
	}
	// feed is a topic, the stream that reads it and the table it writes.
	feed := func(id, name string) {
		t, f, r := "rl-topic-"+id, "rl-stream-"+id, "rl-raw-"+id
		hops = append(hops,
			with(topic(t, "supply."+name, team), journey.StateOK, fig("lag 60"),
				brief("Lag within its usual range", nil, []string{name + "-ingest"}), seen("metrics", now, "lag within range")),
			with(stream(f, name+"-ingest", team), journey.StateOK, fig("ckpt 8 s"),
				brief("Running", []string{"supply." + name}, []string{"supply." + name + "_raw"}), seen("metrics", now, "checkpoint 8 s ago")),
			written(table(r, "supply."+name+"_raw", team), name+"-ingest", 8*time.Second))
		link(t, f, journey.FlowFlowing)
		link(f, r, journey.FlowFlowing)
	}
	site := func(s string) {
		name := "stock_" + s
		feed(s, name)
		job, out := "rl-build-"+s, "rl-daily-"+s
		build := nightly(job, name+"-daily", "01:32", []string{"supply." + name + "_raw"}, []string{"supply." + name + "_daily"})
		daily := written(table(out, "supply."+name+"_daily", team), name+"-daily", 80*time.Minute)
		flow := journey.FlowIdle
		if job == cause {
			build = with(build, journey.StateFailed, fig("01:32"),
				&journey.Detail{Status: "Failed at 01:32", Reason: "SparkException: job aborted, a stage failed 4 times", Runs: runs14(journey.StateFailed),
					Inputs: build.Detail.Inputs, Outputs: build.Detail.Outputs},
				seen("runs", now, "the last run failed"))
			daily = risk(with(daily, journey.StateLate, fig("due 01:45"),
				brief("Late: expected by 01:45", []string{name + "-daily"}, nil), seen("catalog", now, "no snapshot since yesterday")), cause)
			flow = journey.FlowMissing
		}
		hops = append(hops, build, daily)
		link("rl-raw-"+s, job, journey.FlowIdle)
		link(job, out, flow)
		link(out, "rl-forecast", journey.FlowIdle)
	}

	for i, s := range rlSites {
		site(s)
		if rlDirect[s] {
			link("rl-raw-"+s, "rl-replenish", journey.FlowIdle)
		}
		switch {
		case i == 1 && step == 1:
			site("calais")
		case i == 3 && step == 1:
			feed("returns", "returns")
			link("rl-raw-returns", "rl-forecast", journey.FlowIdle)
		case i == 3:
			hops = append(hops,
				written(table("rl-legacy-export", "legacy.stock_export", team), "", 3*time.Hour),
				written(table("rl-legacy-codes", "legacy.site_codes", team), "", 9*24*time.Hour),
				nightly("rl-legacy-import", "legacy-stock-import", "01:20",
					[]string{"legacy.stock_export", "legacy.site_codes"}, []string{"supply.stock_legacy"}),
				written(table("rl-legacy-stock", "supply.stock_legacy", team), "legacy-stock-import", 90*time.Minute))
			link("rl-legacy-export", "rl-legacy-import", journey.FlowIdle)
			link("rl-legacy-codes", "rl-legacy-import", journey.FlowIdle)
			link("rl-legacy-import", "rl-legacy-stock", journey.FlowIdle)
			link("rl-legacy-stock", "rl-forecast", journey.FlowIdle)
		}
	}

	hops = append(hops,
		risk(nightly("rl-forecast", "demand-forecast", "01:41", []string{"the daily stock of every site"}, []string{"gold.demand_forecast"}), cause),
		risk(written(table("rl-gold-forecast", "gold.demand_forecast", team), "demand-forecast", 9*time.Minute), cause),
		written(table("rl-suppliers", "supply.suppliers", team), "", 5*time.Hour),
		written(table("rl-lead-times", "supply.lead_times", team), "", 6*time.Hour),
		risk(nightly("rl-replenish", "replenishment-plan", "01:46",
			[]string{"gold.demand_forecast", "supply.suppliers", "supply.lead_times"}, []string{"gold.replenishment_plan"}), cause),
		risk(written(table("rl-gold-plan", "gold.replenishment_plan", team), "replenishment-plan", 4*time.Minute), cause),
		risk(with(dashboard("rl-dash", "Stock and replenishment", team), journey.StateOK, since("viewed", now, 2*time.Minute),
			brief("Viewed 2 min ago; every chart query succeeded", []string{"gold.replenishment_plan"}, nil),
			seen("superset", now.Add(-2*time.Minute), "viewed")), cause))
	link("rl-forecast", "rl-gold-forecast", journey.FlowIdle)
	link("rl-gold-forecast", "rl-replenish", journey.FlowIdle)
	link("rl-suppliers", "rl-replenish", journey.FlowIdle)
	link("rl-lead-times", "rl-replenish", journey.FlowIdle)
	link("rl-replenish", "rl-gold-plan", journey.FlowIdle)
	link("rl-gold-plan", "rl-dash", journey.FlowIdle)
	return hops, edges
}
