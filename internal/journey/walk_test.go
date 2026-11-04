// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package journey

import (
	"errors"
	"slices"
	"testing"
	"time"
)

var at = time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC)

func hop(id string) Hop {
	return Hop{ID: id, Role: RoleDataset, Kind: KindTable, KindLabel: "ICEBERG TABLE", Name: id, Team: "team-a", State: StateOK}
}

// a -> b -> c -> d, and x -> c: x is upstream of c, a sibling of b.
func chain() Graph {
	g := Graph{Hops: []Hop{hop("a"), hop("b"), hop("c"), hop("d"), hop("x")}}
	for _, e := range [][2]string{{"a", "b"}, {"b", "c"}, {"c", "d"}, {"x", "c"}} {
		g.Edges = append(g.Edges, Edge{ID: e[0] + ">" + e[1], From: e[0], To: e[1], Flow: FlowIdle})
	}
	return g
}

func ids(j Journey) []string {
	var out []string
	for _, h := range j.Hops {
		out = append(out, h.ID)
	}
	return out
}

func walk(t *testing.T, g Graph, root string, dir Direction, depth int) Journey {
	t.Helper()
	j, err := g.Walk(root, dir, depth, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(j); err != nil {
		t.Fatalf("the walk built an invalid journey: %v", err)
	}
	return j
}

func TestUpstreamStopsAtDepth(t *testing.T) {
	j := walk(t, chain(), "d", Upstream, 2)
	if got, want := ids(j), []string{"b", "c", "d", "x"}; !slices.Equal(got, want) {
		t.Fatalf("hops %v, want %v (a is at depth 3)", got, want)
	}
	b := j.Hops[0]
	if b.Beyond == nil || b.Beyond.Upstream != 1 {
		t.Fatalf("b should count a beyond the depth, got %+v", b.Beyond)
	}
	var edges []string
	for _, e := range j.Edges {
		edges = append(edges, e.ID)
	}
	if want := []string{"b>c", "c>d", "x>c"}; !slices.Equal(edges, want) {
		t.Fatalf("edges %v, want %v", edges, want)
	}
}

func TestBothDoesNotTurnRound(t *testing.T) {
	j := walk(t, chain(), "b", Both, 1)
	if got, want := ids(j), []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Fatalf("hops %v, want %v: x is upstream of a downstream hop", got, want)
	}
	c := j.Hops[2]
	if c.Beyond == nil || c.Beyond.Upstream != 0 || c.Beyond.Downstream != 1 {
		t.Fatalf("c should count d downstream and not x, which no depth reaches, got %+v", c.Beyond)
	}
}

// A count offers what a greater depth shows, so a walk that can never reach a
// neighbour does not count it.
func TestCountsOnlyWhatDepthReaches(t *testing.T) {
	g := chain()
	g.Hops = append(g.Hops, hop("y"))
	g.Edges = append(g.Edges, Edge{ID: "b>y", From: "b", To: "y", Flow: FlowIdle})

	up := walk(t, g, "c", Upstream, 1)
	for _, h := range up.Hops {
		switch h.ID {
		case "b":
			if h.Beyond == nil || h.Beyond.Upstream != 1 || h.Beyond.Downstream != 0 {
				t.Fatalf("b should count a and not its sibling y, got %+v", h.Beyond)
			}
		case "c":
			if h.Beyond != nil {
				t.Fatalf("the root of an upstream walk should not count d, got %+v", h.Beyond)
			}
		}
	}

	down := walk(t, g, "b", Downstream, 1)
	for _, h := range down.Hops {
		switch h.ID {
		case "c":
			if h.Beyond == nil || h.Beyond.Upstream != 0 || h.Beyond.Downstream != 1 {
				t.Fatalf("c should count d and not x, got %+v", h.Beyond)
			}
		case "b":
			if h.Beyond != nil {
				t.Fatalf("the root of a downstream walk should not count a, got %+v", h.Beyond)
			}
		}
	}

	both := walk(t, g, "b", Both, 1)
	if r := both.Hops[slices.IndexFunc(both.Hops, func(h Hop) bool { return h.ID == "b" })]; r.Beyond != nil {
		t.Fatalf("every neighbour of the root is in the walk, got %+v", r.Beyond)
	}
}

func TestDownstream(t *testing.T) {
	j := walk(t, chain(), "a", Downstream, 1)
	if got, want := ids(j), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Fatalf("hops %v, want %v", got, want)
	}
}

func TestCollapsedCountsNothing(t *testing.T) {
	g := chain()
	g.Hops[0] = Hop{ID: "a", Role: RoleCollapsed, Kind: KindTeam, KindLabel: "OTHER TEAM", Name: "team-b", Team: "team-b"}
	g.Edges = append(g.Edges, Edge{ID: "y>a", From: "y", To: "a", Flow: FlowIdle})
	g.Hops = append(g.Hops, hop("y"))
	j := walk(t, g, "c", Upstream, 2)
	for _, h := range j.Hops {
		if h.ID == "a" && h.Beyond != nil {
			t.Fatalf("a collapsed box counted hidden hops: %+v", h.Beyond)
		}
	}
}

func TestCauseBeyondTheWalkIsCleared(t *testing.T) {
	g := chain()
	g.Hops[3].AtRisk = &AtRisk{Cause: "a"}
	j := walk(t, g, "d", Upstream, 1)
	d := j.Hops[len(j.Hops)-1]
	if d.AtRisk == nil || d.AtRisk.Cause != "" {
		t.Fatalf("d should stay at risk with its cause beyond the walk, got %+v", d.AtRisk)
	}
}

func TestCauseInsideTheWalkIsKept(t *testing.T) {
	g := chain()
	g.Hops[3].AtRisk = &AtRisk{Cause: "b"}
	j := walk(t, g, "d", Upstream, 3)
	for _, h := range j.Hops {
		if h.ID == "d" {
			if h.AtRisk == nil || h.AtRisk.Cause != "b" {
				t.Fatalf("d should stay at risk from b, got %+v", h.AtRisk)
			}
			return
		}
	}
	t.Fatal("d is missing from the walk")
}

func TestWalkRefusals(t *testing.T) {
	if _, err := chain().Walk("nowhere", Upstream, 1, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown root: %v", err)
	}
	if _, err := chain().Walk("a", Upstream, 0, at); err == nil {
		t.Fatal("depth 0 accepted")
	}
	if _, err := chain().Walk("a", "sideways", 1, at); err == nil {
		t.Fatal("unknown direction accepted")
	}
}
