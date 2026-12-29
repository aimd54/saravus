// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// streamed is a journey as a stream sends it first, then what each other set
// of answers changes in it.
type streamed struct {
	Journey journey.Journey            `json:"journey"`
	Changes map[string]*journey.Change `json:"changes"`
}

// then adds what a stream that sent s.Journey sends when the journey is j.
func (s *streamed) then(t *testing.T, name string, j journey.Journey) {
	t.Helper()
	var sent journey.Sent
	if _, _, err := sent.Next(s.Journey); err != nil {
		t.Fatal(err)
	}
	c, whole, err := sent.Next(j)
	if err != nil || whole || c == nil || len(c.Hops) == 0 {
		t.Fatalf("change %+v, whole %v, %v; want one that holds hops", c, whole, err)
	}
	if s.Changes == nil {
		s.Changes = map[string]*journey.Change{}
	}
	s.Changes[name] = c
}

// marksOf gives the marks of j by the kind and name of their hop, or by the
// hop's name and the label of a number.
func marksOf(j journey.Journey) map[string]string {
	word := map[bool]string{true: "refused", false: "failed"}
	out := map[string]string{}
	for _, h := range j.Hops {
		if h.Detail == nil {
			continue
		}
		var all []string
		for _, n := range h.Detail.NoAnswer {
			all = append(all, n.From+" "+word[n.Refused])
		}
		if len(all) > 0 {
			out[h.KindLabel+" "+h.Name] = strings.Join(all, ", ")
		}
		for _, n := range h.Detail.Numbers {
			if n.Refused || n.Failed {
				out[h.Name+" "+n.Label] = word[n.Refused]
			}
		}
	}
	return out
}

// fixedIDs gives each box an ID that does not come from a key drawn at start.
func fixedIDs(j journey.Journey) journey.Journey {
	ids := map[string]string{}
	for i, h := range j.Hops {
		ids[h.ID] = h.ID
		if h.Box != nil {
			ids[h.ID] = "b-" + string(h.Box.Side) + "-" + h.Team
		}
		j.Hops[i].ID = ids[h.ID]
	}
	for i, e := range j.Edges {
		e.From, e.To = ids[e.From], ids[e.To]
		e.ID = e.From + ">" + e.To
		j.Edges[i] = e
	}
	return j
}

// byQuestion answers each question by what it asks, such as "ALERTS" or
// "lag flow", and otherwise as other does.
func byQuestion(other http.HandlerFunc, by map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		what, rest, _ := strings.Cut(r.Form.Get("query"), "{")
		_, job, _ := strings.Cut(rest, `stream_job="`)
		job, _, _ = strings.Cut(job, `"`)
		for _, k := range []string{what + " " + job, what} {
			if h, ok := by[k]; ok {
				h(w, r)
				return
			}
		}
		other(w, r)
	}
}

// mixed is a journey whose states come from its runs. Teams a and b are the
// viewer's; c writes b's table.
//
//	hourly -> a.hourly -> flow -> a.out, feed (c) -> b.fed -> flow
//	a.topic -> flow, a.topic -> meter
//
// hourly keeps its pace, and the stream flow has failed.
func mixed(t *testing.T) store.Store {
	b := &board{t: t, st: memory.New(), topics: map[string]bool{"a.topic": true},
		team: map[string]string{"a.topic": "team-a", "a.hourly": "team-a", "a.out": "team-a", "b.fed": "team-b"}}
	id := storetest.RunID
	for i := range 9 {
		b.run("team-a", "hourly", store.Batch, id(20+i), boardNow.Add(time.Duration(i-8)*time.Hour-time.Minute), nil, []string{"a.hourly"}, lineage.Complete, "", "")
	}
	at := boardNow.Add(-time.Hour)
	b.run("team-c", "feed", store.Batch, id(1), at, nil, []string{"b.fed"}, lineage.Complete, "", "")
	b.run("team-a", "flow", store.Stream, id(2), at, []string{"a.topic", "a.hourly", "b.fed"}, []string{"a.out"}, lineage.Fail, "flow-reason", "")
	b.run("team-a", "meter", store.Stream, id(3), at, []string{"a.topic"}, nil, lineage.Start, "", "")
	return b.st
}

// A read that was refused is marked on every hop shown in full, whatever its
// reason says: for a 401, a 403 or a token the provider refuses. One that
// failed is marked where it can take a value away.
// web/src/journey/refused.test.tsx reads what is sent.
func TestReadsWithoutAnAnswerAreMarked(t *testing.T) {
	forbidden, broken := status(http.StatusForbidden, ""), status(http.StatusInternalServerError, "{}")
	noTable := answers.Handler("catalog/table-refused")
	table := ingestOnly(movedTable(t))
	late := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1797523112,"3000"]}]}}`)
	}
	admin := view.Viewer{Admin: true, As: alice{}}
	person := func(metrics, catalog http.HandlerFunc) *adapters {
		return &adapters{metrics: metrics, catalog: catalog, asViewer: true, audiences: true}
	}
	only := func(what string, h http.HandlerFunc) http.HandlerFunc {
		return byQuestion(metricsAnswers, map[string]http.HandlerFunc{what: h})
	}
	type marks = map[string]string
	const stream, topic, ingest = "FLINK ingest-orders", "KAFKA TOPIC ingest.orders", "ICEBERG TABLE ingest.orders"
	const gold = "ICEBERG TABLE gold.revenue"
	noMetrics := marks{stream: "checkpoints refused, alerts refused", topic: "lag refused", "ingest-orders restarts": "refused"}
	noCatalog := marks{ingest: "catalog refused", gold: "catalog refused"}
	everything := maps.Clone(noMetrics)
	maps.Copy(everything, noCatalog)

	out := map[string]*streamed{"own": {}, "late": {}, "neighbour": {}, "mixed": {}}
	check := func(t *testing.T, j journey.Journey, want marks) {
		t.Helper()
		if got := marksOf(j); !maps.Equal(got, want) {
			t.Errorf("marked %v, want %v", got, want)
		}
	}
	out["own"].Journey = dashboardAs(t, source(t, person(metricsAnswers, table)), admin)
	check(t, out["own"].Journey, marks{})
	for name, tc := range map[string]struct {
		a    *adapters
		as   view.Viewer
		want marks
	}{
		"metrics refused":  {person(forbidden, table), admin, noMetrics},
		"catalog refused":  {person(metricsAnswers, noTable), admin, noCatalog},
		"number refused":   {person(only("restarts", forbidden), table), admin, marks{"ingest-orders restarts": "refused"}},
		"number down":      {person(only("restarts", broken), table), admin, marks{"ingest-orders restarts": "failed"}},
		"exchange refused": {person(metricsAnswers, table), view.Viewer{Admin: true, As: alice{refuse: true}}, everything},
		"own token refused": {&adapters{metrics: status(http.StatusUnauthorized, ""), catalog: noTable},
			view.Everything(), everything},
		"checkpoints down, alerts refused": {person(byQuestion(metricsAnswers, map[string]http.HandlerFunc{"age": broken, "ALERTS": forbidden}), table), admin,
			marks{stream: "checkpoints failed, alerts refused"}},
		"metrics down": {person(broken, table), admin,
			marks{stream: "checkpoints failed, alerts failed", topic: "lag failed", "ingest-orders restarts": "failed"}},
		"catalog down": {person(metricsAnswers, broken), admin, marks{ingest: "catalog failed", gold: "catalog failed"}},
		"no audience":  {&adapters{metrics: metricsAnswers, catalog: table, asViewer: true}, admin, marks{}},
	} {
		t.Run(name, func(t *testing.T) {
			j := dashboardAs(t, source(t, tc.a), tc.as)
			check(t, j, tc.want)
			out["own"].then(t, name, j)
		})
	}

	out["late"].Journey = dashboardAs(t, source(t, person(only("age", late), table)), admin)
	t.Run("alerts refused beside a late checkpoint", func(t *testing.T) {
		j := dashboardAs(t, source(t, person(byQuestion(metricsAnswers, map[string]http.HandlerFunc{"age": late, "ALERTS": forbidden}), table)), admin)
		check(t, j, marks{stream: "alerts refused"})
		out["late"].then(t, "alerts refused", j)
	})

	// as gives the journey of a table as a person of teams sees it.
	as := func(t *testing.T, s *storesrc.Level, a *adapters, root string, teams ...string) journey.Journey {
		t.Helper()
		j, _ := see(t, s.Reading(a.reader(t), adapterTimeout), view.Viewer{Teams: teams, As: alice{}}, storesrc.DatasetID(tableRef(root)))
		return fixedIDs(j)
	}
	level := func(st store.Store) *storesrc.Level {
		return storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
	}

	// Another team's table, which a job of the viewer's team reads.
	s := level(shared(t))
	out["neighbour"].Journey = as(t, s, person(broken, movedTable(t)), "a.daily", "team-a")
	for name, tc := range map[string]struct {
		catalog http.HandlerFunc
		want    string
	}{"catalog refused": {noTable, "catalog refused"}, "catalog down": {broken, "catalog failed"}} {
		t.Run("another team's table, "+name, func(t *testing.T) {
			j := as(t, s, person(broken, tc.catalog), "a.daily", "team-a")
			check(t, j, marks{"ICEBERG TABLE a.daily": tc.want, "ICEBERG TABLE b.shared": tc.want})
			for _, h := range j.Hops {
				if h.Box != nil && h.Detail != nil {
					t.Errorf("the box of %s has a detail: %+v", h.Team, h.Detail)
				}
			}
			out["neighbour"].then(t, name, j)
		})
	}

	s = level(mixed(t))
	quiet := byQuestion(metricsAnswers, map[string]http.HandlerFunc{
		"age": answers.Handler("http/checkpoint-age"), "ALERTS": answers.Handler("http/nothing"),
		"lag": answers.Handler("http/lag"), "restarts": answers.Handler("http/restarts"),
	})
	const flow, hourly, events, fed = "SPARK flow", "ICEBERG TABLE a.hourly", "ICEBERG TOPIC a.topic", "ICEBERG TABLE b.fed"
	catalog := movedTable(t)
	refusing := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tables/hourly") {
			noTable(w, r)
			return
		}
		catalog(w, r)
	}
	both := []string{"team-a", "team-b"}
	out["mixed"].Journey = as(t, s, person(quiet, catalog), "a.out", both...)
	check(t, out["mixed"].Journey, marks{})
	for name, tc := range map[string]struct {
		metrics, catalog http.HandlerFunc
		want             marks
		// words are in the reason, or none is there.
		hop, words string
	}{
		"alerts refused": {byQuestion(quiet, map[string]http.HandlerFunc{"ALERTS flow": forbidden}), catalog, marks{flow: "alerts refused"}, "flow", "flow-reason"},
		"table refused":  {quiet, refusing, marks{hourly: "catalog refused"}, "a.hourly", ""},
		"a lag refused, another down": {byQuestion(quiet, map[string]http.HandlerFunc{"lag flow": broken, "lag meter": forbidden}), catalog,
			marks{events: "lag refused"}, "a.topic", "metrics unavailable for flow: the metrics API answered 500: "},
	} {
		t.Run(name, func(t *testing.T) {
			j := as(t, s, person(tc.metrics, tc.catalog), "a.out", both...)
			check(t, j, tc.want)
			for _, h := range j.Hops {
				if h.Name == tc.hop && h.Detail.Reason != tc.words {
					t.Errorf("%s: the reason is %q, want %q", h.Name, h.Detail.Reason, tc.words)
				}
			}
			out["mixed"].then(t, name, j)
		})
	}
	t.Run("a table of a team the viewer has left", func(t *testing.T) {
		j := as(t, s, person(quiet, broken), "a.out", "team-a")
		check(t, j, marks{hourly: "catalog failed", "ICEBERG TABLE a.out": "catalog failed", fed: "catalog failed"})
		out["mixed"].then(t, "team left, catalog down", j)
	})
	if !t.Failed() {
		for _, same := range []string{"exchange refused", "own token refused", "no audience"} {
			delete(out["own"].Changes, same)
		}
		golden(t, "live-unanswered.json", out)
	}
}
