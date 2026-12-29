// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

const (
	airflowRun = `{"eventType":"COMPLETE","run":{"runId":"a1"},"job":{"namespace":"team-sales","name":"daily_revenue.compute_revenue"}}`
	sparkChild = `{"eventType":"COMPLETE","run":{"runId":"s1","facets":{"parent":{"run":{"runId":"a1"},"job":{"namespace":"team-sales","name":"daily_revenue.compute_revenue"}}}},"job":{"namespace":"team-sales","name":"daily-revenue"},"outputs":[{"namespace":"s3://warehouse","name":"gold/revenue","facets":{"symlinks":{"identifiers":[{"namespace":"http://polaris:8181/api/catalog","name":"lake.gold.revenue","type":"TABLE"}]}}}]}`
	flinkStart = `{"eventType":"START","run":{"runId":"f1"},"job":{"namespace":"team-ingest","name":"ingest-orders"}}`
	flinkAbort = `{"eventType":"ABORT","run":{"runId":"f1"},"job":{"namespace":"team-ingest","name":"ingest-orders"}}`
	trinoFail  = `{"eventType":"FAIL","run":{"runId":"t1"},"job":{"namespace":"team-sales","name":"q1"}}`
	trinoStart = `{"eventType":"START","run":{"runId":"t2"},"job":{"namespace":"team-sales","name":"q2"}}`
)

func complete() fstest.MapFS {
	return fstest.MapFS{
		"http/0001-flink.json":      {Data: []byte(flinkStart)},
		"http/0001-flink.meta.json": {Data: []byte(`{}`)},
		"http/0002-airflow.json":    {Data: []byte(airflowRun)},
		"http/0003-spark.json":      {Data: []byte(sparkChild)},
		"http/0004-flink.json":      {Data: []byte(flinkAbort)},
		"http/0005-trino.json":      {Data: []byte(trinoFail)},
		"http/0006-trino.json":      {Data: []byte(trinoStart)},
		"http/0006-trino.meta.json": {Data: []byte(`{}`)},
	}
}

func TestEventsReadsInArrivalOrder(t *testing.T) {
	events, err := recorded.Events(complete())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		got = append(got, e.Engine+":"+e.Run.EventType)
	}
	want := []string{"flink:START", "airflow:COMPLETE", "spark:COMPLETE", "flink:ABORT", "trino:FAIL", "trino:START"}
	if !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if events[2].Seq != 3 || events[2].File != "http/0003-spark.json" {
		t.Fatalf("spark event %+v", events[2])
	}
	run, ns, name := events[2].Run.Parent()
	if run != "a1" || ns != "team-sales" || name != "daily_revenue.compute_revenue" {
		t.Fatalf("parent %q %q %q", run, ns, name)
	}
	links := events[2].Run.Outputs[0].Symlinks()
	if len(links) != 1 || links[0].Name != "lake.gold.revenue" || links[0].Type != "TABLE" {
		t.Fatalf("symlinks %+v", links)
	}
}

func TestEventsRefusesABodyThatIsNotJSON(t *testing.T) {
	fsys := fstest.MapFS{"http/0001-trino.json": {Data: []byte("not json")}}
	if _, err := recorded.Events(fsys); err == nil {
		t.Fatal("a body that is not JSON was accepted")
	}
}

func TestEventsReadsPastFourDigits(t *testing.T) {
	fsys := fstest.MapFS{
		"http/10000-trino.json": {Data: []byte(trinoFail)},
		"http/9999-flink.json":  {Data: []byte(flinkStart)},
	}
	events, err := recorded.Events(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Seq != 9999 || events[1].Seq != 10000 {
		t.Fatalf("events %+v, want 9999 then 10000", events)
	}
}

func TestEventsRefusesANameItDoesNotKnow(t *testing.T) {
	fsys := complete()
	fsys["http/flink-0007.json"] = &fstest.MapFile{Data: []byte(flinkStart)}
	if _, err := recorded.Events(fsys); err == nil || !strings.Contains(err.Error(), "http/flink-0007.json") {
		t.Fatalf("error %v, want one naming http/flink-0007.json", err)
	}
}

func TestCompleteAcceptsEveryEngineAndTheParentPair(t *testing.T) {
	events, err := recorded.Events(complete())
	if err != nil {
		t.Fatal(err)
	}
	if errs := recorded.Complete(events); len(errs) != 0 {
		t.Fatalf("errors %v", errs)
	}
	if open := recorded.OpenRuns(events); !slices.Equal(open, []string{"trino/team-sales/q2/t2"}) {
		t.Fatalf("open runs %v", open)
	}
}

func TestCompleteNamesWhatIsMissing(t *testing.T) {
	for _, c := range []struct {
		drop  string
		wants string
	}{
		{"http/0004-flink.json", "flink"},
		{"http/0002-airflow.json", "parent"},
		{"http/0003-spark.json", "spark"},
	} {
		fsys := complete()
		delete(fsys, c.drop)
		events, err := recorded.Events(fsys)
		if err != nil {
			t.Fatal(err)
		}
		errs := recorded.Complete(events)
		found := false
		for _, e := range errs {
			found = found || strings.Contains(e.Error(), c.wants)
		}
		if !found {
			t.Errorf("without %s: errors %v, want one naming %s", c.drop, errs, c.wants)
		}
	}
}
