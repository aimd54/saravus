// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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

func lines(t *testing.T, name string) [][]byte {
	t.Helper()
	ls, err := fixtures.Lines(name)
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) == 0 {
		t.Fatalf("%s holds no events", name)
	}
	return ls
}

func TestParseRunEvent(t *testing.T) {
	ls := lines(t, "team-sales.ndjson")
	e, err := lineage.Parse(ls[3]) // the FAIL of R3
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 3, 2, 9, 30, 0, time.UTC)
	if e.Kind != lineage.KindRun || e.Type != lineage.Fail || !e.Time.Equal(want) {
		t.Fatalf("kind %q type %q time %v", e.Kind, e.Type, e.Time)
	}
	if e.RunID != "01970000-0000-7000-8000-000000000003" {
		t.Fatalf("run id %q", e.RunID)
	}
	if e.Job.Ref != (lineage.Ref{Namespace: "team-sales", Name: "gold-revenue-daily"}) {
		t.Fatalf("job %+v", e.Job.Ref)
	}
	if e.RunFacets.ErrorMessageRunFacet == nil || e.RunFacets.ErrorMessageRunFacet.Message != "Table not found: ingest.orders_v2" {
		t.Fatalf("error message facet %+v", e.RunFacets.ErrorMessageRunFacet)
	}
	if len(e.Inputs) != 1 || e.Inputs[0].String() != "iceberg://polaris.internal/ingest/ingest.orders" {
		t.Fatalf("inputs %+v", e.Inputs)
	}
	if len(e.Outputs) != 1 || e.Outputs[0].String() != "iceberg://polaris.internal/sales/gold.revenue" {
		t.Fatalf("outputs %+v", e.Outputs)
	}
	jt := e.Job.Facets.JobTypeJobFacet
	if jt == nil || jt.ProcessingType != "BATCH" || jt.Integration != "SPARK" {
		t.Fatalf("job type %+v", jt)
	}
}

func TestParseReadsOutputStatisticsAndParent(t *testing.T) {
	ls := lines(t, "team-sales.ndjson")
	done, err := lineage.Parse(ls[1])
	if err != nil {
		t.Fatal(err)
	}
	st := done.Outputs[0].OutputFacets.OutputStatisticsOutputDatasetFacet
	if st == nil || st.RowCount == nil || *st.RowCount != 48211 {
		t.Fatalf("output statistics %+v", st)
	}
	start, err := lineage.Parse(ls[0])
	if err != nil {
		t.Fatal(err)
	}
	p := start.RunFacets.ParentRunFacet
	if p == nil || p.Run.RunID != "01970000-0000-7000-9000-000000000002" {
		t.Fatalf("parent %+v", p)
	}
	n := start.RunFacets.NominalTimeRunFacet
	if n == nil || !n.NominalStartTime.Equal(time.Date(2026, 11, 2, 2, 0, 0, 0, time.UTC)) {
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
	ls := lines(t, "team-sales.ndjson")
	var doc map[string]any
	if err := json.Unmarshal(ls[2], &doc); err != nil { // the START of R3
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
	if p := e.RunFacets.ParentRunFacet; p == nil || p.Run.RunID != "01970000-0000-7000-9000-000000000003" {
		t.Fatalf("the good facet beside it was lost: %+v", p)
	}
	if !slices.Equal(e.Dropped, []string{"run.nominalTime"}) {
		t.Fatalf("dropped %v", e.Dropped)
	}
}

func TestKeyIsTheRunTypeAndTime(t *testing.T) {
	ls := lines(t, "team-sales.ndjson")
	parse := func(i int) lineage.Event {
		e, err := lineage.Parse(ls[i])
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	fail, again, abort := parse(3), parse(6), parse(7)
	if fail.Key() != again.Key() {
		t.Fatal("an exact repeat has another key")
	}
	if fail.Key() == abort.Key() {
		t.Fatal("another type of the same run shares the key")
	}
	// The same instant written in another zone is the same event.
	shifted := strings.Replace(string(ls[3]), `"2026-11-03T02:09:30Z"`, `"2026-11-03T03:09:30+01:00"`, 1)
	e, err := lineage.Parse([]byte(shifted))
	if err != nil {
		t.Fatal(err)
	}
	if e.Key() != fail.Key() {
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
