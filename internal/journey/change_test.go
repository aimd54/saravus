// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var changesAt = time.Date(2026, 11, 5, 2, 40, 0, 0, time.UTC)

func threeHops() Journey {
	hop := func(id string, r Role, k Kind) Hop {
		return Hop{ID: id, Role: r, Kind: k, KindLabel: "X", Name: id, Team: "team-a", State: StateOK, Figure: &Figure{Text: "ok"}}
	}
	return Journey{Root: "out", Direction: Upstream, Depth: 3, ObservedAt: changesAt,
		Hops:  []Hop{hop("in", RoleDataset, KindTable), hop("job", RoleJob, KindBatch), hop("out", RoleDataset, KindTable)},
		Edges: []Edge{{ID: "in>job", From: "in", To: "job", Flow: FlowIdle}, {ID: "job>out", From: "job", To: "out", Flow: FlowIdle}}}
}

// with gives j as f leaves a copy of it, some seconds later.
func with(j Journey, seconds int, f func(*Journey)) Journey {
	j.Hops, j.Edges = slices.Clone(j.Hops), slices.Clone(j.Edges)
	j.ObservedAt = j.ObservedAt.Add(time.Duration(seconds) * time.Second)
	f(&j)
	return j
}

func TestSentGivesWhatChanged(t *testing.T) {
	first := threeHops()
	quiet := with(first, 15, func(*Journey) {})
	failed := with(quiet, 1, func(j *Journey) {
		j.Hops[1].State, j.Hops[1].Figure = StateFailed, nil
		j.Edges[1].Flow = FlowMissing
	})
	more := with(failed, 1, func(j *Journey) {
		h := j.Hops[0]
		h.ID, h.Name = "new", "new"
		j.Hops = append(j.Hops, h)
	})
	moved := with(more, 1, func(j *Journey) { j.Hops[0], j.Hops[1] = j.Hops[1], j.Hops[0] })
	fewer := with(moved, 1, func(j *Journey) { j.Edges = j.Edges[:1] })
	last := with(fewer, 15, func(*Journey) {})
	var s Sent
	for _, c := range []struct {
		what        string
		j           Journey
		whole, none bool
		after       int
		hops, edges []string
	}{
		{what: "the first", j: first, whole: true},
		{what: "the same again", j: first, none: true},
		{what: "only the time", j: quiet, after: 0},
		{what: "a hop and an edge", j: failed, after: 1, hops: []string{"job"}, edges: []string{"job>out"}},
		{what: "the same again after a change", j: failed, none: true},
		{what: "a hop joins", j: more, whole: true},
		{what: "a hop moves", j: moved, whole: true},
		{what: "an edge leaves", j: fewer, whole: true},
		{what: "counted from the last whole", j: last, after: 0},
	} {
		got, whole, err := s.Next(c.j)
		if err != nil || whole != c.whole || (got == nil) != (c.whole || c.none) {
			t.Fatalf("%s: change %+v, whole %v, %v", c.what, got, whole, err)
		}
		if got == nil {
			continue
		}
		if got.Hops == nil || got.Edges == nil {
			t.Errorf("%s: a list is null", c.what)
		}
		var hops, edges []string
		for _, h := range got.Hops {
			hops = append(hops, h.ID)
		}
		for _, e := range got.Edges {
			edges = append(edges, e.ID)
		}
		if got.After != c.after || !got.ObservedAt.Equal(c.j.ObservedAt) || !slices.Equal(hops, c.hops) || !slices.Equal(edges, c.edges) {
			t.Errorf("%s: %+v, want after %d, hops %v, edges %v", c.what, got, c.after, c.hops, c.edges)
		}
	}
}

// testdata/changes.json holds a journey, two changes and what they make of it,
// for the interface's contract test to build the same.
func TestChangesGolden(t *testing.T) {
	from := threeHops()
	mid := with(from, 1, func(j *Journey) {
		j.Hops[1].State, j.Hops[1].Figure = StateFailed, nil
		j.Hops[2].AtRisk = &AtRisk{Cause: "job"}
		j.Edges[1].Flow = FlowMissing
	})
	to := with(mid, 15, func(j *Journey) { j.Hops[2].State = StateLate })
	doc := struct {
		From    Journey   `json:"from"`
		Changes []*Change `json:"changes"`
		To      Journey   `json:"to"`
	}{From: from, To: to}
	var s Sent
	if _, whole, err := s.Next(from); err != nil || !whole {
		t.Fatal(whole, err)
	}
	for _, j := range []Journey{mid, to} {
		if err := Validate(j); err != nil {
			t.Fatal(err)
		}
		c, _, err := s.Next(j)
		if err != nil || c == nil {
			t.Fatal(c, err)
		}
		doc.Changes = append(doc.Changes, c)
	}
	got, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "changes.json")
	if *update {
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
		t.Errorf("%s differs; run go test ./internal/journey -update and read the diff", path)
	}
}
