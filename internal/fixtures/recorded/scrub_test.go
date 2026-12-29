// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"slices"
	"testing"
	"testing/fstest"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func TestLeaksFindsAPlantedValue(t *testing.T) {
	fsys := fstest.MapFS{
		"http/0001-spark.json":      {Data: []byte(`{"cwd":"/home/alice/work"}`)},
		"log/flink.log":             {Data: []byte("clean\n")},
		"catalog/gold.revenue.json": {Data: []byte(`{}`)},
		"manifest.json":             {Data: []byte(`{"platform":"host-7"}`)},
	}
	leaks, searched, err := recorded.Leaks(fsys, []string{"/home/alice", "host-7"})
	if err != nil {
		t.Fatal(err)
	}
	if searched != 4 {
		t.Fatalf("searched %d files, want 4", searched)
	}
	want := []string{"http/0001-spark.json: /home/alice", "manifest.json: host-7"}
	if !slices.Equal(leaks, want) {
		t.Fatalf("leaks %v, want %v", leaks, want)
	}
}

func TestLeaksRefusesASearchForNothing(t *testing.T) {
	fsys := fstest.MapFS{"log/flink.log": {Data: []byte("x")}}
	if _, _, err := recorded.Leaks(fsys, nil); err == nil {
		t.Fatal("no needle was accepted")
	}
	if _, _, err := recorded.Leaks(fsys, []string{"ab"}); err == nil {
		t.Fatal("a two-byte needle was accepted")
	}
	if _, _, err := recorded.Leaks(fstest.MapFS{}, []string{"alice"}); err == nil {
		t.Fatal("an empty tree was accepted")
	}
}
