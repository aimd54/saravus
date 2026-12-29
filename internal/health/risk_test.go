// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
)

// riskGraph is a random graph with cycles and boxes, in which one hop in
// every bad is late or failed.
func riskGraph(r *rand.Rand, hops, edges, bad int) journey.Graph {
	var g journey.Graph
	for i := range hops {
		h := journey.Hop{ID: fmt.Sprintf("h%d", i), Role: journey.RoleJob, State: journey.StateOK}
		switch {
		case r.IntN(10) == 0:
			h.Role, h.State = journey.RoleCollapsed, ""
		case r.IntN(bad) == 0:
			h.State = []journey.State{journey.StateFailed, journey.StateLate}[r.IntN(2)]
		}
		g.Hops = append(g.Hops, h)
	}
	for range edges {
		a, b := r.IntN(hops), r.IntN(hops)
		// Most edges go one way, so that cycles are few and small.
		if a > b && r.IntN(8) != 0 {
			a, b = b, a
		}
		g.Edges = append(g.Edges, journey.Edge{From: g.Hops[a].ID, To: g.Hops[b].ID})
	}
	return g
}

// causes works out by definition what MarkRisk marks: it spreads from each
// late or failed hop in turn.
func causes(g journey.Graph) []string {
	at := map[string]int{}
	for i, h := range g.Hops {
		at[h.ID] = i
	}
	next := make([][]int, len(g.Hops))
	for _, e := range g.Edges {
		if from, to := at[e.From], at[e.To]; g.Hops[from].Role != journey.RoleCollapsed && g.Hops[to].Role != journey.RoleCollapsed {
			next[from] = append(next[from], to)
		}
	}
	spread := func(sources []int) []int {
		by := make([]int, len(g.Hops))
		for i := range by {
			by[i] = -1
		}
		queue := append([]int(nil), sources...)
		for _, s := range sources {
			by[s] = s
		}
		for ; len(queue) > 0; queue = queue[1:] {
			for _, to := range next[queue[0]] {
				if by[to] < 0 {
					by[to] = by[queue[0]]
					queue = append(queue, to)
				}
			}
		}
		return by
	}
	var bad, origins []int
	for i, h := range g.Hops {
		if h.State == journey.StateFailed || h.State == journey.StateLate {
			bad = append(bad, i)
		}
	}
	fed := map[int]bool{}
	for _, b := range bad {
		if fed[b] {
			continue
		}
		by := spread([]int{b})
		for _, other := range bad {
			fed[other] = fed[other] || other != b && by[other] >= 0
		}
	}
	for _, b := range bad {
		if !fed[b] {
			origins = append(origins, b)
		}
	}
	out := make([]string, len(g.Hops))
	for i, o := range spread(origins) {
		if o >= 0 && o != i {
			out[i] = g.Hops[o].ID
		}
	}
	return out
}

func TestRiskIsWhatEachOriginSpreads(t *testing.T) {
	marked := 0
	for seed := range uint64(5000) {
		r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: graphs for tests
		hops := 2 + r.IntN(30)
		g := riskGraph(r, hops, r.IntN(3*hops), 1+r.IntN(8))
		want := causes(g)
		health.MarkRisk(&g)
		for i, h := range g.Hops {
			got := ""
			if h.AtRisk != nil {
				got = h.AtRisk.Cause
				marked++
			}
			if got != want[i] {
				t.Fatalf("seed %d: %s is at risk from %q, want %q", seed, h.ID, got, want[i])
			}
		}
	}
	if marked < 10000 {
		t.Errorf("only %d hops at risk: the graphs test little", marked)
	}
}

// The order of the late or failed hops, not their index, decides which of
// two equally near is named, and which stands for those on one cycle.
func TestSpreadNamesTheNearestInOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		next [][]int32
		bad  []int32
		want []int32
	}{
		{"nothing late or failed", [][]int32{{1}, nil}, nil, []int32{-1, -1}},
		{"two as near, the second first", [][]int32{{2}, {2}, {3}, nil}, []int32{1, 0}, []int32{-1, -1, 1, 1}},
		{"two as near, in index order", [][]int32{{2}, {2}, {3}, nil}, []int32{0, 1}, []int32{-1, -1, 0, 0}},
		{"the nearest before the first", [][]int32{{3}, {2}, {3}, {4}, nil}, []int32{1, 0}, []int32{-1, -1, 1, 0, 0}},
		{"on one cycle, the second first", [][]int32{{1}, {0, 2}, nil}, []int32{1, 0}, []int32{1, -1, 1}},
		{"on one cycle, in index order", [][]int32{{1}, {0, 2}, nil}, []int32{0, 1}, []int32{-1, 0, 0}},
		{"one that another feeds", [][]int32{{1}, {2}, nil}, []int32{1, 0}, []int32{-1, 0, 0}},
	} {
		if got := health.Spread(tc.next, tc.bad); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func BenchmarkMarkRisk(b *testing.B) {
	for _, bad := range []int{1000, 20} {
		b.Run(fmt.Sprintf("1in%d", bad), func(b *testing.B) {
			r := rand.New(rand.NewPCG(1, 1)) //nolint:gosec // G404: a graph for a benchmark
			g := riskGraph(r, 15000, 24000, bad)
			for b.Loop() {
				health.MarkRisk(&g)
			}
		})
	}
}
