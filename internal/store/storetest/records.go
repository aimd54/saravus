// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"fmt"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

var (
	Topic  = lineage.Ref{Namespace: "kafka://kafka.internal:9092", Name: "ingest.orders"}
	Ingest = lineage.Ref{Namespace: "iceberg://polaris.internal/ingest", Name: "ingest.orders"}
	Gold   = lineage.Ref{Namespace: "iceberg://polaris.internal/sales", Name: "gold.revenue"}
	Flink  = lineage.Ref{Namespace: "team-ingest", Name: "ingest-orders"}
	Spark  = lineage.Ref{Namespace: "team-sales", Name: "gold-revenue-daily"}
	Dash   = lineage.Ref{Namespace: "team-sales", Name: "revenue"}
)

// At is a time on 2026-11-dd.
func At(day, h, m, s int) time.Time { return time.Date(2026, 11, day, h, m, s, 0, time.UTC) }

func ptr[T any](v T) *T { return &v }

// FlinkJobID is the engine's ID for the stream job's run.
const FlinkJobID = "e3e2fec7cd98b33e3d5e1cf2e9445709"

// RunID is the ID of run n.
func RunID(n int) string { return fmt.Sprintf("01970000-0000-7000-8000-%012d", n) }

// parentID is the Airflow task run above the daily job's run n.
func parentID(n int) string { return fmt.Sprintf("01970000-0000-7000-9000-%012d", n) }

var datasets = map[lineage.Ref]store.Dataset{
	Topic:  {Ref: Topic, Team: "team-ingest", Topic: true},
	Ingest: {Ref: Ingest, Team: "team-ingest"},
	Gold:   {Ref: Gold, Team: "team-sales"},
}

func rec(key string, t time.Time, team string, job store.JobClaim, run *store.RunUpdate, reads []lineage.Ref, writes []lineage.Ref) store.Record {
	r := store.Record{Key: key, ReceivedAt: t.Add(time.Second), Time: t, Sender: "https://issuer.internal system:serviceaccount:" + team + ":sender",
		Team: team, Raw: []byte(`{"key":"` + key + `"}`), Job: &job, Run: run}
	for _, d := range reads {
		r.Datasets = append(r.Datasets, datasets[d])
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d, Access: store.Reads})
	}
	for _, d := range writes {
		r.Datasets = append(r.Datasets, datasets[d])
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d, Access: store.Writes})
	}
	return r
}

var (
	flink = store.JobClaim{Ref: Flink, Kind: store.Stream, Integration: "FLINK"}
	spark = store.JobClaim{Ref: Spark, Kind: store.Batch, Integration: "SPARK"}
	dash  = store.JobClaim{Ref: Dash, Kind: store.Dashboard, Integration: "SUPERSET"}
	in    = []lineage.Ref{Ingest}
	gold  = []lineage.Ref{Gold}
)

func run(n int, typ lineage.Type) *store.RunUpdate { return &store.RunUpdate{ID: RunID(n), Type: typ} }

// Sales returns a small history, written by hand as records: the
// stream job's two, then the daily job's and the dashboard's nine,
// including a repeat (key "s4" twice) and an older ABORT after a FAIL.
func Sales() []store.Record {
	start := func(n, day int) *store.RunUpdate {
		u := run(n, lineage.Start)
		u.NominalStart = ptr(At(day, 2, 0, 0))
		u.Parent = parentID(n)
		return u
	}
	done := func(n int, rows int64) *store.RunUpdate { u := run(n, lineage.Complete); u.Rows = ptr(rows); return u }
	fail := run(3, lineage.Fail)
	fail.Error = "Table not found: ingest.orders_v2"
	stream := run(1, lineage.Start)
	stream.EngineID = FlinkJobID
	return []store.Record{
		rec("i1", At(1, 0, 0, 0), "team-ingest", flink, stream, []lineage.Ref{Topic}, in),
		rec("i2", At(3, 12, 0, 0), "team-ingest", flink, run(1, lineage.Running), []lineage.Ref{Topic}, in),
		rec("s1", At(2, 2, 0, 0), "team-sales", spark, start(2, 2), in, gold),
		rec("s2", At(2, 2, 12, 0), "team-sales", spark, done(2, 48211), in, gold),
		rec("s3", At(3, 2, 0, 0), "team-sales", spark, start(3, 3), in, gold),
		rec("s4", At(3, 2, 9, 30), "team-sales", spark, fail, in, gold),
		rec("s5", At(4, 2, 11, 0), "team-sales", spark, done(4, 48877), in, gold),
		rec("s6", At(4, 2, 0, 0), "team-sales", spark, start(4, 4), in, gold),
		rec("s4", At(3, 2, 9, 30), "team-sales", spark, fail, in, gold),
		rec("s7", At(3, 2, 8, 0), "team-sales", spark, run(3, lineage.Abort), in, gold),
		rec("s8", At(4, 8, 30, 0), "team-sales", dash, run(5, lineage.Complete), gold, nil),
	}
}
