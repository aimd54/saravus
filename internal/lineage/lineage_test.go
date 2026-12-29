// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/lineage"
)

func TestSchemaIsTheRecordedFile(t *testing.T) {
	b, err := os.ReadFile("schema/OpenLineage-2-0-2.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:]); got != "69f68bee00b9beac88a87059c0102410e7bb05f3f43c46d02a0409831eceb0d2" {
		t.Fatalf("schema digest %s: not the file of spec 2-0-2 at OpenLineage 1.55.0", got)
	}
}

// body returns a recorded body, as in "0007-spark".
func body(t *testing.T, name string) []byte {
	t.Helper()
	b, err := recorded.Body(os.DirFS("../fixtures/recorded"), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parse(t *testing.T, name string) lineage.Event {
	t.Helper()
	e, err := lineage.Parse(body(t, name))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return e
}

func TestParseRunEvent(t *testing.T) {
	e := parse(t, "0072-trino")
	want := time.Date(2026, 12, 15, 16, 3, 59, 716252387, time.UTC)
	if e.Kind != lineage.KindRun || e.Type != lineage.Fail || !e.Time.Equal(want) {
		t.Fatalf("kind %q type %q time %v", e.Kind, e.Type, e.Time)
	}
	if e.RunID != "01a27a72-47ca-73be-892d-a85baea2cdf2" {
		t.Fatalf("run id %q", e.RunID)
	}
	if e.Job.Ref != (lineage.Ref{Namespace: "team-sales", Name: "20261215_160359_00005_izzmi"}) {
		t.Fatalf("job %+v", e.Job.Ref)
	}
	if e.RunFacets.ErrorMessageRunFacet == nil || e.RunFacets.ErrorMessageRunFacet.Message != "Division by zero" {
		t.Fatalf("error message facet %+v", e.RunFacets.ErrorMessageRunFacet)
	}
	if len(e.Inputs) != 1 || e.Inputs[0].String() != "trino://trino:8080/lake.gold.revenue" {
		t.Fatalf("inputs %+v", e.Inputs)
	}
	if len(e.Outputs) != 1 || e.Outputs[0].String() != "trino://trino:8080/lake.gold.revenue_by_day" {
		t.Fatalf("outputs %+v", e.Outputs)
	}
	jt := e.Job.Facets.JobTypeJobFacet
	if jt == nil || jt.ProcessingType != "BATCH" || jt.Integration != "TRINO" {
		t.Fatalf("job type %+v", jt)
	}
}

func TestParseReadsOutputStatisticsAndParent(t *testing.T) {
	done := parse(t, "0014-spark")
	st := done.Outputs[0].OutputFacets.OutputStatisticsOutputDatasetFacet
	if st == nil || st.RowCount == nil || *st.RowCount != 1 {
		t.Fatalf("output statistics %+v", st)
	}
	p := done.RunFacets.ParentRunFacet
	if p == nil || p.Run.RunID != "01a27a71-1313-7b01-87bb-f0872e10c5f2" {
		t.Fatalf("parent %+v", p)
	}
	n := parse(t, "0006-airflow").RunFacets.NominalTimeRunFacet
	if n == nil || !n.NominalStartTime.Equal(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("nominal time %+v", n)
	}
}

func TestParseRefusesWhatTheSchemaRefuses(t *testing.T) {
	entries, err := fs.ReadDir(fixtures.FS, "rejected")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("%d rejected fixtures, want 4", len(entries))
	}
	for _, en := range entries {
		b, err := fs.ReadFile(fixtures.FS, "rejected/"+en.Name())
		if err != nil {
			t.Fatal(err)
		}
		_, err = lineage.Parse(b)
		if !errors.Is(err, lineage.ErrInvalid) {
			t.Errorf("%s: err %v, want ErrInvalid", en.Name(), err)
		}
	}
	for _, body := range []string{``, `{`, `{"eventTime":"x"} trailing`, `null`} {
		if _, err := lineage.Parse([]byte(body)); !errors.Is(err, lineage.ErrInvalid) {
			t.Errorf("%q: err %v, want ErrInvalid", body, err)
		}
	}
}

func TestParseDropsAFacetOfTheWrongShape(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(body(t, "0006-airflow"), &doc); err != nil {
		t.Fatal(err)
	}
	// Still a valid facet for the schema (an object with _producer and
	// _schemaURL), but its start time is a number, which the SDK's type
	// refuses. The parent facet beside it is well formed.
	doc["run"].(map[string]any)["facets"].(map[string]any)["nominalTime"].(map[string]any)["nominalStartTime"] = 42
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	e, err := lineage.Parse(b)
	if err != nil {
		t.Fatalf("one bad facet refused the event: %v", err)
	}
	if e.RunFacets.NominalTimeRunFacet != nil {
		t.Fatal("the bad facet was kept")
	}
	if p := e.RunFacets.ParentRunFacet; p == nil || p.Run.RunID != "01a26cb3-0000-78a0-88ad-d9e6564dae73" {
		t.Fatalf("the good facet beside it was lost: %+v", p)
	}
	if !slices.Equal(e.Dropped, []string{"run.nominalTime"}) {
		t.Fatalf("dropped %v", e.Dropped)
	}
}

func TestKeyIsTheJobRunTypeAndTime(t *testing.T) {
	fail := parse(t, "0067-airflow")
	if fail.Type != lineage.Fail || fail.Key() != parse(t, "0067-airflow").Key() {
		t.Fatal("an exact repeat has another key")
	}
	changed := func(from, to string) lineage.Event {
		old := string(body(t, "0067-airflow"))
		if strings.Count(old, from) != 1 {
			t.Fatalf("%q occurs %d times", from, strings.Count(old, from))
		}
		e, err := lineage.Parse([]byte(strings.Replace(old, from, to, 1)))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if changed(`"FAIL"`, `"ABORT"`).Key() == fail.Key() {
		t.Fatal("another type of the same run shares the key")
	}
	for what, rename := range map[string]func(*lineage.Ref){
		"namespace": func(r *lineage.Ref) { r.Namespace += "x" },
		"name":      func(r *lineage.Ref) { r.Name += "x" },
	} {
		other := parse(t, "0067-airflow")
		rename(&other.Job.Ref)
		if other.Key() == fail.Key() {
			t.Errorf("a job of another %s shares the key", what)
		}
	}
	// The same instant written in another zone is the same event.
	if changed(`"eventTime": "2026-12-15T16:03:41.870376+00:00"`, `"eventTime": "2026-12-15T17:03:41.870376+01:00"`).Key() != fail.Key() {
		t.Fatal("the same instant in another zone has another key")
	}
}

// TestWireMatchesTheSchema pins the envelope to the schema: every property
// of the definitions saravus reads has a JSON field in the envelope, and
// the other way round.
func TestWireMatchesTheSchema(t *testing.T) {
	b, err := os.ReadFile("schema/OpenLineage-2-0-2.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	props := func(def string) []string {
		var d struct {
			Properties map[string]any `json:"properties"`
			AllOf      []struct {
				Ref        string         `json:"$ref"`
				Properties map[string]any `json:"properties"`
			} `json:"allOf"`
		}
		if err := json.Unmarshal(s.Defs[def], &d); err != nil {
			t.Fatal(err)
		}
		var out []string
		for k := range d.Properties {
			out = append(out, k)
		}
		for _, a := range d.AllOf {
			for k := range a.Properties {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		return out
	}
	union := func(defs ...string) []string {
		var out []string
		for _, d := range defs {
			out = append(out, props(d)...)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	for _, tc := range []struct {
		wire reflect.Type
		defs []string
	}{
		{lineage.WireEventType, []string{"BaseEvent", "RunEvent", "JobEvent", "DatasetEvent"}},
		{lineage.WireRunType, []string{"Run"}},
		{lineage.WireJobType, []string{"Job"}},
		{lineage.WireDatasetType, []string{"Dataset", "InputDataset", "OutputDataset"}},
	} {
		var got []string
		for f := range tc.wire.Fields() {
			got = append(got, strings.Split(f.Tag.Get("json"), ",")[0])
		}
		slices.Sort(got)
		if want := union(tc.defs...); !slices.Equal(got, want) {
			t.Errorf("%s fields %v, schema %v", tc.wire.Name(), got, want)
		}
	}
}

func TestParseReadsTheFlinkJobID(t *testing.T) {
	if id := parse(t, "0001-flink").FlinkJobID; id != "e3e2fec7cd98b33e3d5e1cf2e9445709" {
		t.Fatalf("flink job id %q", id)
	}
	if id := parse(t, "0014-spark").FlinkJobID; id != "" {
		t.Fatalf("a Spark event's flink job id %q", id)
	}
	set := func(jobID any) lineage.Event {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(body(t, "0001-flink"), &doc); err != nil {
			t.Fatal(err)
		}
		doc["run"].(map[string]any)["facets"].(map[string]any)["flink_job"].(map[string]any)["jobId"] = jobID
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		e, err := lineage.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if e := set("E3E2FEC7CD98B33E3D5E1CF2E9445709"); e.FlinkJobID != "e3e2fec7cd98b33e3d5e1cf2e9445709" || e.Dropped != nil {
		t.Fatalf("upper case: %q, dropped %v", e.FlinkJobID, e.Dropped)
	}
	if e := set(strings.Repeat("a", 1000)); len(e.FlinkJobID) != 1000 || e.Dropped != nil {
		t.Fatalf("the longest: %d bytes, dropped %v", len(e.FlinkJobID), e.Dropped)
	}
	for _, bad := range []any{42, "", "a\x00", "a\ufffd", strings.Repeat("a", 1001)} {
		if e := set(bad); e.FlinkJobID != "" || !slices.Equal(e.Dropped, []string{"run.flink_job"}) {
			t.Errorf("%.20v: %.20q, dropped %v", bad, e.FlinkJobID, e.Dropped)
		}
	}
}
