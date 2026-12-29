// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package answers_test checks what a Prometheus API and an Iceberg REST
// catalog were recorded answering (hack/characterize/answers), and pins
// the facts the adapters rest on.
package answers_test

import (
	"encoding/json"
	"maps"
	"os"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func pins(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, path := range []string{"../../../hack/characterize/pins.env", "../../../hack/characterize/answers/pins.env"} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		p, err := recorded.ReadPins(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(all, p)
	}
	return all
}

func TestTheAnswersMatchTheirManifestAndThePins(t *testing.T) {
	for _, err := range recorded.Verify(os.DirFS("."), pins(t)) {
		t.Error(err)
	}
}

func read(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

type vector struct {
	Status string
	Data   struct {
		Result []struct {
			Metric map[string]string
			Value  [2]any
		}
	}
}

func TestWhatAPrometheusAPIAnswers(t *testing.T) {
	for name, want := range map[string]int{
		"lag": 1, "checkpoints": 1, "checkpoint-age": 1, "restarts": 1, "throughput": 1,
		// The reporter's name for the job matches, and the lineage's does
		// not: an empty answer is a 200.
		"alerts-by-metric-name": 1, "alerts-by-job-name": 0, "nothing": 0,
	} {
		var v vector
		read(t, "http/"+name+".json", &v)
		if v.Status != "success" || len(v.Data.Result) != want {
			t.Errorf("%s: %s with %d series, want %d", name, v.Status, len(v.Data.Result), want)
			continue
		}
		if want == 1 && v.Data.Result[0].Metric["stream_job"] != "ingest_orders" {
			t.Errorf("%s: labels %v", name, v.Data.Result[0].Metric)
		}
	}
	var alerts vector
	read(t, "http/alerts.json", &alerts)
	states := map[string]string{}
	for _, r := range alerts.Data.Result {
		if r.Metric["team"] != "team-ingest" || r.Metric["stream_job"] != "ingest_orders" {
			t.Errorf("an alert without its rule's labels: %v", r.Metric)
		}
		states[r.Metric["alertname"]] = r.Metric["alertstate"]
	}
	if want := map[string]string{"StreamCheckpointed": "firing", "StreamStillCheckpointed": "pending"}; !maps.Equal(states, want) {
		t.Errorf("alerts %v, want %v", states, want)
	}
}

func TestWhatACatalogAnswers(t *testing.T) {
	type table struct {
		Metadata struct {
			Current   json.Number `json:"current-snapshot-id"`
			Snapshots []struct {
				ID      json.Number       `json:"snapshot-id"`
				Summary map[string]string `json:"summary"`
			} `json:"snapshots"`
			Log []struct {
				At int64 `json:"timestamp-ms"`
			} `json:"snapshot-log"`
		} `json:"metadata"`
	}
	var all, refs table
	read(t, "catalog/table-all.json", &all)
	read(t, "catalog/table-refs.json", &refs)
	// snapshots=refs leaves out the older snapshots and keeps their times.
	if n := len(all.Metadata.Snapshots); n < 20 || len(refs.Metadata.Snapshots) != 1 || len(refs.Metadata.Log) != n {
		t.Fatalf("%d snapshots; with refs %d, and %d in the log", n, len(refs.Metadata.Snapshots), len(refs.Metadata.Log))
	}
	last := refs.Metadata.Snapshots[0]
	if last.ID != refs.Metadata.Current || last.Summary["added-records"] == "" || last.Summary["flink.job-id"] == "" {
		t.Errorf("the current snapshot: %+v", last)
	}
	for name, want := range map[string]int{"config": 200, "table-all": 200, "table-refs": 200, "table-missing": 404, "table-refused": 401, "table-anonymous": 401} {
		var m struct{ Status int }
		read(t, "catalog/"+name+".meta.json", &m)
		if m.Status != want {
			t.Errorf("%s: %d, want %d", name, m.Status, want)
		}
	}
}
