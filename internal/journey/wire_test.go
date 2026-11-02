// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package journey

import (
	"bytes"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden file")

// wire is what the interface's decoder must agree with: every value of each
// enumeration, the kinds each role allows, the roles the home view lists, and
// for each document type which fields are always sent and which only when
// set. It is read from the validation tables and the JSON tags, so a change
// to either changes testdata/wire.json, which web/src/api/contract.test.ts
// checks the decoder against.
type wire struct {
	Enums        map[string][]string   `json:"enums"`
	KindsByRole  map[string][]string   `json:"kindsByRole"`
	SummaryRoles []string              `json:"summaryRoles"`
	Fields       map[string]wireFields `json:"fields"`
}

type wireFields struct {
	Required []string `json:"required"`
	Optional []string `json:"optional"`
}

func strs[T ~string](vs []T) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

// fields records t and every struct type reachable from it, by Go name.
func fields(t *testing.T, ty reflect.Type, out map[string]wireFields) {
	for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice {
		ty = ty.Elem()
	}
	if ty.Kind() != reflect.Struct || ty == reflect.TypeFor[time.Time]() {
		return
	}
	if _, seen := out[ty.Name()]; seen {
		return
	}
	f := wireFields{Required: []string{}, Optional: []string{}}
	out[ty.Name()] = f
	for i := range ty.NumField() {
		sf := ty.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Fatalf("%s.%s has no JSON name", ty.Name(), sf.Name)
		}
		if slices.Contains(strings.Split(opts, ","), "omitempty") {
			f.Optional = append(f.Optional, name)
		} else {
			f.Required = append(f.Required, name)
		}
		fields(t, sf.Type, out)
	}
	slices.Sort(f.Required)
	slices.Sort(f.Optional)
	out[ty.Name()] = f
}

func TestWireGolden(t *testing.T) {
	var kinds []Kind
	byRole := map[string][]string{}
	for role, ks := range kindsByRole {
		byRole[string(role)] = strs(ks)
		kinds = append(kinds, ks...)
	}
	slices.Sort(kinds)
	w := wire{
		Enums: map[string][]string{
			"direction": strs(directions),
			"role":      slices.Sorted(maps.Keys(byRole)),
			"kind":      strs(slices.Compact(kinds)),
			"state":     strs(states),
			"flow":      strs(flows),
		},
		KindsByRole:  byRole,
		SummaryRoles: strs(summaryRoles),
		Fields:       map[string]wireFields{},
	}
	for _, v := range []any{Journey{}, Summaries{}, History{}} {
		fields(t, reflect.TypeOf(v), w.Fields)
	}
	got, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "wire.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/journey -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("wire.json differs from the golden file; if the change is intended, run go test ./internal/journey -update and review the diff")
	}
}
