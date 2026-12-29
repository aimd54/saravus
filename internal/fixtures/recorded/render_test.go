// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

var update = flag.Bool("update", false, "rewrite testdata/render.golden.md")

const (
	flinkKafka   = `{"eventType":"START","eventTime":"2026-12-06T10:00:00Z","producer":"p","run":{"runId":"f1aaaaaa-0000","facets":{"processing_engine":{}}},"job":{"namespace":"team-ingest","name":"ingest-orders","facets":{"jobType":{}}},"inputs":[{"namespace":"kafka://kafka:9092","name":"orders","facets":{"schema":{}}}],"outputs":[]}`
	sparkGold    = `{"eventType":"COMPLETE","eventTime":"2026-12-06T10:01:00Z","producer":"p","run":{"runId":"s1aaaaaa-0000","facets":{"parent":{"run":{"runId":"a1"},"job":{"namespace":"team-sales","name":"daily_revenue.compute_revenue"}},"nominalTime":{"nominalStartTime":"2026-12-04T00:00:00Z"}}},"job":{"namespace":"team-sales","name":"daily-revenue.append_data"},"inputs":[{"namespace":"s3://warehouse","name":"ingest/orders"}],"outputs":[{"namespace":"s3://warehouse","name":"gold/revenue","facets":{"symlinks":{"identifiers":[{"namespace":"http://polaris:8181/api/catalog","name":"gold.revenue","type":"TABLE"}]}},"outputFacets":{"outputStatistics":{"rowCount":2}}}]}`
	trinoFailing = `{"eventType":"FAIL","eventTime":"2026-12-06T10:02:00Z","producer":"p","run":{"runId":"t1aaaaaa-0000","facets":{"errorMessage":{"message":"Division by zero"}}},"job":{"namespace":"team-sales","name":"20261206_100200_00003_abcde"},"inputs":[{"namespace":"trino://trino:8080","name":"lake.gold.revenue"}],"outputs":[]}`
	revenueTable = `{"metadata":{"snapshots":[{"snapshot-id":7,"summary":{"operation":"append","added-records":"2","total-records":"2","spark.app.id":"local-1","engine-name":"spark"}}]}}`
)

func sample(t *testing.T) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{
		"http/0001-flink.json":      {Data: []byte(flinkKafka)},
		"http/0002-spark.json":      {Data: []byte(sparkGold)},
		"http/0003-trino.json":      {Data: []byte(trinoFailing)},
		"catalog/gold.revenue.json": {Data: []byte(revenueTable)},
	}
	b, err := json.Marshal(recorded.Manifest{
		Recorded: "2026-12-06",
		Platform: "linux/amd64, Docker 29.10.1",
		Pins:     map[string]string{"TRINO_IMAGE": "trinodb/trino:484", "FLINK_IMAGE": "flink:2.3.0-java21"},
		OpenRuns: []string{"flink/team-ingest/ingest-orders/f1aaaaaa-0000"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fsys["manifest.json"] = &fstest.MapFile{Data: b}
	return fsys
}

func TestRenderNamesWhatEachEngineSent(t *testing.T) {
	out, err := recorded.Render(sample(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"Recorded 2026-12-06 on linux/amd64, Docker 29.10.1.",
		"| `FLINK_IMAGE` | `flink:2.3.0-java21` |",
		"## airflow\n\nNo event was recorded.",
		"| `team-ingest/ingest-orders` | `f1aaaaaa-0000` | START |",
		"| input | `kafka://kafka:9092` | `orders` | none |",
		"| output | `s3://warehouse` | `gold/revenue` | TABLE `http://polaris:8181/api/catalog` `gold.revenue` |",
		"| `nominalTime` (run) | 1 of 1 events |",
		"| `errorMessage` (run) | 1 of 1 events |",
		"| `parent` (run) | 1 of 1 events |",
		"| `outputStatistics` (output) | 1 of 1 events |",
		"| run | `processing_engine` |",
		"| `revenue` | spark | `s3://warehouse` | `gold/revenue` |",
		"| `revenue` | trino | `trino://trino:8080` | `lake.gold.revenue` |",
		"| `gold.revenue` | 7 | append | `engine-name=spark`, `spark.app.id=local-1` |",
		"- `flink/team-ingest/ingest-orders/f1aaaaaa-0000`",
	} {
		if !bytes.Contains(out, []byte(line)) {
			t.Errorf("missing %q", line)
		}
	}
	if bytes.Contains(out, []byte("total-records")) {
		t.Error("a standard snapshot metric was listed as engine-set")
	}
}

func TestRenderMatchesTheGoldenFile(t *testing.T) {
	out, err := recorded.Render(sample(t))
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile("testdata/render.golden.md", out, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/render.golden.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("output differs from testdata/render.golden.md; run with -update and read the diff\n%s", out)
	}
	if strings.Contains(string(out), string(rune(0x2014))) {
		t.Fatal("output holds an em dash")
	}
}

func TestRenderKeepsWhatWouldBeEasyToLose(t *testing.T) {
	fsys := sample(t)
	fsys["http/0004-unknown.json"] = &fstest.MapFile{Data: []byte(`{"eventType":"COMPLETE","run":{"runId":"u1"},"job":{"namespace":"n","name":"a|b\nc"}}`)}
	fsys["http/0005-unknown.json"] = &fstest.MapFile{Data: []byte("{\"run\":{\"runId\":\"u2\"},\"job\":{\"namespace\":\"n\",\"name\":\"tick`tock\"}}")}
	fsys["catalog/gold.empty.json"] = &fstest.MapFile{Data: []byte(`{"metadata":{"snapshots":[]}}`)}
	out, err := recorded.Render(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for what, want := range map[string]string{
		"an engine outside Engines":     "\n## unknown\n\n",
		"a pipe and a line break":       "| `n/a\\|b c` | `u1` | COMPLETE |\n",
		"a backtick and no event type":  "| `` n/tick`tock `` | `u2` | no state |\n",
		"a table without any snapshots": "| `gold.empty` | none | none | none |\n",
	} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("%s: missing %q", what, want)
		}
	}
}

func TestRenderRefusesARecordingWithoutItsParts(t *testing.T) {
	for _, gone := range []string{"manifest.json", "catalog/gold.revenue.json"} {
		fsys := sample(t)
		delete(fsys, gone)
		if _, err := recorded.Render(fsys); err == nil {
			t.Errorf("rendered without %s", gone)
		}
	}
	fsys := sample(t)
	delete(fsys, "catalog/gold.revenue.json")
	fsys["catalog/notes.txt"] = &fstest.MapFile{Data: []byte("no table here")}
	if _, err := recorded.Render(fsys); err == nil {
		t.Error("rendered a catalog that holds no table")
	}
}
