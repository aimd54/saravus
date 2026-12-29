// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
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

// lastWrite is a catalog where every table was last written by the Flink
// job of one ID.
type lastWrite struct{ id string }

func (lastWrite) Stream(context.Context, view.Credential, string, string) (health.StreamAnswers, []journey.Number) {
	return health.StreamAnswers{}, nil
}
func (lastWrite) Lag(context.Context, view.Credential, string, string) health.Answer {
	return health.Answer{}
}
func (l lastWrite) Table(context.Context, view.Credential, lineage.Ref) health.Snapshots {
	at := boardNow.Add(-time.Minute)
	return health.Snapshots{Asked: true, Found: true, Last: &at, EngineID: l.id, Engine: "flink", Log: []time.Time{at}}
}

func TestLinksToARun(t *testing.T) { linksToARun(t, memory.New()) }

// linksToARun gives each engine's job a link to its last run, and checks
// that only Flink's ID makes a job the writer of a table.
func linksToARun(t *testing.T, st store.Store) {
	const flinkID, dagRun, app, query = "e3e2fec7cd98b33e3d5e1cf2e9445709", "scheduled__2026-12-13T00:00:00+00:00", "app-20261213000102-0007", "20261215_160357_00004_izzmi"
	at := boardNow.Add(-time.Hour)
	n := 0
	record := func(name, integration, engineID string, run int, typ lineage.Type, above *store.RunUpdate) {
		t.Helper()
		n++
		r := store.Record{Key: fmt.Sprint(n), ReceivedAt: at, Time: at.Add(time.Duration(n) * time.Second), Team: "team-a", Raw: []byte("{}"),
			Job:      &store.JobClaim{Ref: jobRef("team-a", name), Kind: store.Batch, Integration: integration},
			Run:      &store.RunUpdate{ID: storetest.RunID(run), Type: typ, EngineID: engineID},
			Datasets: []store.Dataset{{Ref: tableRef("a.daily"), Team: "team-a"}},
			Edges:    []store.EdgeClaim{{Dataset: tableRef("a.daily"), Access: store.Writes}}}
		if above != nil {
			r.Run.Parent, r.Run.ParentJob = above.Parent, above.ParentJob
		}
		if ok, err := st.Record(ctx, r); err != nil || !ok {
			t.Fatalf("recording %s: %v %v", name, ok, err)
		}
	}
	record("stream", "FLINK", flinkID, 1, lineage.Start, nil)
	record("query", "TRINO", store.EngineID("TRINO", query), 2, lineage.Start, nil)
	record("query", "TRINO", "", 2, lineage.Complete, nil)
	record("app", "SPARK", store.EngineID("SPARK", app), 3, lineage.Start, nil)
	record("app", "SPARK", "", 3, lineage.Complete, nil)
	record("app", "SPARK", "", 9, lineage.Start, nil)
	// A DAG, its task, and the Spark application the task runs, which has
	// the DAG's name.
	record("dag", "AIRFLOW", store.EngineID("AIRFLOW", dagRun), 4, lineage.Start, nil)
	record("dag.task", "AIRFLOW", store.EngineID("AIRFLOW", dagRun), 5, lineage.Start, &store.RunUpdate{Parent: storetest.RunID(4), ParentJob: jobRef("team-a", "dag")})
	record("dag", "SPARK", store.EngineID("SPARK", app), 6, lineage.Start, &store.RunUpdate{Parent: storetest.RunID(5), ParentJob: jobRef("team-a", "dag.task")})

	var entries []config.Link
	for _, tool := range []string{"FLINK", "TRINO", "SPARK", "AIRFLOW"} {
		entries = append(entries, config.Link{Label: tool, Integration: tool, URL: "https://tool.internal/" + tool + "/{{run.engineID}}"})
	}
	links, err := config.CompileLinks(entries)
	if err != nil {
		t.Fatal(err)
	}
	draw := func(written string) map[string]journey.Hop {
		s := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
		s.Linking(links)
		_, hops := see(t, s.Reading(lastWrite{written}, time.Second), view.Everything(), storesrc.DatasetID(tableRef("a.daily")))
		return hops
	}
	check := func(hops map[string]journey.Hop, want map[string]string) {
		t.Helper()
		for name, url := range want {
			var got string
			if l := hops[name].Detail.Links; len(l) > 0 {
				got = l[0].URL
			}
			if got != url {
				t.Errorf("%s links to %q, want %q", name, got, url)
			}
		}
	}
	const airflow = "https://tool.internal/AIRFLOW/scheduled__2026-12-13T00%3A00%3A00%2B00%3A00"
	check(draw(""), map[string]string{
		"stream": "https://tool.internal/FLINK/" + flinkID, "query": "https://tool.internal/TRINO/" + query, "dag.task": airflow,
		"app": "", // its last run gave no ID
		"dag": "", // its last run is Airflow's, and its integration Spark's
	})
	record("dag", "SPARK", "", 6, lineage.Complete, nil)
	record("dag", "AIRFLOW", "", 4, lineage.Complete, nil)
	check(draw(""), map[string]string{"dag": airflow})

	if got := draw(flinkID)["a.daily"].Detail.Status; !strings.Contains(got, "by stream") {
		t.Errorf("written by the Flink job, a.daily says %q", got)
	}
	unknown := draw("no job's")["a.daily"]
	if !strings.Contains(unknown.Detail.Status, "by flink") {
		t.Errorf("written by an unknown job, a.daily says %q", unknown.Detail.Status)
	}
	for _, id := range []string{dagRun, app, query, "AIRFLOW/" + dagRun, "SPARK/" + app, "TRINO/" + query, "trino/" + query} {
		if got := draw(id)["a.daily"]; !reflect.DeepEqual(got, unknown) {
			t.Errorf("written under the ID %s, a.daily says %+v, want %+v", id, got.Detail, unknown.Detail)
		}
	}
}
