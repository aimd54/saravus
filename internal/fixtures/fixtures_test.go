// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package fixtures_test

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures"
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

func TestEverySyntheticEventIsMarkedAndValid(t *testing.T) {
	n := 0
	err := fs.WalkDir(fixtures.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(path, "rejected/") || strings.HasSuffix(path, ".md") {
			return err
		}
		var events [][]byte
		if strings.HasSuffix(path, ".ndjson") {
			events, err = fixtures.Lines(path)
		} else {
			var b []byte
			b, err = fs.ReadFile(fixtures.FS, path)
			events = [][]byte{b}
		}
		if err != nil {
			return err
		}
		for i, b := range events {
			if _, err := lineage.Parse(b); err != nil {
				t.Errorf("%s:%d: %v", path, i+1, err)
			}
			var doc any
			if err := json.Unmarshal(b, &doc); err != nil {
				return err
			}
			var ps []string
			producers(doc, &ps)
			if len(ps) == 0 {
				t.Errorf("%s:%d: no producer", path, i+1)
			}
			for _, p := range ps {
				if p != fixtures.Producer {
					t.Errorf("%s:%d: producer %q is not the synthetic one", path, i+1, p)
				}
			}
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 12 {
		t.Fatalf("%d synthetic events, want 12", n)
	}
}
