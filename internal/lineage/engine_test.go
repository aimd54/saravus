// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
)

func TestParseReadsTheEnginesRun(t *testing.T) {
	for file, want := range map[string]lineage.EngineRun{
		"0001-flink":   {},
		"0005-airflow": {Integration: "AIRFLOW", ID: "scheduled__2026-12-13T00:00:00+00:00"},
		"0006-airflow": {Integration: "AIRFLOW", ID: "scheduled__2026-12-13T00:00:00+00:00"},
		"0007-spark":   {Integration: "SPARK", ID: "local-1797350559590"},
		"0010-spark":   {Integration: "SPARK", ID: "local-1797350559590"},
		"0014-spark":   {}, // a COMPLETE
		"0069-trino":   {Integration: "TRINO", ID: "20261215_160357_00004_izzmi"},
		"0072-trino":   {Integration: "TRINO", ID: "20261215_160359_00005_izzmi"},
	} {
		if got := parse(t, file); got.EngineRun != want || got.Dropped != nil {
			t.Errorf("%s: %+v, want %+v; dropped %v", file, got.EngineRun, want, got.Dropped)
		}
	}
}

func TestAnEnginesRunThatCannotBeRecordedIsDropped(t *testing.T) {
	const external = `{"source":"trino://trino.internal:8080","externalQueryId":"q-1"}`
	for _, tc := range []struct {
		name, file, integration, facet, value string
		id                                    string
		dropped                               []string
	}{
		{"any text is kept", "0005-airflow", "AIRFLOW", "airflowDagRun", `{"dagRun":{"run_id":"a/b \"é\""}}`, `a/b "é"`, nil},
		{"the longest", "0007-spark", "spark", "spark_applicationDetails", `{"applicationId":"` + strings.Repeat("a", 1000) + `"}`, strings.Repeat("a", 1000), nil},
		{"too long", "0007-spark", "SPARK", "spark_applicationDetails", `{"applicationId":"` + strings.Repeat("a", 1001) + `"}`, "", []string{"run.spark_applicationDetails"}},
		{"a NUL", "0005-airflow", "AIRFLOW", "airflowDagRun", `{"dagRun":{"run_id":"a\u0000b"}}`, "", []string{"run.airflowDagRun"}},
		{"not UTF-8", "0005-airflow", "AIRFLOW", "airflowDagRun", `{"dagRun":{"run_id":"a\ud800b"}}`, "", []string{"run.airflowDagRun"}},
		{"a number", "0069-trino", "TRINO", "trino_metadata", `{"query_id":42}`, "", []string{"run.trino_metadata"}},
		{"none", "0069-trino", "TRINO", "trino_metadata", `{}`, "", []string{"run.trino_metadata"}},
		{"another shape", "0006-airflow", "AIRFLOW", "airflow", `{"dagRun":"x"}`, "", []string{"run.airflow"}},
		{"the relay's facet", "0001-flink", "TRINO", "externalQuery", external, "q-1", nil},
		{"a query an Airflow task ran", "0001-flink", "AIRFLOW", "externalQuery", external, "", nil},
		{"another integration", "0007-spark", "DBT", "tags", `{}`, "", nil},
	} {
		var doc map[string]any
		if err := json.Unmarshal(body(t, tc.file), &doc); err != nil {
			t.Fatal(err)
		}
		at := func(o map[string]any, k string) map[string]any { return o[k].(map[string]any) }
		at(at(at(doc, "job"), "facets"), "jobType")["integration"] = tc.integration
		facet := map[string]any{"_producer": "https://p.internal", "_schemaURL": "https://p.internal/s"}
		if err := json.Unmarshal([]byte(tc.value), &facet); err != nil {
			t.Fatal(err)
		}
		at(at(doc, "run"), "facets")[tc.facet] = facet
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		e, err := lineage.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		if e.EngineRun.ID != tc.id || tc.id != "" && e.EngineRun.Integration != strings.ToUpper(tc.integration) || !slices.Equal(e.Dropped, tc.dropped) {
			t.Errorf("%s: %.40q of %s, dropped %v; want %.40q, dropped %v", tc.name, e.EngineRun.ID, e.EngineRun.Integration, e.Dropped, tc.id, tc.dropped)
		}
	}
}
