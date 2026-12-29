// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package live_test

import (
	"context"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/iceberg/icebergtest"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/store"
)

const flinkJob = "04fd7a1e876d8e562781f8819aba2641"

// stopped is a table its stream wrote every hour from 01:00 to 10:00,
// and compaction rewrote every hour at half past, all day. It is read at
// midnight, when the newest 14 snapshots are all rewrites an hour apart.
func stopped() (answer string, now time.Time) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	five := int64(5)
	var snaps []icebergtest.Snap
	for h := 0; h < 24; h++ {
		at := day.Add(time.Duration(h) * time.Hour)
		if h >= 1 && h <= 10 {
			snaps = append(snaps, icebergtest.Snap{At: at, Operation: "append", Engine: "flink", FlinkJobID: flinkJob, Added: &five})
		}
		snaps = append(snaps, icebergtest.Snap{At: at.Add(30 * time.Minute), Operation: "replace", Engine: "trino"})
	}
	return icebergtest.Answer(snaps...), day.Add(24 * time.Hour)
}

// A table whose writer has stopped turns late while compaction goes on
// rewriting it: rewrites neither teach a cadence nor count as its last
// write.
func TestATableTurnsLateWhileOnlyMaintenanceCommits(t *testing.T) {
	answer, now := stopped()
	cat, _ := catalogAt(t, icebergtest.Serve(answer))
	tables, err := config.CompileTables([]config.TableMap{{Match: `iceberg://polaris\.internal/(\w+)/(\w+)\.(\w+)`, Namespace: "$2", Table: "$3"}})
	if err != nil {
		t.Fatal(err)
	}
	reader := live.NewReader(live.Options{Catalog: cat, Tables: tables, Fresh: time.Minute, Now: func() time.Time { return now }})
	s := reader.Table(context.Background(), nil, ingest)
	if s.Rewrites != 24 || len(s.Log) != 10 {
		t.Fatalf("%d writes and %d rewrites; want 10 and 24", len(s.Log), s.Rewrites)
	}
	r := health.Defaults()
	started := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	stream := r.NewJob("ingest-orders", store.Stream, []store.JobRun{{Run: store.Run{Start: &started, EngineID: flinkJob}}})
	for _, tc := range []struct {
		name           string
		v              health.Verdict
		status, reason string
	}{
		{"no known writer", r.Snapshot(s, nil, now),
			"Late: expected by 1 Dec 11:00 UTC", "Written at 1 Dec 10:00 UTC by flink, 5 rows added"},
		{"written by a stream", r.Snapshot(s, []health.Job{stream}, now),
			"Late: expected by 1 Dec 11:00 UTC from ingest-orders", "Written at 1 Dec 10:00 UTC by ingest-orders, 5 rows added"},
		{"another team's", r.Neighbour(s, nil, now),
			"Late: expected by 1 Dec 11:00 UTC", "Written at 1 Dec 10:00 UTC by flink, 5 rows added"},
	} {
		if tc.v.State != journey.StateLate || tc.v.Status != tc.status || tc.v.Reason != tc.reason {
			t.Errorf("%s: got %+v", tc.name, tc.v)
		}
	}
}
