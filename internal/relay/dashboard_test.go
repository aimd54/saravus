// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
)

func withDashboards(c *config.Relay) {
	c.Dashboards = &config.Dashboards{JobNamespace: "dashboards", Principals: []string{"superset"}, MaxOthers: 5,
		List: []config.Dashboard{{ID: 1, Team: "team-sales", Name: "Revenue"}, {ID: 2, Name: "Stock"}, {ID: 3, Team: "team-ops"}}}
}

// load is one chart's query on a dashboard. began is its start in seconds.
type load struct {
	tags   []string
	began  int
	fails  string
	tables []string
	change func(e map[string]any)
}

func (v load) body(t *testing.T, id string) []byte {
	return ended(t, "superset-dashboard", func(e map[string]any) {
		at(e, "metadata")["queryId"] = id
		at(e, "context")["clientTags"] = v.tags
		e["createTime"] = time.Date(2026, 12, 23, 10, 0, v.began, 0, time.UTC)
		e["endTime"] = time.Date(2026, 12, 23, 10, 0, v.began+1, 0, time.UTC)
		if v.fails != "" {
			at(e, "metadata")["queryState"] = "FAILED"
			e["failureInfo"] = map[string]any{"errorCode": map[string]any{"name": v.fails, "type": "USER_ERROR"}}
		}
		if v.tables != nil {
			in := []any{}
			for _, n := range v.tables {
				p := strings.Split(n, ".")
				in = append(in, map[string]any{"catalogName": p[0], "schema": p[1], "table": p[2]})
			}
			at(e, "ioMetadata")["inputs"] = in
		}
		if v.change != nil {
			v.change(e)
		}
	})
}

func dash(id int) []string { return []string{fmt.Sprintf("superset.dashboard=%d", id)} }

func TestADashboardsRecordedLoadIsOneJob(t *testing.T) {
	for _, name := range []string{"superset-dashboard", "superset-dashboard-worker"} {
		got, counts := sent(t, withDashboards, bodies(t, name)...)
		same(t, name, got, []string{
			"START Revenue (1) for team-sales: lake.sales.daily -> ",
			"COMPLETE Revenue (1) for team-sales: lake.sales.daily -> "})
		if counts["queued"] != 1 || counts["throttled"] != 1 {
			t.Errorf("%s: counts %v", name, counts)
		}
	}
	for _, name := range []string{"superset-chart-alone", "superset-sqllab", "superset-mutator-guarded", "select-untagged"} {
		if got, counts := sent(t, withDashboards, bodies(t, name)...); got != nil || counts["unrecorded"] == 0 {
			t.Errorf("%s: sent %q, counts %v", name, got, counts)
		}
	}
	if got, _ := sent(t, nil, bodies(t, "superset-dashboard")...); got != nil {
		t.Errorf("without the section: sent %q", got)
	}
}

func TestADashboardsNameAndTeam(t *testing.T) {
	for id, want := range map[int]string{1: "Revenue (1) for team-sales", 2: "Stock (2) for -", 3: "3 for team-ops", 44: "44 for -"} {
		r := newRig(t, withDashboards)
		// Superset may name the person to Trino, whose teams say nothing
		// of the dashboard's.
		r.post(t, load{tags: dash(id), change: func(e map[string]any) {
			at(e, "context")["user"], at(e, "context")["groups"] = "alice", []string{"team-ingest"}
		}}.body(t, "q"))
		r.stop()
		got := r.intake.all()
		if len(got) != 2 || !strings.HasPrefix(got[1].line(), "COMPLETE "+want+":") {
			t.Fatalf("%d: sent %q", id, r.intake.lines())
		}
		jt := got[1].Job.Facets.JobTypeJobFacet
		if got[1].Job.Namespace != "dashboards" || jt == nil || *jt.JobType != "DASHBOARD" || jt.Integration != "SUPERSET" {
			t.Errorf("%d: %+v, %+v", id, got[1].Job.Ref, jt)
		}
	}
}

func TestAForgedOrMalformedTag(t *testing.T) {
	const p = "superset.dashboard="
	for _, tags := range [][]string{{p}, {p + "0"}, {p + "-1"}, {p + "+1"}, {p + "01"}, {p + "1 "}, {p + "1.0"}, {p + "x"}, {p + "1/2"}, {p + "Revenue (1)"},
		{p + "2147483648"}, {p + "99999999999999999999"}, {p + "1", p + "2"}, {p + "1", p + "x"}, {p + string(rune(0x661))}} {
		if got, counts := sent(t, withDashboards, load{tags: tags}.body(t, "q")); got != nil || counts["mistagged"] != 1 {
			t.Errorf("%q: sent %q, counts %v", tags, got, counts)
		}
	}
	if got, _ := sent(t, withDashboards, load{tags: []string{"other", p + "1", p + "1"}}.body(t, "q")); len(got) != 2 {
		t.Errorf("a tag beside others: sent %q", got)
	}
	// Any Trino user can send the tag; only Superset's counts.
	for _, principal := range []any{"alice", "", nil} {
		got, counts := sent(t, withDashboards, load{tags: dash(1), change: func(e map[string]any) {
			at(e, "context")["user"], at(e, "context")["principal"] = "superset", principal
		}}.body(t, "q"))
		if got != nil || counts["mistagged"] != 1 {
			t.Errorf("tagged by %v: sent %q, counts %v", principal, got, counts)
		}
	}
	// A tag on a write is no label for it.
	got, _ := sent(t, withDashboards, ended(t, "insert-one-team", func(e map[string]any) {
		at(e, "context")["clientTags"], at(e, "context")["principal"] = dash(1), "superset"
	}))
	if len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.daily ") {
		t.Errorf("a tagged write: sent %q", got)
	}
}

func TestForgedDashboardsAreBounded(t *testing.T) {
	r := newRig(t, withDashboards)
	for id := 100; id < 120; id++ {
		r.post(t, load{tags: dash(id)}.body(t, fmt.Sprint(id)))
	}
	// Those known already and those listed are recorded still.
	r.post(t, load{tags: dash(100), tables: []string{"lake.sales.orders"}}.body(t, "again"), load{tags: dash(1)}.body(t, "listed"))
	r.stop()
	jobs := map[string]bool{}
	for _, e := range r.intake.all() {
		jobs[e.Job.Name] = true
	}
	if len(jobs) != 6 || !jobs["Revenue (1)"] {
		t.Errorf("jobs %v", jobs)
	}
	if c := r.status(t).Counts; c["crowded"] != 15 || c["queued"] != 7 {
		t.Errorf("counts %v", c)
	}
	if n := strings.Count(r.log.String(), "maxOthers"); n != 1 {
		t.Errorf("logged %d times", n)
	}
}

// A failure on no table takes little to make, so it gives an unlisted
// dashboard no place among those recorded.
func TestAFailureWithoutATableTakesNoPlace(t *testing.T) {
	r := newRig(t, withDashboards)
	fails := func(id int, name string) []byte {
		return load{tags: dash(id), tables: []string{}, fails: "TABLE_NOT_FOUND"}.body(t, name)
	}
	for id := 100; id < 120; id++ {
		r.post(t, fails(id, fmt.Sprint(id)))
	}
	for id := 200; id < 205; id++ {
		r.post(t, load{tags: dash(id)}.body(t, fmt.Sprint(id)))
	}
	if c := r.status(t).Counts; c["unrecorded"] != 20 || c["queued"] != 5 || c["crowded"] != 0 {
		t.Errorf("counts %v", c)
	}
	// Once recorded, or listed, a dashboard's failures are sent.
	r.post(t, fails(200, "known"), fails(1, "listed"))
	if c := r.status(t).Counts; c["queued"] != 7 {
		t.Errorf("counts %v", c)
	}
}

func TestADashboardReadingANameIntakeCannotHold(t *testing.T) {
	r := newRig(t, withDashboards)
	for i, name := range []string{"a\x00b", strings.Repeat("x", 3000)} {
		r.post(t, load{tags: dash(100 + i), tables: []string{"lake.sales." + name}}.body(t, fmt.Sprint(i)))
	}
	for id := 200; id < 205; id++ {
		r.post(t, load{tags: dash(id)}.body(t, fmt.Sprint(id)))
	}
	if c := r.status(t).Counts; c["unstorable"] != 2 || c["queued"] != 5 || c["unstorableInputs"] != 0 {
		t.Errorf("counts %v", c)
	}
	// Beside another table, or in a listed dashboard's failure, it is left
	// out.
	r.post(t, load{tags: dash(2), tables: []string{"lake.sales.a\x00b", "lake.sales.daily"}}.body(t, "mixed"),
		load{tags: dash(3), tables: []string{"lake.sales.a\x00b"}, fails: "DIVISION_BY_ZERO"}.body(t, "failed"))
	r.stop()
	if c := r.status(t).Counts; c["unstorable"] != 2 || c["sent"] != 7 || c["unstorableInputs"] != 2 {
		t.Errorf("counts %v", c)
	}
	got := r.intake.lines()
	same(t, "the last events", got[len(got)-4:], []string{
		"START Stock (2) for -: lake.sales.daily -> ", "COMPLETE Stock (2) for -: lake.sales.daily -> ",
		"START 3 for team-ops:  -> ", "FAIL 3 for team-ops:  ->  DIVISION_BY_ZERO (USER_ERROR)"})
}

// Each step is one query, after the clock moved to its minute.
func TestWhichViewsAreSent(t *testing.T) {
	const orders, daily = "lake.sales.orders", "lake.sales.daily"
	type step struct {
		minute float64
		load
		sent bool
	}
	v := func(began int, tables ...string) load { return load{tags: dash(1), began: began, tables: tables} }
	bad := func(began int, tables ...string) load {
		return load{tags: dash(1), began: began, tables: tables, fails: "DIVISION_BY_ZERO"}
	}
	for name, steps := range map[string][]step{
		"repeated within five minutes": {{0, v(0, daily), true}, {1, v(1, daily), false}, {4.9, v(2, daily), false}, {5, v(3, daily), true}, {6, v(4, daily), false}},
		"another table":                {{0, v(0, daily), true}, {1, v(1, orders), true}, {1, v(2, daily, orders), false}, {5, v(3, daily, orders), true}},
		"another dashboard":            {{0, v(0, daily), true}, {0, load{tags: dash(3), tables: []string{daily}}, true}},
		"every failure":                {{0, v(0, daily), true}, {0, bad(1, daily), true}, {0, bad(2, daily), true}},
		"the success after a failure":  {{0, v(0, daily), true}, {0, bad(1, daily), true}, {1, v(2, daily), true}, {1, v(3, daily), false}},
		"a failure on a missing table": {{0, bad(0), true}, {0, v(1, daily), true}},
		// A query that began before the failed one does not clear it: the
		// failure is still the dashboard's newest run.
		"a success that began before the failure": {{0, v(0, daily), true}, {0, bad(5, daily), true}, {0, v(4, daily), true}, {0, v(6, daily), true}, {0, v(7, daily), false}},
		"canceled":               {{0, load{tags: dash(1), tables: []string{daily}, fails: "USER_CANCELED"}, false}, {0, v(1, daily), true}},
		"Trino's own tables":     {{0, v(0, "lake.information_schema.tables"), false}, {0, bad(1, "lake.sales.daily$files"), false}, {0, v(2, daily), true}},
		"a read without a table": {{0, v(0, []string{}...), false}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, withDashboards)
			var now time.Time
			r.SetClock(func() time.Time { return now })
			for i, s := range steps {
				now = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC).Add(time.Duration(s.minute * float64(time.Minute)))
				if s.tables == nil {
					s.tables = []string{}
				}
				before := r.status(t).Counts["queued"]
				b := s.body(t, fmt.Sprintf("q-%d", i))
				r.post(t, b, b)
				if got := r.status(t).Counts["queued"] - before; (got == 1) != s.sent || got > 1 {
					t.Errorf("step %d: queued %d, want sent %v", i, got, s.sent)
				}
			}
		})
	}
}

// A dashboard that names ever more tables is held within a bound.
func TestADashboardOfManyTables(t *testing.T) {
	r := newRig(t, withDashboards)
	for n := range 3 {
		var tables []string
		for i := range 700 {
			tables = append(tables, fmt.Sprintf("lake.s%d.t%d", n, i))
		}
		r.post(t, load{tags: dash(1), tables: tables}.body(t, fmt.Sprint(n)))
	}
	if n := r.RememberedTables(1); n < 1 || n > 1000 {
		t.Errorf("%d tables remembered", n)
	}
}

// The recorded load, recorded: one hop reading the charts' table, drawn as
// a dashboard, which a failure and the next load change.
func TestADashboardEndsAJourney(t *testing.T) { dashboardEndsAJourney(t, memory.New()) }

func dashboardEndsAJourney(t *testing.T, st store.Store) {
	w := newWhole(t, st, withDashboards)
	w.post(t, bodies(t, "insert-one-team")...)
	w.post(t, bodies(t, "superset-dashboard")...)
	w.settled(t, 2)
	ref := lineage.Ref{Namespace: "dashboards", Name: "Revenue (1)"}
	g, err := st.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(g.Jobs, func(j store.Job) bool { return j.Ref == ref })
	if len(g.Jobs) != 2 || i < 0 || g.Jobs[i].Kind != store.Dashboard || g.Jobs[i].Team != "team-sales" {
		t.Fatalf("jobs %+v", g.Jobs)
	}
	hop := func() journey.Hop { return w.hopFrom(t, ref, ref.Name) }
	if h := hop(); h.Role != journey.RoleDashboard || h.State != journey.StateOK {
		t.Errorf("after the load, the dashboard is a %s and %s", h.Role, h.State)
	}
	if h := w.hopFrom(t, ref, "alice/lake.sales.daily"); h.Role != journey.RoleJob {
		t.Errorf("the journey does not go back to the write: %+v", h)
	}
	next := func(minutes int, fails bool) []byte {
		return ended(t, "superset-dashboard", func(e map[string]any) {
			at(e, "metadata")["queryId"] = fmt.Sprintf("next-%d", minutes)
			for _, k := range []string{"createTime", "endTime"} {
				was, err := time.Parse(time.RFC3339Nano, e[k].(string))
				if err != nil {
					t.Fatal(err)
				}
				e[k] = was.Add(time.Duration(minutes) * time.Minute)
			}
			if fails {
				at(e, "metadata")["queryState"] = "FAILED"
				e["failureInfo"] = json.RawMessage(`{"errorCode": {"name": "EXCEEDED_TIME_LIMIT", "type": "INSUFFICIENT_RESOURCES"}}`)
			}
		})
	}
	w.post(t, next(1, true))
	w.settled(t, 3)
	if h := hop(); h.State != journey.StateFailed {
		t.Errorf("after the failure, the dashboard is %s", h.State)
	}
	w.post(t, next(2, false))
	w.settled(t, 4)
	if h := hop(); h.State != journey.StateOK {
		t.Errorf("after the next load, the dashboard is %s", h.State)
	}
}
