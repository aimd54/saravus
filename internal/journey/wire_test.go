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
// for each document type the fields always sent and those sent only when
// set, each with its JSON kind. It is read from the validation tables, the
// Go types and the JSON tags, so a change to any of them changes
// testdata/wire.json, which web/src/api/contract.test.ts checks the decoder
// against.
type wire struct {
	Enums        map[string][]string   `json:"enums"`
	KindsByRole  map[string][]string   `json:"kindsByRole"`
	SummaryRoles []string              `json:"summaryRoles"`
	Fields       map[string]wireFields `json:"fields"`
}

// wireFields maps each JSON name to its kind: string, int, float, bool,
// time, object:<Type> or list:<kind>.
type wireFields struct {
	Required map[string]string `json:"required"`
	Optional map[string]string `json:"optional"`
}

func strs[T ~string](vs []T) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return out
}

// kind names a field's JSON kind and records every struct type it reaches.
// Maps, arrays and interfaces have no kind here: the interface decodes none,
// so a field of that shape fails the test until both sides learn it.
func kind(t *testing.T, ty reflect.Type, out map[string]wireFields) string {
	switch {
	case ty == reflect.TypeFor[time.Time]():
		return "time"
	case ty.Kind() == reflect.Pointer:
		return kind(t, ty.Elem(), out)
	case ty.Kind() == reflect.Slice:
		return "list:" + kind(t, ty.Elem(), out)
	case ty.Kind() == reflect.Struct:
		fields(t, ty, out)
		return "object:" + ty.Name()
	case ty.Kind() == reflect.String:
		return "string"
	case ty.Kind() == reflect.Bool:
		return "bool"
	case ty.Kind() >= reflect.Int && ty.Kind() <= reflect.Uint64:
		return "int"
	case ty.Kind() == reflect.Float32 || ty.Kind() == reflect.Float64:
		return "float"
	}
	t.Fatalf("%s: %s fields have no kind on the wire", ty, ty.Kind())
	return ""
}

// fields records a struct type's fields by its Go name.
func fields(t *testing.T, ty reflect.Type, out map[string]wireFields) {
	if _, seen := out[ty.Name()]; seen {
		return
	}
	f := wireFields{Required: map[string]string{}, Optional: map[string]string{}}
	out[ty.Name()] = f
	for i := range ty.NumField() {
		sf := ty.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Fatalf("%s.%s has no JSON name", ty.Name(), sf.Name)
		}
		k := kind(t, sf.Type, out)
		// Either option leaves the field out when it holds its zero value.
		o := strings.Split(opts, ",")
		if slices.Contains(o, "omitempty") || slices.Contains(o, "omitzero") {
			f.Optional[name] = k
		} else {
			f.Required[name] = k
		}
	}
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
		kind(t, reflect.TypeOf(v), w.Fields)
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
