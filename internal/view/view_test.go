// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package view_test

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/view"
)

var key = []byte("a key of this test")

func TestClassify(t *testing.T) {
	nodes := []view.Node{
		{ID: "a-job", Team: "a"}, {ID: "a-table", Team: "a", Dataset: true},
		{ID: "b-job", Team: "b"}, {ID: "b-table", Team: "b", Dataset: true}, {ID: "b-far", Team: "b", Dataset: true},
		{ID: "free", Team: "unowned", Dataset: true}, {ID: "free-far", Team: "unowned", Dataset: true},
		{ID: "free-job", Team: "unowned"}, {ID: "c-table", Team: "c", Dataset: true},
	}
	links := []view.Link{
		{Job: "a-job", Dataset: "b-table"}, {Job: "a-job", Dataset: "free"}, {Job: "a-job", Dataset: "a-table"},
		{Job: "b-job", Dataset: "b-table"}, {Job: "b-job", Dataset: "b-far"}, {Job: "b-job", Dataset: "a-table"}, {Job: "b-job", Dataset: "free-far"},
		{Job: "free-job", Dataset: "a-table"}, {Job: "free-job", Dataset: "c-table"},
	}
	for _, c := range []struct {
		name            string
		viewer          view.Viewer
		full, neighbour []string
	}{
		{"one team", view.Viewer{Teams: []string{"a"}}, []string{"a-job", "a-table"}, []string{"b-table", "free"}},
		{"two teams", view.Viewer{Teams: []string{"a", "b"}}, []string{"a-job", "a-table", "b-far", "b-job", "b-table"}, []string{"free", "free-far"}},
		{"no team", view.Viewer{}, nil, nil},
		{"a group that names the team of unowned hops", view.Viewer{Teams: []string{"unowned"}}, nil, nil},
		{"an admin", view.Viewer{Admin: true}, []string{"a-job", "a-table", "b-far", "b-job", "b-table", "c-table", "free", "free-far", "free-job"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := map[view.Class][]string{}
			classes := view.Classify(nodes, links, c.viewer)
			for _, id := range slices.Sorted(maps.Keys(classes)) {
				got[classes[id]] = append(got[classes[id]], id)
			}
			if !slices.Equal(got[view.Full], c.full) || !slices.Equal(got[view.Neighbour], c.neighbour) {
				t.Fatalf("full %v, neighbours %v; want %v, %v", got[view.Full], got[view.Neighbour], c.full, c.neighbour)
			}
		})
	}
}

func hop(id, team string) journey.Hop {
	return journey.Hop{ID: id, Role: journey.RoleDataset, Kind: journey.KindTable, KindLabel: "TABLE", Name: "name of " + id, Team: team, State: journey.StateFailed}
}

func edge(from, to string) journey.Edge {
	return journey.Edge{ID: from + ">" + to, From: from, To: to, Flow: journey.FlowMissing}
}

func TestCollapse(t *testing.T) {
	// b1 and b2 are joined; b3 is apart; c1 sits between b2 and b3. The box
	// of b1 and b2 both feeds v1 and is fed by it.
	g := journey.Graph{
		Hops: []journey.Hop{hop("b2", "b"), hop("v1", "a"), hop("b1", "b"), hop("c1", "c"), hop("b3", "b"), hop("v2", "a")},
		Edges: []journey.Edge{edge("b1", "b2"), edge("b1", "v1"), edge("b2", "v1"), edge("v1", "b1"), edge("v1", "v2"),
			edge("b2", "c1"), edge("c1", "b3")},
	}
	classes := map[string]view.Class{"v1": view.Full, "v2": view.Neighbour}
	got := view.Collapse(g, classes, key)
	b, b3, c := view.Pseudonym(key, "b", "b1"), view.Pseudonym(key, "b", "b3"), view.Pseudonym(key, "b", "c1")
	box := func(id, team string) journey.Hop {
		return journey.Hop{ID: id, Role: journey.RoleCollapsed, Kind: journey.KindTeam, KindLabel: "OTHER TEAM", Name: team, Team: team}
	}
	boxes := []journey.Hop{box(min(b, b3), "b"), box(max(b, b3), "b"), box(c, "c")}
	if want := append([]journey.Hop{hop("v1", "a"), hop("v2", "a")}, boxes...); !reflect.DeepEqual(got.Hops, want) {
		t.Errorf("hops:\n got %+v\nwant %+v", got.Hops, want)
	}
	if got.Edges[0] != edge("v1", "v2") {
		t.Errorf("the visible edge is %+v", got.Edges[0])
	}
	var ids []string
	for _, e := range got.Edges[1:] {
		ids = append(ids, e.ID)
		if e.Flow != journey.FlowIdle || e.ID != e.From+">"+e.To {
			t.Errorf("an edge of a box: %+v", e)
		}
	}
	want := []string{b + ">v1", "v1>" + b, b + ">" + c, c + ">" + b3}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("edges of boxes %v, want %v", ids, want)
	}
	if other := view.Collapse(g, classes, []byte("another key")); slices.ContainsFunc(other.Hops, func(h journey.Hop) bool { return h.ID == b }) {
		t.Error("another key gave a box the same ID")
	}
}

func TestCollapseLeavesAGraphWithNothingHiddenAsItIs(t *testing.T) {
	g := journey.Graph{Hops: []journey.Hop{hop("b", "x"), hop("a", "x")}, Edges: []journey.Edge{edge("b", "a")}}
	got := view.Collapse(g, map[string]view.Class{"a": view.Full, "b": view.Full}, key)
	if !reflect.DeepEqual(got, g) {
		t.Fatalf("got %+v", got)
	}
}

// A hop missing from the classes is hidden.
func TestAnUnclassedHopIsHidden(t *testing.T) {
	got := view.Collapse(journey.Graph{Hops: []journey.Hop{hop("secret", "x")}}, nil, key)
	if len(got.Hops) != 1 || got.Hops[0].Role != journey.RoleCollapsed || strings.Contains(got.Hops[0].ID, "secret") {
		t.Fatalf("got %+v", got.Hops)
	}
}

// Should two hops share an ID, the one the viewer sees less of decides
// for both.
func TestASharedIDShowsNoMoreThanEitherHop(t *testing.T) {
	mine, theirs := view.Node{ID: "same", Team: "a"}, view.Node{ID: "same", Team: "b"}
	links := []view.Link{{Job: "same", Dataset: "b-table"}}
	table := view.Node{ID: "b-table", Team: "b", Dataset: true}
	for _, nodes := range [][]view.Node{{mine, theirs, table}, {theirs, mine, table}} {
		got := view.Classify(nodes, links, view.Viewer{Teams: []string{"a"}})
		if got["same"] != view.Hidden || got["b-table"] != view.Hidden {
			t.Errorf("%v: classed %v", nodes, got)
		}
	}
}

// A pseudonym is its prefix and 32 hexadecimal digits.
func TestAPseudonymHolds128Bits(t *testing.T) {
	got := view.Pseudonym(key, "b", "b1")
	if len(got) != len("b-")+32 || strings.Trim(got[2:], "0123456789abcdef") != "" {
		t.Errorf("got %q", got)
	}
}

func TestABoxSaysWhetherATeamOwnsIt(t *testing.T) {
	for team, label := range map[string]string{"team-b": "OTHER TEAM", owner.Unowned: "NO OWNER"} {
		got := view.Collapse(journey.Graph{Hops: []journey.Hop{hop("x", team)}}, nil, key)
		if h := got.Hops[0]; h.KindLabel != label || h.Name != team || h.Team != team {
			t.Errorf("the box of %s is %+v, want the label %q", team, h, label)
		}
	}
}
