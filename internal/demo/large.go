// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"fmt"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

var (
	lgSources = []string{
		"web.clickstream_sessions_enriched", "payments.card_authorisations_v3",
		"logistics.parcel_scan_events_eu_west", "crm.customer_profile_changes_cdc",
	}
	lgSilver = []string{
		"silver.sessions_by_marketing_channel", "silver.sessions_with_card_attempts",
		"silver.card_authorisations_by_merchant", "silver.authorisations_with_parcel_scans",
		"silver.parcel_scans_by_depot_hourly", "silver.parcel_scans_with_customer_profile",
		"silver.customer_profiles_current", "silver.customer_profiles_with_sessions",
	}
	lgGold = []string{
		"gold.customer_lifetime_value_by_channel_monthly", "gold.card_authorisation_success_by_merchant",
		"gold.parcel_delivery_promise_accuracy_weekly", "gold.customer_segment_engagement_daily",
	}
	lgDashboards = []string{
		"Customer lifetime value by acquisition channel",
		"Card authorisation success and fraud review",
		"Parcel delivery promise accuracy",
	}
)

func large(now time.Time) ([]journey.Hop, []journey.Edge) {
	const team = "team-analytics"
	const cause = "lg-batch-5"
	var hops []journey.Hop
	var edges []journey.Edge
	link := func(a, b string, f journey.Flow) { edges = append(edges, edge(a, b, f)) }

	hops = append(hops, view.Box("team-payments", "team-payments"))
	for i, s := range lgSources {
		t, f, r := fmt.Sprintf("lg-topic-%d", i), fmt.Sprintf("lg-stream-%d", i), fmt.Sprintf("lg-raw-%d", i)
		hops = append(hops, with(topic(t, s, team), journey.StateOK, fig(fmt.Sprintf("lag %d", 40*(i+1))),
			brief("Lag within its usual range", nil, []string{s + "-ingest"}), seen("metrics", now, "lag within range")))
		if i == 2 {
			hops = append(hops, with(stream(f, s+"-ingest", team), journey.StateUnknown, fig("no metrics"),
				brief("No metrics: the query for this job returned nothing", []string{s}, []string{s + "_raw"}),
				seen("metrics", now, "metrics unavailable: the query returned no series")))
		} else {
			hops = append(hops, with(stream(f, s+"-ingest", team), journey.StateOK, fig("ckpt 7 s"),
				brief("Running", []string{s}, []string{s + "_raw"}), seen("metrics", now, "checkpoint 7 s ago")))
		}
		hops = append(hops, with(table(r, s+"_raw", team), journey.StateOK, since("written", now, 11*time.Second),
			brief("Written by the stream", []string{s + "-ingest"}, nil), seen("catalog", now, "snapshot 11 s ago")))
		link(t, f, journey.FlowFlowing)
		link(f, r, journey.FlowFlowing)
	}
	link("team-payments", "lg-topic-1", journey.FlowIdle)

	for j, s := range lgSilver {
		b, out := fmt.Sprintf("lg-batch-%d", j), fmt.Sprintf("lg-silver-%d", j)
		name := s[len("silver."):] + "-build"
		state, f, flow := journey.StateOK, fig("ended 01:4"+fmt.Sprint(j)), journey.FlowIdle
		tstate, tf := journey.StateOK, since("written", now, time.Duration(50+j)*time.Minute)
		if b == cause {
			state, f, flow = journey.StateFailed, fig("01:47"), journey.FlowMissing
			tstate, tf = journey.StateLate, fig("due 02:15")
		}
		hops = append(hops,
			with(batch(b, name, team, "SPARK · AIRFLOW"), state, f, brief("Nightly build", nil, []string{s}), seen("runs", now, "last run "+string(state))),
			with(table(out, s, team), tstate, tf, brief("Nightly table", []string{name}, nil), seen("catalog", now, "last snapshot")))
		link(fmt.Sprintf("lg-raw-%d", j%4), b, journey.FlowIdle)
		link(fmt.Sprintf("lg-raw-%d", (j+1)%4), b, journey.FlowIdle)
		link(b, out, flow)
	}
	for k, s := range lgGold {
		g, out := fmt.Sprintf("lg-gold-job-%d", k), fmt.Sprintf("lg-gold-%d", k)
		job := with(batch(g, s[len("gold."):]+"-publish", team, "TRINO WRITE"), journey.StateOK, fig("ended 02:3"+fmt.Sprint(k)),
			brief("Publishes the gold table", nil, []string{s}), seen("runs", now, "last run ok"))
		tbl := with(table(out, s, team), journey.StateOK, since("written", now, 2*time.Hour),
			brief("Gold table", nil, nil), seen("catalog", now, "last snapshot"))
		if k == 2 {
			job, tbl = risk(job, cause), risk(tbl, cause)
		}
		hops = append(hops, job, tbl)
		link(fmt.Sprintf("lg-silver-%d", 2*k), g, journey.FlowIdle)
		link(fmt.Sprintf("lg-silver-%d", 2*k+1), g, journey.FlowIdle)
		link(g, out, journey.FlowIdle)
	}
	for m, s := range lgDashboards {
		d := with(dashboard(fmt.Sprintf("lg-dash-%d", m), s, team), journey.StateOK, since("viewed", now, time.Duration(m+2)*time.Minute),
			brief("Viewed recently", nil, nil), seen("superset", now, "viewed"))
		if m >= 1 {
			d = risk(d, cause)
		}
		hops = append(hops, d)
		link(fmt.Sprintf("lg-gold-%d", m), d.ID, journey.FlowIdle)
		link(fmt.Sprintf("lg-gold-%d", m+1), d.ID, journey.FlowIdle)
	}
	return hops, edges
}
