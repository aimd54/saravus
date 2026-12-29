// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// drawing is a graph of paths written as "a b x:1 c": each hop feeds the
// next. A name with a colon is a hidden hop of the team before it.
func drawing(paths ...string) Graph {
	g := Graph{Box: func(root string, side Direction, team string) Hop {
		return Hop{ID: fmt.Sprintf("[%s %s]", side, team), Role: RoleCollapsed, Kind: KindTeam, KindLabel: "OTHER TEAM", Name: team, Team: team}
	}}
	known := map[string]bool{}
	for _, p := range paths {
		last := ""
		for id := range strings.FieldsSeq(p) {
			if !known[id] {
				known[id] = true
				h := hop(id)
				if team, _, hidden := strings.Cut(id, ":"); hidden {
					h = Hop{ID: id, Role: RoleCollapsed, Kind: KindTeam, Name: team, Team: team}
				}
				g.Hops = append(g.Hops, h)
			}
			if last != "" {
				g.Edges = append(g.Edges, Edge{ID: last + ">" + id, From: last, To: id, Flow: FlowFlowing})
			}
			last = id
		}
	}
	return g
}

// says writes a journey as its hops, those of a box that continues marked
// with a plus, and its edges.
func says(t *testing.T, g Graph, root string, dir Direction, depth int, through ...Through) string {
	t.Helper()
	j, err := g.Walk(root, dir, depth, at, through...)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(j); err != nil {
		t.Fatalf("the walk built an invalid journey: %v", err)
	}
	var words []string
	for _, h := range j.Hops {
		w := h.ID
		if h.Box != nil && h.Box.Continues {
			w += "+"
		}
		if h.Beyond != nil {
			w += fmt.Sprintf("(%d,%d)", h.Beyond.Upstream, h.Beyond.Downstream)
		}
		words = append(words, w)
	}
	words = append(words, "|")
	for _, e := range j.Edges {
		words = append(words, e.ID)
		if box := strings.Contains(e.ID, "["); box != (e.Flow == FlowIdle) {
			t.Errorf("edge %s is %s", e.ID, e.Flow)
		}
	}
	return strings.Join(words, " ")
}

func TestAWalkStopsAtABox(t *testing.T) {
	up, down := Through{Upstream, "x"}, Through{Downstream, "x"}
	for _, c := range []struct {
		name    string
		g       Graph
		root    string
		dir     Direction
		depth   int
		through []Through
		want    string
	}{
		{"one box for a team's hops, wherever they sit", drawing("a x:1 b d", "x:2 c d"), "d", Upstream, 5, nil,
			"b d c [upstream x]+ | b>d c>d [upstream x]>b [upstream x]>c"},
		{"a box is one step of depth", drawing("a x:1 b d"), "d", Upstream, 1, nil, "b(1,0) d | b>d"},
		{"nothing behind it", drawing("x:1 x:2 b"), "b", Upstream, 5, nil, "b [upstream x] | [upstream x]>b"},
		{"another team's hidden hops end the search", drawing("a y:1 x:1 b"), "b", Upstream, 5, nil, "b [upstream x] | [upstream x]>b"},
		{"what is drawn already does not count", drawing("a x:1 b", "a b"), "b", Upstream, 5, nil, "a b [upstream x] | a>b [upstream x]>b"},
		{"the search goes in the box's direction", drawing("x:1 b", "x:1 a"), "b", Upstream, 5, nil, "b [upstream x] | [upstream x]>b"},
		{"a team on both sides is two boxes", drawing("b x:1 b", "x:1 c", "a x:1"), "b", Both, 5, nil,
			"b [upstream x]+ [downstream x]+ | [upstream x]>b b>[downstream x]"},
		{"only the side walked has a box", drawing("b x:1 b"), "b", Downstream, 5, nil, "b [downstream x] | b>[downstream x]"},
		{"a team counts once among the hops left out", drawing("x:1 b d", "x:2 b", "y:1 b", "a b"), "d", Upstream, 1, nil, "b(3,0) d | b>d"},
		{"a hop at the greatest depth joins a drawn box", drawing("x:1 d", "x:2 b d", "a x:2"), "d", Upstream, 1, nil,
			"d b [upstream x]+ | b>d [upstream x]>d [upstream x]>b"},
		{"opening draws the next hops alone", drawing("z a x:1 b", "y:1 a"), "b", Upstream, 5, []Through{up}, "a b [upstream x] | a>[upstream x] [upstream x]>b"},
		{"opening downstream", drawing("b x:1 x:2 a z"), "b", Downstream, 5, []Through{down}, "b a [downstream x] | b>[downstream x] [downstream x]>a"},
		{"edges between drawn hops are drawn", drawing("a c x:1 b", "a x:1"), "b", Upstream, 5, []Through{up},
			"a c b [upstream x] | a>c a>[upstream x] c>[upstream x] [upstream x]>b"},
		{"boxes come by team, whatever they hide", drawing("x:1 b", "x:2 b", "y:1 b"), "b", Upstream, 1, nil,
			"b [upstream x] [upstream y] | [upstream x]>b [upstream y]>b"},
		{"what matches no box", drawing("a x:1 b"), "b", Upstream, 5, []Through{down, {Upstream, "y"}, {Upstream, ""}, {}, {Both, "x"}}, "b [upstream x]+ | [upstream x]>b"},
		{"a box named twice", drawing("a x:1 b"), "b", Upstream, 5, []Through{up, up}, "a b [upstream x] | a>[upstream x] [upstream x]>b"},
		{"a hop behind two opened boxes", drawing("a x:1 b", "a y:1 b"), "b", Upstream, 5, []Through{{Upstream, "y"}, up},
			"a b [upstream x] [upstream y] | a>[upstream x] [upstream x]>b a>[upstream y] [upstream y]>b"},
		{"what another box shows does not continue this one", drawing("a x:1 b", "a y:1 b"), "b", Upstream, 5, []Through{up},
			"a b [upstream x] [upstream y] | a>[upstream x] [upstream x]>b [upstream y]>b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := says(t, c.g, c.root, c.dir, c.depth, c.through...); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func opened(t *testing.T, g Graph) (names []string, more bool) {
	t.Helper()
	j, err := g.Walk("root", Upstream, 1, at, Through{Upstream, "x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range j.Hops {
		if h.Box != nil {
			more = h.Box.Continues
		} else if h.ID != "root" && h.ID != "near" {
			names = append(names, h.Name)
		}
	}
	return names, more
}

// The nearest are drawn first; of those as near, the first by name.
func TestAnOpenedBoxShowsTwentyHops(t *testing.T) {
	paths := []string{"x:2 x:1 root"}
	var want []string
	for i := range 18 {
		paths = append(paths, fmt.Sprintf("near%02d x:1", i))
		want = append(want, fmt.Sprintf("near%02d", i))
	}
	far := []string{"e x:2", "c x:2", "a x:2", "d x:2", "b x:2"}
	names, more := opened(t, drawing(append(slices.Clone(far), paths...)...))
	slices.Sort(names)
	if got := append([]string{"a", "b"}, want...); !slices.Equal(names, got) || !more {
		t.Errorf("drew %v, more %v; want %v and more", names, more, got)
	}
	if names, more = opened(t, drawing(append(far[2:4:4], paths...)...)); len(names) != 20 || more {
		t.Errorf("of 20 hops, drew %d, more %v", len(names), more)
	}
}

func TestTheSearchBehindABoxStops(t *testing.T) {
	// The last hidden hop feeds two of the hops drawn, and counts once.
	behind := func(hidden int) Graph {
		path := []string{"a"}
		for i := range hidden {
			path = append(path, fmt.Sprintf("x:%d", i))
		}
		return drawing(strings.Join(append(path, "root"), " "), path[hidden]+" near root")
	}
	for _, c := range []struct {
		hidden int
		shown  []string
		more   bool
	}{{20_000, []string{"a"}, false}, {20_001, nil, true}} {
		if names, more := opened(t, behind(c.hidden)); !slices.Equal(names, c.shown) || more != c.more {
			t.Errorf("behind %d hidden hops: drew %v, more %v; want %v, %v", c.hidden, names, more, c.shown, c.more)
		}
	}
}

func TestParseThrough(t *testing.T) {
	for s, want := range map[string]Through{"upstream:team-a": {Upstream, "team-a"}, "downstream:a:b": {Downstream, "a:b"}} {
		if got, ok := ParseThrough(s); !ok || got != want {
			t.Errorf("%q: %+v, %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "upstream", "upstream:", ":team-a", "both:team-a", "team-a"} {
		if got, ok := ParseThrough(s); ok {
			t.Errorf("%q was read as %+v", s, got)
		}
	}
}
