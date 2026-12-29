// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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

func TestHide(t *testing.T) {
	secret := hop("b1", "b")
	secret.Name, secret.State, secret.AtRisk = "secret", journey.StateFailed, &journey.AtRisk{Cause: "v1"}
	secret.Detail = &journey.Detail{Status: "failed"}
	g := journey.Graph{Hops: []journey.Hop{hop("v1", "a"), secret, hop("v2", "a")}, Edges: []journey.Edge{edge("b1", "v1"), edge("v2", "b1")}}
	got := view.Hide(g, map[string]view.Class{"v1": view.Full, "v2": view.Neighbour}, key)
	if want := []journey.Hop{hop("v1", "a"), view.Box("b1", "b"), hop("v2", "a")}; !reflect.DeepEqual(got.Hops, want) {
		t.Errorf("hops:\n got %+v\nwant %+v", got.Hops, want)
	}
	if !reflect.DeepEqual(got.Edges, g.Edges) || g.Hops[1].Name != "secret" {
		t.Errorf("edges %+v; the graph given holds %+v", got.Edges, g.Hops[1])
	}
}

// A box's ID is a pseudonym of its root, side and team.
func TestABoxIsNamedByItsPlace(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range [][]byte{key, []byte("another key")} {
		g := view.Hide(journey.Graph{}, nil, k)
		for _, root := range []string{"r1", "r2"} {
			for _, side := range []journey.Direction{journey.Upstream, journey.Downstream} {
				for _, team := range []string{"b", "c"} {
					h := g.Box(root, side, team)
					if !reflect.DeepEqual(h, view.Box(h.ID, team)) || h.ID != g.Box(root, side, team).ID || !strings.HasPrefix(h.ID, "b-") {
						t.Errorf("the box of %s %s of %s: %+v", team, side, root, h)
					}
					seen[h.ID] = true
				}
			}
		}
	}
	if len(seen) != 16 {
		t.Errorf("16 boxes have %d IDs", len(seen))
	}
}

// A hop missing from the classes is hidden.
func TestAnUnclassedHopIsHidden(t *testing.T) {
	got := view.Hide(journey.Graph{Hops: []journey.Hop{hop("secret", "x")}}, nil, key)
	if len(got.Hops) != 1 || got.Hops[0].Role != journey.RoleCollapsed {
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
		if h := view.Box("x", team); h.KindLabel != label || h.Name != team || h.Team != team {
			t.Errorf("the box of %s is %+v, want the label %q", team, h, label)
		}
	}
}
