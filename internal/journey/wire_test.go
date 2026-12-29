// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"bytes"
	"encoding"
	"encoding/json"
	"flag"
	"fmt"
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

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// marshalsItself is true when encoding/json hands ty, or a pointer to it, to
// its own MarshalJSON or MarshalText, whose output the Go type does not show.
func marshalsItself(ty reflect.Type) bool {
	for _, t := range []reflect.Type{ty, reflect.PointerTo(ty)} {
		if t.Implements(jsonMarshaler) || t.Implements(textMarshaler) {
			return true
		}
	}
	return false
}

// kind names a field's JSON kind and records every struct type it reaches.
// Maps, arrays and interfaces have no kind here: the interface decodes none,
// so a field of that shape fails the test until both sides learn it. Nor do
// a []byte, sent as a base64 string, and a type that marshals itself, other
// than time.Time.
func kind(ty reflect.Type, out map[string]wireFields) (string, error) {
	switch {
	case ty.Kind() == reflect.Pointer:
		return kind(ty.Elem(), out)
	case ty == reflect.TypeFor[time.Time]():
		return "time", nil
	case marshalsItself(ty):
		return "", fmt.Errorf("%s marshals itself, so the wire shows its own encoding", ty)
	case ty.Kind() == reflect.Slice && ty.Elem().Kind() == reflect.Uint8:
		return "", fmt.Errorf("%s is sent as a base64 string", ty)
	case ty.Kind() == reflect.Slice:
		k, err := kind(ty.Elem(), out)
		return "list:" + k, err
	case ty.Kind() == reflect.Struct:
		return "object:" + ty.Name(), fields(ty, out)
	case ty.Kind() == reflect.String:
		return "string", nil
	case ty.Kind() == reflect.Bool:
		return "bool", nil
	case ty.Kind() >= reflect.Int && ty.Kind() <= reflect.Uint64:
		return "int", nil
	case ty.Kind() == reflect.Float32 || ty.Kind() == reflect.Float64:
		return "float", nil
	}
	return "", fmt.Errorf("%s: %s fields have no kind on the wire", ty, ty.Kind())
}

// fields records a struct type's fields by its Go name.
func fields(ty reflect.Type, out map[string]wireFields) error {
	if _, seen := out[ty.Name()]; seen {
		return nil
	}
	f := wireFields{Required: map[string]string{}, Optional: map[string]string{}}
	out[ty.Name()] = f
	for i := range ty.NumField() {
		sf := ty.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			return fmt.Errorf("%s.%s has no JSON name", ty.Name(), sf.Name)
		}
		o := strings.Split(opts, ",")
		// The string option sends a number or a bool as a quoted string.
		if slices.Contains(o, "string") {
			return fmt.Errorf("%s.%s: the string option changes its kind on the wire", ty.Name(), sf.Name)
		}
		k, err := kind(sf.Type, out)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", ty.Name(), sf.Name, err)
		}
		// Either option leaves the field out when it holds its zero value.
		if slices.Contains(o, "omitempty") || slices.Contains(o, "omitzero") {
			f.Optional[name] = k
		} else {
			f.Required[name] = k
		}
	}
	return nil
}

type selfJSON struct{}

func (selfJSON) MarshalJSON() ([]byte, error) { return []byte(`"x"`), nil }

type selfJSONByPointer struct{}

func (*selfJSONByPointer) MarshalJSON() ([]byte, error) { return []byte(`"x"`), nil }

type selfText int

func (selfText) MarshalText() ([]byte, error) { return []byte("x"), nil }

// TestWireKindsRefused holds each shape whose kind on the wire the Go type
// does not tell, so that none can reach wire.json under a wrong name.
func TestWireKindsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		v          any
	}{
		{"a map", "map fields have no kind", struct {
			M map[string]int `json:"m"`
		}{}},
		{"an interface", "interface fields have no kind", struct {
			I any `json:"i"`
		}{}},
		{"an array", "array fields have no kind", struct {
			A [2]int `json:"a"`
		}{}},
		{"the string option", "string option", struct {
			N int `json:"n,string"`
		}{}},
		{"the string option after omitempty", "string option", struct {
			N int `json:"n,omitempty,string"`
		}{}},
		{"bytes", "base64", struct {
			B []byte `json:"b"`
		}{}},
		{"a JSON marshaler", "marshals itself", struct {
			S selfJSON `json:"s"`
		}{}},
		{"a JSON marshaler by pointer", "marshals itself", struct {
			S selfJSONByPointer `json:"s"`
		}{}},
		{"a raw message", "marshals itself", struct {
			R json.RawMessage `json:"r"`
		}{}},
		{"a text marshaler in a list", "marshals itself", struct {
			S []selfText `json:"s,omitempty"`
		}{}},
		{"an untagged field", "no JSON name", struct{ N int }{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := kind(reflect.TypeOf(tc.v), map[string]wireFields{})
			if err == nil {
				t.Fatal("given a kind")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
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
			"side":      strs(sides),
		},
		KindsByRole:  byRole,
		SummaryRoles: strs(summaryRoles),
		Fields:       map[string]wireFields{},
	}
	for _, v := range []any{Journey{}, Change{}, Summaries{}, History{}, Alive{}} {
		if _, err := kind(reflect.TypeOf(v), w.Fields); err != nil {
			t.Fatal(err)
		}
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
