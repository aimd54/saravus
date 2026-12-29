// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

const root = "../../"

func text(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(root + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tested gives the cells of each row of the table of tested tools, by tool.
func tested(t *testing.T) map[string][]string {
	t.Helper()
	_, section, _ := strings.Cut(text(t, "docs/compatibility.md"), "\n## Tested\n")
	section, _, _ = strings.Cut(section, "\n## ")
	rows := map[string][]string{}
	for line := range strings.Lines(section) {
		if cells := strings.Split(strings.Trim(line, "|\n"), "|"); len(cells) == 4 && !strings.HasPrefix(line, "|---") {
			rows[strings.TrimSpace(cells[0])] = cells
		}
	}
	delete(rows, "Tool")
	return rows
}

// Each tool that docs/compatibility.md calls tested has the versions that the
// harnesses and the tests run.
func TestTestedVersionsAreThePins(t *testing.T) {
	pins := map[string]string{}
	for _, name := range []string{"", "answers/", "listener/", "identity/"} {
		f, err := os.Open(root + "hack/characterize/" + name + "pins.env")
		if err != nil {
			t.Fatal(err)
		}
		p, err := recorded.ReadPins(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(pins, p)
	}
	image := func(in, pattern string) string {
		m := regexp.MustCompile(pattern).FindStringSubmatch(in)
		if m == nil {
			t.Fatalf("nothing matches %s", pattern)
		}
		return m[1]
	}
	// tag is an image's version, without what follows it.
	tag := func(pin string) string { return image(pins[pin], `:v?([0-9.]+)`) }
	jar := func(pin string) string { return image(pins[pin], `-([0-9.]+)\.jar$`) }
	want := map[string][]string{
		"Apache Flink":             {tag("FLINK_IMAGE"), jar("OPENLINEAGE_FLINK_JAR")},
		"Apache Spark":             {tag("SPARK_IMAGE"), jar("OPENLINEAGE_SPARK_JAR")},
		"Apache Airflow":           {pins["AIRFLOW_VERSION"], pins["AIRFLOW_OPENLINEAGE_PROVIDER"]},
		"Trino":                    {tag("TRINO_IMAGE")},
		"Apache Superset":          {tag("SUPERSET_IMAGE"), tag("TRINO_IMAGE")},
		"Apache Kafka":             {tag("KAFKA_IMAGE")},
		"VictoriaMetrics, vmalert": {tag("VICTORIAMETRICS_IMAGE"), tag("VMALERT_IMAGE")},
		"Apache Polaris":           {pins["POLARIS_COMMIT"][:7]},
		"Keycloak":                 {tag("KEYCLOAK_IMAGE")},
		"PostgreSQL":               {image(text(t, "Makefile"), `(?m)^POSTGRES_IMAGE := postgres:([0-9.]+)`)},
		"Kubernetes":               {image(text(t, "hack/chart/pins.env"), `(?m)^KIND_NODE_IMAGE=kindest/node:v([0-9.]+)`)},
	}
	rows := tested(t)
	if got, tools := slices.Sorted(maps.Keys(rows)), slices.Sorted(maps.Keys(want)); !slices.Equal(got, tools) {
		t.Fatalf("the page lists %q as tested, want %q", got, tools)
	}
	for tool, versions := range want {
		listed := regexp.MustCompile(`\b[0-9a-f][0-9a-f.]*\b`).FindAllString(rows[tool][1], -1)
		for _, v := range versions {
			if !slices.Contains(listed, v) {
				t.Errorf("%s: the page gives the versions%s, and %s is run", tool, rows[tool][1], v)
			}
		}
	}
}

// Each proof that the page names is a file, a test or a target that exists.
func TestTestedToolsHaveTheirProof(t *testing.T) {
	var tests strings.Builder
	err := filepath.WalkDir(root+"internal", func(name string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(name, "_test.go") {
			return err
		}
		b, err := os.ReadFile(name)
		tests.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	makefile := text(t, "Makefile")
	for tool, cells := range tested(t) {
		proofs := regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(cells[3], -1)
		if len(proofs) == 0 {
			t.Errorf("%s has no proof", tool)
		}
		for _, p := range proofs {
			target, isTarget := strings.CutPrefix(p[1], "make ")
			found := false
			switch {
			case isTarget:
				found = strings.Contains(makefile, "\n"+target+":")
			case strings.HasPrefix(p[1], "Test"):
				found = strings.Contains(tests.String(), "\nfunc "+p[1]+"(t *testing.T)")
			default:
				_, err := os.Stat(root + p[1])
				found = err == nil
			}
			if !found {
				t.Errorf("%s: there is no %s", tool, p[1])
			}
		}
	}
}
