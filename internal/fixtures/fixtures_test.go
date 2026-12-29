// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/lineage"
)

// producers collects every "producer" and "_producer" value in a document.
func producers(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if s, ok := val.(string); ok && (k == "producer" || k == "_producer") {
				*out = append(*out, s)
			}
			producers(val, out)
		}
	case []any:
		for _, val := range x {
			producers(val, out)
		}
	}
}

// producersOf checks that body is a valid event and returns the producers
// it and its facets name.
func producersOf(t *testing.T, name string, body []byte) []string {
	t.Helper()
	if _, err := lineage.Parse(body); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var ps []string
	producers(doc, &ps)
	if len(ps) == 0 {
		t.Errorf("%s: no producer", name)
	}
	return ps
}

func TestTheDashboardsEventIsMarkedAndValid(t *testing.T) {
	entries, err := fs.ReadDir(fixtures.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"README.md", fixtures.Dashboard, "rejected"}) {
		t.Fatalf("synthetic holds %v", names)
	}
	b, err := fs.ReadFile(fixtures.FS, fixtures.Dashboard)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range producersOf(t, fixtures.Dashboard, b) {
		if p != fixtures.Producer {
			t.Errorf("producer %q is not the synthetic one", p)
		}
	}
}

func TestEveryRecordedEventNamesItsEngine(t *testing.T) {
	evs, err := recorded.Events(os.DirFS("recorded"))
	if err != nil {
		t.Fatal(err)
	}
	prefix := map[string]string{
		"airflow": "https://github.com/apache/airflow/tree/providers-openlineage/",
		"flink":   "https://github.com/OpenLineage/OpenLineage/tree/",
		"spark":   "https://github.com/OpenLineage/OpenLineage/tree/",
		"trino":   "https://github.com/trinodb/trino/plugin/trino-openlineage",
	}
	seen := map[string]int{}
	for _, e := range evs {
		for _, p := range producersOf(t, e.File, e.Body) {
			if prefix[e.Engine] == "" || !strings.HasPrefix(p, prefix[e.Engine]) {
				t.Errorf("%s: producer %q is not %s's", e.File, p, e.Engine)
			}
		}
		seen[e.Engine]++
	}
	if len(seen) != len(recorded.Engines) {
		t.Fatalf("events by engine: %v", seen)
	}
}
