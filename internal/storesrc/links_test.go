// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// boardLinks puts all that a link may say into those of the board's hops.
func boardLinks(t *testing.T) config.Links {
	t.Helper()
	l, err := config.CompileLinks([]config.Link{
		{Label: "Job", Integration: "spark", URL: "https://tool.internal/job/{{job.name}}/{{job.namespace}}/{{team}}/{{run.id}}/{{run.engineID}}"},
		{Label: "Dataset", Match: ".*/(.*)", URL: "https://tool.internal/dataset/$1?of={{team}}"},
		{Label: "Other", Integration: "FLINK", URL: "https://tool.internal/other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// A hop has its links only for who sees it in full, whatever the journey.
func TestWhoSeesALink(t *testing.T) {
	s := storesrc.NewLevel(shared(t), health.Defaults(), time.Hour, func() time.Time { return boardNow })
	s.Linking(boardLinks(t))
	job := func(team, name string, run int) string {
		return "https://tool.internal/job/" + name + "/" + team + "/" + team + "/" + storetest.RunID(run) + "/engine%20of%20" + name
	}
	ofA := map[string]string{
		"build": job("team-a", "build", 4), "peek": job("team-a", "peek", 10),
		"a.daily": "https://tool.internal/dataset/a.daily?of=team-a", "a.events": "https://tool.internal/dataset/a.events?of=team-a",
	}
	everything := maps.Clone(ofA)
	for name, run := range map[string]int{"dag": 1, "load": 2, "relay": 3, "fix": 5, "patch": 6, "back": 8, "tail": 11, "twin": 4} {
		everything[name] = job("team-b", name, run)
	}
	for name, run := range map[string]int{"copy": 7, "board": 9} {
		everything[name] = job("team-c", name, run)
	}
	for name, team := range map[string]string{"b.raw": "team-b", "b.mid": "team-b", "b.shared": "team-b", "b.private": "team-b", "c.copy": "team-c",
		"free": "unowned", "free.far": "unowned"} {
		everything[name] = "https://tool.internal/dataset/" + name + "?of=" + team
	}
	for _, c := range []struct {
		name string
		v    view.Viewer
		// links are those of the hops seen in full, and without the names
		// of the hops seen that have none.
		links   map[string]string
		without []string
	}{
		{"a team", view.Viewer{Teams: []string{"team-a"}}, ofA, []string{"b.private", "b.shared", "free", "team-b", "team-c"}},
		{"an admin", view.Viewer{Admin: true}, everything, nil},
	} {
		got, without := map[string]string{}, map[string]bool{}
		for name := range c.links {
			_, seen := see(t, s, c.v, hops()[name].id)
			for _, h := range seen {
				if h.Detail == nil || h.Detail.Links == nil {
					without[h.Name] = true
					continue
				}
				if len(h.Detail.Links) != 1 {
					t.Errorf("to %s, %s has the links %+v", c.name, h.Name, h.Detail.Links)
				}
				got[h.Name] = h.Detail.Links[0].URL
			}
		}
		if !maps.Equal(got, c.links) {
			t.Errorf("to %s, the links are %v, want %v", c.name, got, c.links)
		}
		if names := slices.Sorted(maps.Keys(without)); !slices.Equal(names, c.without) {
			t.Errorf("to %s, the hops without a link are %q, want %q", c.name, names, c.without)
		}
	}
}

// Without a links section, no hop has one.
func TestNoLinkIsMadeUp(t *testing.T) {
	s := storesrc.NewLevel(shared(t), health.Defaults(), time.Hour, func() time.Time { return boardNow })
	_, seen := see(t, s, view.Viewer{Admin: true}, storesrc.DatasetID(tableRef("a.daily")))
	if len(seen) < 10 {
		t.Fatalf("%d hops are drawn", len(seen))
	}
	for name, h := range seen {
		if h.Role != journey.RoleCollapsed && h.Detail.Links != nil {
			t.Errorf("%s has the links %+v", name, h.Detail.Links)
		}
	}
}
