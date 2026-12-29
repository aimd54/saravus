// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

func tableRef(name string) lineage.Ref { return lineage.Ref{Namespace: "iceberg://lake", Name: name} }

// jobRef is a job whose namespace is its team.
func jobRef(team, name string) lineage.Ref { return lineage.Ref{Namespace: team, Name: name} }

// board records runs by hand.
type board struct {
	t  testing.TB
	st store.Store
	// team owns each table; topics are read by streams.
	team   map[string]string
	topics map[string]bool
	n      int
	// jobs names the job that last recorded each run ID.
	jobs map[string]lineage.Ref
	// scheduled is the nominal start of the next run, taken by it.
	scheduled *time.Time
}

// run records one run of a job that reads and writes tables; reason fails
// it, and parent is the ID of the run above it, of the job that last recorded
// that ID.
func (b *board) run(team, name string, kind store.JobKind, id string, at time.Time, reads, writes []string, typ lineage.Type, reason, parent string) {
	b.t.Helper()
	b.n++
	rows := int64(7_654_321)
	r := store.Record{Key: fmt.Sprint(b.n), ReceivedAt: at, Time: at, Team: team, Raw: []byte("{}"),
		Job: &store.JobClaim{Ref: jobRef(team, name), Kind: kind, Integration: "SPARK"}, Run: &store.RunUpdate{ID: id, EngineID: store.EngineID("SPARK", "engine of "+name), Type: typ, Error: reason, Parent: parent, Rows: &rows}}
	r.Run.NominalStart, b.scheduled = b.scheduled, nil
	if parent != "" {
		above, ok := b.jobs[parent]
		if !ok {
			b.t.Fatalf("%s: no run %s above it", name, parent)
		}
		r.Run.ParentJob = above
	}
	if b.jobs == nil {
		b.jobs = map[string]lineage.Ref{}
	}
	b.jobs[id] = r.Job.Ref
	if team == "unowned" {
		// Only a sender listed by name may leave a job without an owner.
		r.Sender, r.Listed = "relay", true
	}
	for access, names := range map[store.Access][]string{store.Reads: reads, store.Writes: writes} {
		for _, n := range names {
			r.Datasets = append(r.Datasets, store.Dataset{Ref: tableRef(n), Team: b.team[n], Topic: b.topics[n]})
			r.Edges = append(r.Edges, store.EdgeClaim{Dataset: tableRef(n), Access: access})
		}
	}
	if ok, err := b.st.Record(ctx, r); err != nil || !ok {
		b.t.Fatalf("recording %s: %v %v", name, ok, err)
	}
}

var boardNow = storetest.At(5, 12, 0, 0)

// shared is three teams' graph. Team a owns build, peek and a.daily; b's
// jobs feed it, c's read it, and b reads c's copy, so its path is a cycle
// through both:
//
//	b.raw -> load -> b.mid -> relay -> b.shared -> build -> a.daily
//	a.daily -> copy -> c.copy -> back -> b.raw
//	a.daily <-> fix and patch (b), a.daily -> board (c)
//	free -> build, free.far -> load, load -> b.private
//	a.events -> tail (b)
//
// peek claims a read of b.private, which nothing else of a's touches.
// build failed without an error of its own, under a run of b's dag. b's twin
// failed under the run ID of build, and peek below twin's run.
func shared(t testing.TB) store.Store {
	b := &board{t: t, st: memory.New(), topics: map[string]bool{"a.events": true}, team: map[string]string{
		"b.raw": "team-b", "b.mid": "team-b", "b.shared": "team-b", "b.private": "team-b", "a.daily": "team-a", "a.events": "team-a",
		"c.copy": "team-c", "free": "unowned", "free.far": "unowned"}}
	at := boardNow.Add(-time.Hour)
	id := storetest.RunID
	b.run("team-b", "dag", store.Batch, id(1), at, nil, nil, lineage.Fail, "dag-reason", "")
	b.run("team-b", "load", store.Batch, id(2), at, []string{"b.raw", "free.far"}, []string{"b.mid", "b.private"}, lineage.Fail, "load-reason", "")
	b.run("team-b", "relay", store.Batch, id(3), at, []string{"b.mid"}, []string{"b.shared"}, lineage.Fail, "relay-reason", "")
	b.run("team-a", "build", store.Batch, id(4), at, []string{"b.shared", "free"}, []string{"a.daily"}, lineage.Fail, "", id(1))
	b.run("team-b", "fix", store.Batch, id(5), at.Add(time.Minute), []string{"a.daily"}, []string{"a.daily"}, lineage.Complete, "", "")
	b.run("team-b", "patch", store.Batch, id(6), at.Add(2*time.Minute), []string{"a.daily"}, []string{"a.daily"}, lineage.Fail, "patch-reason", "")
	b.run("team-c", "copy", store.Batch, id(7), at, []string{"a.daily"}, []string{"c.copy"}, lineage.Fail, "copy-reason", "")
	b.run("team-b", "back", store.Batch, id(8), at, []string{"c.copy"}, []string{"b.raw"}, lineage.Complete, "", "")
	b.run("team-c", "board", store.Dashboard, id(9), at.Add(3*time.Minute), []string{"a.daily"}, nil, lineage.Complete, "", "")
	b.run("team-b", "tail", store.Stream, id(11), at, []string{"a.events"}, nil, lineage.Start, "", "")
	b.run("team-b", "twin", store.Batch, id(4), at, nil, nil, lineage.Fail, "twin-reason", "")
	b.run("team-a", "peek", store.Batch, id(10), at, []string{"b.private"}, nil, lineage.Fail, "", id(4))
	return b.st
}

// secrets are the words of one hop that an answer may hold.
type secrets struct {
	id string
	// name is how the hop's name is written in JSON.
	name string
	rest []string
}

func hops() map[string]secrets {
	out := map[string]secrets{}
	for _, n := range []string{"b.raw", "b.mid", "b.shared", "b.private", "a.daily", "a.events", "c.copy", "free", "free.far"} {
		out[n] = secrets{id: storesrc.DatasetID(tableRef(n)), name: n, rest: []string{"/dataset/" + n}}
	}
	for n, team := range map[string]string{"dag": "team-b", "load": "team-b", "relay": "team-b", "build": "team-a", "fix": "team-b", "patch": "team-b",
		"copy": "team-c", "back": "team-b", "board": "team-c", "peek": "team-a", "tail": "team-b", "twin": "team-b"} {
		out[n] = secrets{id: storesrc.JobID(jobRef(team, n)), name: n, rest: []string{n + "-reason", "/job/" + n + "/", "engine%20of%20" + n}}
	}
	for i, n := range []string{"dag", "load", "relay", "build", "fix", "patch", "copy", "back", "board", "peek", "tail"} {
		s := out[n]
		s.rest = append(s.rest, storetest.RunID(i+1))
		out[n] = s
	}
	return out
}

// names reports whether body writes name as a word: alone in quotes, or
// between spaces in a sentence.
func names(body, name string) bool {
	for _, around := range []string{`"` + name + `"`, " " + name + `"`, " " + name + " ", " " + name + ",", " " + name + ":", `"` + name + " "} {
		if strings.Contains(body, around) {
			return true
		}
	}
	return false
}

// get reads a path of h; of a stream, its first two journeys.
func get(t *testing.T, h *httptest.Server, path string) (int, string) {
	t.Helper()
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, h.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(b)
	}
	var body strings.Builder
	seen := 0
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20)
	for seen < 2 {
		if !lines.Scan() {
			t.Fatalf("%s ended after %d journeys: %v", path, seen, lines.Err())
		}
		body.WriteString(lines.Text() + "\n")
		if strings.HasPrefix(lines.Text(), "data: ") {
			seen++
		}
	}
	return resp.StatusCode, body.String()
}

func TestNothingHiddenIsServed(t *testing.T) {
	all := hops()
	everyName := slices.Sorted(maps.Keys(all))
	ofA := []string{"build", "peek", "a.daily", "a.events"}
	ofB := []string{"dag", "load", "relay", "fix", "patch", "back", "tail", "twin", "b.raw", "b.mid", "b.shared", "b.private"}
	everyBox := ""
	for _, team := range []string{"team-a", "team-b", "team-c", "unowned"} {
		everyBox += "&through=upstream:" + team + "&through=downstream:" + team
	}
	for _, c := range []struct {
		name   string
		viewer view.Viewer
		// full hops, and those of which only the name is shown.
		full, named []string
	}{
		{"one team", view.Viewer{Teams: []string{"team-a"}}, ofA, []string{"b.shared", "b.private", "free"}},
		{"two teams", view.Viewer{Teams: []string{"team-a", "team-b"}}, append(slices.Clone(ofA), ofB...), []string{"free", "free.far", "c.copy"}},
		{"no team", view.Viewer{}, nil, nil},
		{"an admin", view.Viewer{Admin: true}, everyName, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A stream sends its second journey at the refresh.
			src := storesrc.NewLevel(shared(t), health.Defaults(), 20*time.Millisecond, ticking())
			src.Linking(boardLinks(t))
			h := httptest.NewServer(server.New(src, fstest.MapFS{}, slog.New(slog.DiscardHandler),
				server.Options{Viewer: func(context.Context) view.Viewer { return c.viewer }}))
			defer h.Close()

			visible := append(slices.Clone(c.full), c.named...)
			var bodies []string
			read := func(path string, want int) {
				t.Helper()
				status, body := get(t, h, path)
				if status != want {
					t.Errorf("%s answered %d, want %d: %s", path, status, want, body)
				}
				bodies = append(bodies, body)
			}
			_, missing := get(t, h, "/api/v1/journeys/d-00000000000000000000000000000000")
			read("/api/v1/journeys", http.StatusOK)
			for _, n := range everyName {
				want := http.StatusNotFound
				if slices.Contains(visible, n) {
					want = http.StatusOK
				}
				from := len(bodies)
				for _, dir := range []string{"upstream", "downstream", "both"} {
					for _, depth := range []int{1, 2, 3, 10} {
						for _, through := range []string{"", everyBox} {
							read(fmt.Sprintf("/api/v1/journeys/%s?direction=%s&depth=%d%s", all[n].id, dir, depth, through), want)
						}
					}
				}
				read("/api/v1/journeys/"+all[n].id+"/live?direction=both&depth=10"+everyBox, want)
				read("/api/v1/journeys/"+all[n].id+"/live?direction=both&depth=10"+everyBox+"&changes=1", want)
				read("/api/v1/hops/"+all[n].id+"/history", want)
				for _, body := range bodies[from:] {
					if want == http.StatusNotFound && body != missing {
						t.Errorf("hidden %s answers %q, and a hop that does not exist %q", n, body, missing)
					}
				}
			}

			whole := strings.Join(bodies, "\n")
			for _, n := range everyName {
				s := all[n]
				if got, want := names(whole, s.name), slices.Contains(visible, n); got != want {
					t.Errorf("the name %s is served: %v, want %v", n, got, want)
				}
				if got, want := strings.Contains(whole, s.id), slices.Contains(visible, n); got != want {
					t.Errorf("the hop ID of %s is served: %v, want %v", n, got, want)
				}
				for _, word := range s.rest {
					if strings.Contains(whole, word) && !slices.Contains(c.full, n) {
						t.Errorf("%s of hidden %s is served", word, n)
					}
				}
			}
			for _, body := range bodies {
				var j journey.Journey
				if json.Unmarshal([]byte(body), &j) != nil {
					continue
				}
				for _, hop := range j.Hops {
					if hop.Role == journey.RoleCollapsed {
						read("/api/v1/journeys/"+hop.ID, http.StatusNotFound)
						read("/api/v1/hops/"+hop.ID+"/history", http.StatusNotFound)
					}
				}
			}
		})
	}
}

// see draws the board from a hop for a viewer, by hop name; a box is named
// by its team.
func see(t *testing.T, s *storesrc.Level, v view.Viewer, root string) (journey.Journey, map[string]journey.Hop) {
	t.Helper()
	j, err := s.Journey(ctx, v, root, journey.Both, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.Validate(j); err != nil {
		t.Fatal(err)
	}
	byName := map[string]journey.Hop{}
	for _, h := range j.Hops {
		byName[h.Name] = h
	}
	return j, byName
}

func TestWhatATeamSeesOfTheOthers(t *testing.T) {
	a := view.Viewer{Teams: []string{"team-a"}}
	s := storesrc.NewLevel(shared(t), health.Defaults(), time.Hour, func() time.Time { return boardNow })
	daily := storesrc.DatasetID(tableRef("a.daily"))
	j, hop := see(t, s, a, daily)

	own := hop["a.daily"]
	if got := own.Detail.Inputs; !slices.Equal(got, []string{"a job of team-b", "build"}) && !slices.Equal(got, []string{"build", "a job of team-b"}) {
		t.Errorf("a.daily is written by %q", got)
	}
	if got := slices.Sorted(slices.Values(own.Detail.Outputs)); !slices.Equal(got, []string{"a job of team-b", "a job of team-c"}) {
		t.Errorf("a.daily is read by %q", got)
	}
	if own.Evidence[0].Summary != "written by a job of team-b" || !strings.HasSuffix(own.Detail.Status, "by a job of team-b") {
		t.Errorf("a.daily: evidence %+v, status %q", own.Evidence, own.Detail.Status)
	}
	// Its own failure is shown; the reason came from another team's run.
	if b := hop["build"]; b.State != journey.StateFailed || b.Detail.Reason != "its run gave no error message" {
		t.Errorf("build: %s, %q", b.State, b.Detail.Reason)
	}
	// The run of twin above peek has the ID of a run of the viewer's.
	if _, hop := see(t, s, a, storesrc.JobID(jobRef("team-a", "peek"))); hop["peek"].Detail.Reason != "its run gave no error message" {
		t.Errorf("peek: %q", hop["peek"].Detail.Reason)
	}
	_, everyone := see(t, s, view.Viewer{Admin: true}, daily)
	if got := everyone["build"].Detail.Reason; got != "dag-reason" {
		t.Errorf("to an administrator, build failed for %q", got)
	}
	if _, hop := see(t, s, view.Viewer{Admin: true}, storesrc.JobID(jobRef("team-a", "peek"))); hop["peek"].Detail.Reason != "twin-reason" {
		t.Errorf("to an administrator, peek failed for %q", hop["peek"].Detail.Reason)
	}
	// build feeds b.shared through hidden hops only, so no risk gets there.
	if n := hop["b.shared"]; n.State != journey.StateUnknown || n.AtRisk != nil || !strings.Contains(n.Detail.Reason, "was not read") ||
		!slices.Equal(n.Detail.Outputs, []string{"build"}) || n.Detail.Inputs != nil || n.Evidence[0].Summary != "read by build" {
		t.Errorf("b.shared: %+v, %+v", n, n.Detail)
	}
	// fix and patch read and write a.daily, so team b has a box on each side.
	side := map[string]journey.Direction{}
	for _, h := range j.Hops {
		if h.Box != nil && h.Team == "team-b" {
			side[h.ID] = h.Box.Side
		}
	}
	joined := map[journey.Direction]bool{}
	for _, e := range j.Edges {
		if e.To == daily && side[e.From] != "" {
			joined[side[e.From]] = side[e.From] == journey.Upstream
		}
		if e.From == daily && side[e.To] != "" {
			joined[side[e.To]] = side[e.To] == journey.Downstream
		}
	}
	if len(side) != 2 || !joined[journey.Upstream] || !joined[journey.Downstream] {
		t.Errorf("team b's boxes are %v, joined to a.daily %v", side, joined)
	}

	// The forged read shows the table's name and nothing of its state.
	_, hop = see(t, s, a, storesrc.JobID(jobRef("team-a", "peek")))
	if p := hop["b.private"]; p.State != journey.StateUnknown || p.Figure != nil || p.AtRisk != nil || p.Detail.Inputs != nil {
		t.Errorf("b.private: %+v, %+v", p, p.Detail)
	}

	// A hidden job's runs on the viewer's table: times and states alone.
	h, err := s.History(ctx, a, daily)
	if err != nil {
		t.Fatal(err)
	}
	got := map[journey.State]int{}
	for _, r := range h.Runs {
		got[r.State]++
		if r.ID != storetest.RunID(4) && (!strings.HasPrefix(r.ID, "r-") || r.Rows != nil || r.Reason != "" || r.Start.IsZero()) {
			t.Errorf("a hidden run: %+v", r)
		}
	}
	if len(h.Runs) != 3 || got[journey.StateOK] != 1 || got[journey.StateFailed] != 2 {
		t.Errorf("runs of a.daily: %+v", h.Runs)
	}
	if h, err = s.History(ctx, a, storesrc.DatasetID(tableRef("b.shared"))); err != nil || len(h.Runs) != 0 {
		t.Errorf("runs of b.shared: %v %+v", err, h.Runs)
	}

	// a.daily is read by others, so it is no end; nothing of the others is.
	sum, err := s.Summaries(ctx, a)
	if err != nil || len(sum.Journeys) != 0 {
		t.Errorf("summaries: %v %+v", err, sum.Journeys)
	}
}

// Two hidden jobs write the viewer's table, each in a run of one ID. Nothing
// served tells that the two runs share it.
func TestHiddenRunsOfOneIDAreTwoRuns(t *testing.T) {
	b := &board{t: t, st: memory.New(), team: map[string]string{"a.daily": "team-a"}}
	at := boardNow.Add(-time.Hour)
	for i, job := range []string{"first", "second"} {
		b.run("team-b", job, store.Batch, storetest.RunID(1), at.Add(time.Duration(i)*time.Minute), nil, []string{"a.daily"}, lineage.Complete, "", "")
	}
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
	read := func() []string {
		h, err := s.History(ctx, view.Viewer{Teams: []string{"team-a"}}, storesrc.DatasetID(tableRef("a.daily")))
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range h.Runs {
			ids = append(ids, r.ID)
		}
		return ids
	}
	ids := read()
	if len(ids) != 2 || ids[0] == ids[1] || !strings.HasPrefix(ids[0], "r-") || !strings.HasPrefix(ids[1], "r-") {
		t.Errorf("runs %q, want two pseudonyms", ids)
	}
	if again := read(); !slices.Equal(again, ids) {
		t.Errorf("read again, the runs are %q, and were %q", again, ids)
	}
}

// weekOfNights is a job of team a that has run at half past two for a week,
// under runs that a job of another team scheduled at two. The last night is
// missing.
func weekOfNights(t testing.TB, st store.Store, above string) *board {
	b := &board{t: t, st: st, n: 5000, team: map[string]string{"a.night": "team-a", "b.night": "team-b"}}
	for i := range 7 {
		at := storetest.At(20+i, 2, 0, 0)
		dag, run := storetest.RunID(100+i), storetest.RunID(200+i)
		b.scheduled = &at
		b.run(above, "dag", store.Batch, dag, at, nil, nil, lineage.Complete, "", "")
		b.run("team-a", "night", store.Batch, run, at.Add(20*time.Minute), nil, []string{"a.night"}, lineage.Start, "", dag)
		b.run("team-a", "night", store.Batch, run, at.Add(30*time.Minute), nil, []string{"a.night"}, lineage.Complete, "", dag)
	}
	return b
}

// checkSchedules checks that a job says when it is scheduled only to those
// who may read the name of the job whose run said so, on its journey, on its
// table's and on its full history.
func checkSchedules(t *testing.T, open func(t *testing.T) store.Store) {
	const byItself, scheduled = "usually ends every 1 d", "usually ends 30 min after its scheduled start, every 1 d"
	a, both, admin := view.Viewer{Teams: []string{"team-a"}}, view.Viewer{Teams: []string{"team-a", "team-b"}}, view.Viewer{Admin: true}
	for _, tc := range []struct {
		name, above string
		viewer      view.Viewer
		want        string
	}{
		{"a hidden job's schedule", "team-b", a, byItself},
		{"a schedule of nobody's job", "unowned", a, byItself},
		{"their own job's schedule", "team-a", a, scheduled},
		{"a schedule of the other of their teams", "team-b", both, scheduled},
		{"an admin", "team-b", admin, scheduled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := weekOfNights(t, open(t), tc.above)
			// By itself the job is due at half past two and late 15 minutes
			// after, as by its schedule: only the words may differ.
			s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return storetest.At(26, 12, 0, 0) })
			job := storesrc.JobID(jobRef("team-a", "night"))
			_, drawn := see(t, s, tc.viewer, job)
			h, err := s.History(ctx, tc.viewer, job)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.Runs) != 7 {
				t.Errorf("%d runs in its history, want 7", len(h.Runs))
			}
			for from, hop := range map[string]journey.Hop{"journey": drawn["night"], "full history": h.Hop} {
				if got, _, _ := strings.Cut(hop.Detail.Cadence, "; "); got != tc.want {
					t.Errorf("its %s says it %q, want %q", from, hop.Detail.Cadence, tc.want)
				}
			}
			if hop := drawn["a.night"]; hop.State != journey.StateOK {
				t.Errorf("its table is %s: %+v", hop.State, hop.Detail)
			}
		})
	}
}

func TestAScheduleOfAHiddenJobIsWithheld(t *testing.T) {
	checkSchedules(t, func(*testing.T) store.Store { return memory.New() })
}

// answering is a Live that gives every question the same answer.
type answering struct {
	table health.Snapshots
	lag   health.Answer
}

func (answering) Stream(context.Context, view.Credential, string, string) (health.StreamAnswers, []journey.Number) {
	return health.StreamAnswers{}, nil
}
func (a answering) Lag(context.Context, view.Credential, string, string) health.Answer { return a.lag }
func (a answering) Table(context.Context, view.Credential, lineage.Ref) health.Snapshots {
	return a.table
}

func TestLiveAnswersAboutOtherTeams(t *testing.T) {
	a := view.Viewer{Teams: []string{"team-a"}}
	var log []time.Time
	for i := range 9 {
		log = append(log, boardNow.Add(-time.Duration(9-i)*time.Hour))
	}
	live := func(l answering) *storesrc.Level {
		return storesrc.NewLevel(shared(t), health.Defaults(), time.Hour, func() time.Time { return boardNow }).Reading(l, time.Second)
	}
	s := live(answering{table: health.Snapshots{Asked: true, Found: true, Last: &log[8], Engine: "spark", Log: log}})
	_, hop := see(t, s, a, storesrc.DatasetID(tableRef("a.daily")))
	if n := hop["b.shared"]; n.State != journey.StateOK || !strings.HasSuffix(n.Detail.Status, "by spark") {
		t.Errorf("b.shared, read in the catalog: %s %+v", n.State, n.Detail)
	}
	s = live(answering{table: health.Snapshots{Asked: true, Err: io.ErrUnexpectedEOF}, lag: health.Answer{Asked: true, Err: fmt.Errorf(`bad query lag{job="tail"}`)}})
	_, hop = see(t, s, a, storesrc.DatasetID(tableRef("a.daily")))
	if n := hop["b.shared"]; n.State != journey.StateUnknown ||
		n.Detail.Reason != "another team's table is judged by the catalog alone; catalog unavailable: unexpected EOF" {
		t.Errorf("b.shared, with the catalog down: %s %+v", n.State, n.Detail)
	}
	_, hop = see(t, s, a, storesrc.DatasetID(tableRef("a.events")))
	if e := hop["a.events"]; e.Detail.Reason != "metrics unavailable for a job of team-b: the metrics API gave no answer" {
		t.Errorf("a.events: %+v", e.Detail)
	}
	// Whether the read about a hidden job was refused is not said, in words
	// or by a mark.
	said := func(m health.Miss) journey.Hop {
		_, hop := see(t, live(answering{lag: health.Answer{Asked: true, Err: io.ErrUnexpectedEOF, Miss: m}}), a, storesrc.DatasetID(tableRef("a.events")))
		return hop["a.events"]
	}
	refused, failed := said(health.Refused), said(health.Failed)
	if refused.Name != "a.events" {
		t.Fatalf("a.events is not in its own journey: %+v", refused)
	}
	if !reflect.DeepEqual(refused, failed) || refused.Detail.NoAnswer != nil {
		t.Errorf("a.events: %+v when refused, %+v when failed", refused.Detail, failed.Detail)
	}
}

// drifting is a Live whose every answer about a stream differs from the last.
type drifting struct {
	answering
	n *atomic.Int64
}

func (d drifting) Stream(context.Context, view.Credential, string, string) (health.StreamAnswers, []journey.Number) {
	return health.StreamAnswers{}, []journey.Number{{Label: "records", Value: fmt.Sprint(d.n.Add(1))}}
}

// What team a is sent must not say when another team is active: their
// events leave its journey the same, however far the clock and the live
// figures have moved since it was drawn.
func TestOnlyWhatAViewerSeesChangesTheirJourney(t *testing.T) {
	a := view.Viewer{Teams: []string{"team-a"}}
	b := &board{t: t, st: shared(t), n: 1000, team: map[string]string{
		"b.raw": "team-b", "b.mid": "team-b", "b.secret": "team-b", "b.shared": "team-b", "b.private": "team-b", "a.daily": "team-a", "a.events": "team-a"}, topics: map[string]bool{"a.events": true}}
	at := boardNow.Add(-30 * time.Minute)
	b.run("team-a", "pump", store.Stream, storetest.RunID(20), at, []string{"a.daily"}, []string{"a.events"}, lineage.Start, "", "")
	now := boardNow
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return now }).Reading(drifting{n: new(atomic.Int64)}, time.Second)
	root := storesrc.DatasetID(tableRef("a.daily"))
	follow := func(v view.Viewer) (journey.Journey, server.Next) {
		t.Helper()
		_, next, stop := s.Follow(root, journey.Both, 10)
		t.Cleanup(stop)
		j, ok, err := next(ctx, v)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return j, next
	}
	check := func(next server.Next, v view.Viewer, want bool, what string) {
		t.Helper()
		if _, got, err := next(ctx, v); err != nil || got != want {
			t.Fatalf("%s: another to send %v (%v), want %v", what, got, err, want)
		}
	}
	j, next := follow(a)
	live := slices.ContainsFunc(j.Hops, func(h journey.Hop) bool {
		return h.Name == "pump" && slices.ContainsFunc(h.Detail.Numbers, func(n journey.Number) bool { return n.Label == "records" })
	})
	if !live {
		t.Fatal("the journey holds no live figure")
	}
	_, all := follow(view.Everything())
	_, moved := follow(a)
	check(next, a, false, "nothing recorded")
	now = boardNow.Add(48 * time.Hour)
	check(next, a, false, "two days later")
	b.run("team-b", "load", store.Batch, storetest.RunID(21), now, []string{"b.raw"}, []string{"b.mid"}, lineage.Complete, "", "")
	b.run("team-b", "secret", store.Batch, storetest.RunID(22), now, nil, []string{"b.secret"}, lineage.Complete, "", "")
	check(next, a, false, "events of hidden jobs")
	check(all, view.Everything(), true, "the same events, for someone who sees them")
	check(moved, view.Viewer{Teams: []string{"team-b"}}, true, "a viewer whose teams changed")
	b.run("team-a", "build", store.Batch, storetest.RunID(23), now, []string{"b.shared"}, []string{"a.daily"}, lineage.Complete, "", "")
	check(next, a, true, "a run of their own job")
	check(next, a, false, "the journey drawn after it")
	b.run("team-b", "relay", store.Batch, storetest.RunID(24), now, []string{"b.private"}, []string{"b.shared"}, lineage.Complete, "", "")
	check(next, a, true, "a hidden job that now leads to another of their hops")
}

// varied is a random graph. fixed decides what team a sees; hidden decides
// the names, states and number of the hops it does not. Each other team
// has one connected set of hidden hops.
func varied(t *testing.T, fixed, hidden uint64) store.Store {
	f, r := rand.New(rand.NewPCG(fixed, 0)), rand.New(rand.NewPCG(fixed, hidden))
	b := &board{t: t, st: memory.New(), team: map[string]string{}}
	at := boardNow.Add(-2 * time.Hour)
	ends := []lineage.Type{lineage.Start, lineage.Complete, lineage.Fail, lineage.Abort}
	table := func(team, name string) string { b.team[name] = team; return name }
	id := func() string { b.n++; return storetest.RunID(1000*int(hidden) + b.n) }
	teams := 2 + f.IntN(3)
	var own []string
	for i := range 2 + f.IntN(3) {
		own = append(own, table("team-a", fmt.Sprintf("own%d", i)))
	}
	for i := range teams {
		team := fmt.Sprintf("team-h%d", i)
		given, taken := table(team, "given"+team), table(team, "taken"+team)
		ends := ends[1:]
		b.run("team-a", "use"+team, store.Batch, storetest.RunID(i+1), at.Add(time.Duration(f.IntN(60))*time.Minute),
			[]string{given, own[f.IntN(len(own))]}, []string{taken, own[f.IntN(len(own))]}, ends[f.IntN(len(ends))], "", "")
	}
	// Whether a team's hidden hops feed the next team's.
	var feeds []bool
	for range teams {
		feeds = append(feeds, f.IntN(2) == 0)
	}
	for i := range teams {
		team := fmt.Sprintf("team-h%d", i)
		name := func(what string) string { return fmt.Sprintf("%s-%s-%d", what, team, r.IntN(1e9)) }
		hub := table(team, name("hub"))
		when := func() time.Time { return at.Add(time.Duration(r.IntN(100)) * time.Minute) }
		end := func() lineage.Type { return ends[r.IntN(len(ends))] }
		b.run(team, name("in"), store.Batch, id(), when(), []string{"taken" + team}, []string{hub}, end(), "hidden reason", "")
		b.run(team, name("out"), store.Batch, id(), when(), []string{hub}, []string{"given" + team}, end(), "hidden reason", "")
		for range r.IntN(5) {
			b.run(team, name("more"), store.Batch, id(), when(), []string{hub}, []string{table(team, name("more"))}, end(), "hidden reason", "")
		}
		if next := i + 1; next < teams && feeds[i] {
			b.run(fmt.Sprintf("team-h%d", next), name("cross"), store.Batch, id(), when(), []string{hub}, []string{"given" + fmt.Sprintf("team-h%d", next)}, end(), "", "")
		}
	}
	return b.st
}

// unboxed writes v with each box's ID replaced by its side and team.
func unboxed(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	j, ok := v.(journey.Journey)
	if !ok {
		return raw
	}
	for _, h := range j.Hops {
		if h.Role == journey.RoleCollapsed {
			raw = bytes.ReplaceAll(raw, []byte(h.ID), []byte("box "+string(h.Box.Side)+" of "+h.Team))
		}
	}
	return raw
}

// Names, states and the number of hidden hops change nothing a viewer is
// served but the IDs of boxes.
func TestHiddenHopsChangeNothingServed(t *testing.T) {
	a := view.Viewer{Teams: []string{"team-a"}}
	answers := func(fixed, hidden uint64) map[string][]byte {
		s := storesrc.NewLevel(varied(t, fixed, hidden), health.Defaults(), time.Hour, func() time.Time { return boardNow })
		out := map[string][]byte{}
		sum, err := s.Summaries(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		out["summaries"] = unboxed(t, sum)
		whole, err := s.Journey(ctx, a, storesrc.JobID(jobRef("team-a", "useteam-h0")), journey.Both, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range whole.Hops {
			if h.Role == journey.RoleCollapsed {
				continue
			}
			for _, dir := range []journey.Direction{journey.Upstream, journey.Downstream, journey.Both} {
				for _, depth := range []int{1, 2, 4, 10} {
					for _, through := range [][]journey.Through{nil, {{Side: journey.Upstream, Team: "team-h0"}, {Side: journey.Downstream, Team: "team-h1"}}} {
						j, err := s.Journey(ctx, a, h.ID, dir, depth, through...)
						if err != nil {
							t.Fatal(err)
						}
						out[fmt.Sprintf("%s %s %d %v", h.Name, dir, depth, through)] = unboxed(t, j)
					}
				}
			}
			hist, err := s.History(ctx, a, h.ID)
			if err != nil {
				t.Fatal(err)
			}
			out["history of "+h.Name] = unboxed(t, hist)
		}
		return out
	}
	boxed := false
	for fixed := range uint64(20) {
		want := answers(fixed, 1)
		for hidden := uint64(2); hidden < 5; hidden++ {
			got := answers(fixed, hidden)
			if len(got) != len(want) {
				t.Fatalf("graph %d: %d answers and %d", fixed, len(got), len(want))
			}
			for q, w := range want {
				boxed = boxed || bytes.Contains(w, []byte(`"box upstream of`))
				if !bytes.Equal(got[q], w) {
					t.Fatalf("graph %d, %s:\n%s\n%s", fixed, q, w, got[q])
				}
			}
		}
	}
	if !boxed {
		t.Fatal("no answer held a box")
	}
}

// Nobody sees an unowned job but an admin, not even a viewer whose group is
// named after it, and the owner of a table it reads or writes sees that a
// job no team owns does.
func TestAnUnownedJobIsNobodys(t *testing.T) {
	b := &board{t: t, st: memory.New(), team: map[string]string{"a.daily": "team-a", "c.copy": "team-c"}}
	at := boardNow.Add(-time.Hour)
	r := store.Record{Key: "q", ReceivedAt: at, Time: at, Sender: "https://issuer.internal system:serviceaccount:trino:relay", Listed: true, Team: "unowned",
		Job:      &store.JobClaim{Ref: jobRef("trino", "alice"), Kind: store.Batch},
		Run:      &store.RunUpdate{ID: storetest.RunID(1), Type: lineage.Complete},
		Datasets: []store.Dataset{{Ref: tableRef("a.daily"), Team: "team-a"}, {Ref: tableRef("c.copy"), Team: "team-c"}},
		Edges:    []store.EdgeClaim{{Dataset: tableRef("a.daily"), Access: store.Writes}, {Dataset: tableRef("c.copy"), Access: store.Reads}}}
	if ok, err := b.st.Record(ctx, r); err != nil || !ok {
		t.Fatal(ok, err)
	}
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
	daily, query := storesrc.DatasetID(tableRef("a.daily")), storesrc.JobID(jobRef("trino", "alice"))

	j, hop := see(t, s, view.Viewer{Teams: []string{"team-a", "unowned"}}, daily)
	own := hop["a.daily"]
	if !slices.Equal(own.Detail.Inputs, []string{"a job no team owns"}) || own.Evidence[0].Summary != "written by a job no team owns" ||
		!strings.HasSuffix(own.Detail.Status, "by a job no team owns") {
		t.Errorf("a.daily: inputs %q, evidence %+v, status %q", own.Detail.Inputs, own.Evidence, own.Detail.Status)
	}
	if box := hop["unowned"]; box.Role != journey.RoleCollapsed || box.KindLabel != "NO OWNER" {
		t.Errorf("the job's box: %+v", box)
	}
	body, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "alice") || strings.Contains(string(body), "c.copy") {
		t.Errorf("a hidden name is served: %s", body)
	}
	if _, err := s.Journey(ctx, view.Viewer{Teams: []string{"unowned"}}, query, journey.Both, 10); !errors.Is(err, journey.ErrNotFound) {
		t.Errorf("a viewer in a group named unowned: %v, want ErrNotFound", err)
	}
	if _, hop := see(t, s, view.Everything(), query); hop["alice"].Team != "unowned" {
		t.Errorf("an admin sees %+v", hop["alice"])
	}
}
