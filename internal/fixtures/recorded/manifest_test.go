// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func TestReadPins(t *testing.T) {
	got, err := recorded.ReadPins(strings.NewReader("# a comment\n\nA=1\nB=x=y\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["A"] != "1" || got["B"] != "x=y" {
		t.Fatalf("pins %v", got)
	}
	for _, bad := range []string{"NOEQUALS\n", "=1\n", "A=1\nA=2\n", "lower=1\n"} {
		if _, err := recorded.ReadPins(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// tree is a recording with two files and a manifest that matches them
// and pins.
func tree(t *testing.T, pins map[string]string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{
		"http/0001-flink.json":      {Data: []byte(`{"eventType":"START"}`)},
		"http/0001-flink.meta.json": {Data: []byte(`{"engine":"flink"}`)},
		"log/flink.log":             {Data: []byte("line\n")},
		"README.md":                 {Data: []byte("not hashed")},
	}
	files, err := recorded.Hashes(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("hashed %d files, want 3: %v", len(files), files)
	}
	b, err := json.Marshal(recorded.Manifest{Recorded: "2026-12-06", Platform: "linux/amd64", Pins: pins, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	fsys["manifest.json"] = &fstest.MapFile{Data: b}
	return fsys
}

func TestVerifyAcceptsAMatchingTree(t *testing.T) {
	pins := map[string]string{"FLINK_IMAGE": "flink:2.3.0"}
	if errs := recorded.Verify(tree(t, pins), pins); len(errs) != 0 {
		t.Fatalf("errors %v", errs)
	}
}

func TestVerifyReportsEveryDifference(t *testing.T) {
	pins := map[string]string{"FLINK_IMAGE": "flink:2.3.0", "TRINO_IMAGE": "trinodb/trino:484"}
	for _, c := range []struct {
		name  string
		edit  func(fstest.MapFS, map[string]string) map[string]string
		wants string
	}{
		{"a pin moved", func(_ fstest.MapFS, p map[string]string) map[string]string {
			return map[string]string{"FLINK_IMAGE": "flink:2.3.1", "TRINO_IMAGE": p["TRINO_IMAGE"]}
		}, "FLINK_IMAGE"},
		{"a pin added", func(_ fstest.MapFS, p map[string]string) map[string]string {
			return map[string]string{"FLINK_IMAGE": p["FLINK_IMAGE"], "TRINO_IMAGE": p["TRINO_IMAGE"], "KAFKA_IMAGE": "k"}
		}, "pin KAFKA_IMAGE: in pins.env, not in the manifest"},
		{"a byte edited", func(f fstest.MapFS, p map[string]string) map[string]string {
			f["http/0001-flink.json"] = &fstest.MapFile{Data: []byte(`{"eventType":"STARt"}`)}
			return p
		}, "http/0001-flink.json"},
		{"a file added", func(f fstest.MapFS, p map[string]string) map[string]string {
			f["catalog/gold.revenue.json"] = &fstest.MapFile{Data: []byte(`{}`)}
			return p
		}, "file catalog/gold.revenue.json: in the tree, not in the manifest"},
		{"a file removed", func(f fstest.MapFS, p map[string]string) map[string]string {
			delete(f, "log/flink.log")
			return p
		}, "file log/flink.log: in the manifest, not in the tree"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fsys := tree(t, pins)
			now := c.edit(fsys, pins)
			errs := recorded.Verify(fsys, now)
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), c.wants) {
				t.Fatalf("errors %v, want one naming %s", errs, c.wants)
			}
		})
	}
}

func TestVerifyRefusesAnEmptyManifest(t *testing.T) {
	b, _ := json.Marshal(recorded.Manifest{Pins: map[string]string{}})
	fsys := fstest.MapFS{"manifest.json": {Data: b}}
	if errs := recorded.Verify(fsys, map[string]string{}); len(errs) == 0 {
		t.Fatal("a manifest listing no file was accepted")
	}
}
