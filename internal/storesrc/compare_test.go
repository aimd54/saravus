// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// recordRuns records g with a history of runs for each job: late, failed,
// open and on time, of every kind, some with an error of their own and
// others below a failed run of another team's or a scheduled one. It corrects which links have
// faded: those of a running stream have not, however old.
func (g lake) recordRuns(t *testing.T, r *rand.Rand) store.Store {
	b := &board{t: t, st: memory.New(), team: g.team, topics: map[string]bool{}}
	for _, n := range g.tables {
		b.topics[n] = r.IntN(6) == 0
	}
	ids := 0
	id := func() string { ids++; return storetest.RunID(ids) }
	for _, j := range g.jobs {
		kind := []store.JobKind{store.Batch, store.Batch, store.Batch, store.Stream, store.Dashboard}[r.IntN(5)]
		every := []time.Duration{time.Hour, 24 * time.Hour}[r.IntN(2)]
		n := 1 + r.IntN(9)
		nightly := r.IntN(3) == 0
		scheduler := g.jobs[r.IntN(len(g.jobs))]
		behind := time.Duration(r.IntN(3)) * every / 2
		names := func(writes, faded bool) []string {
			var out []string
			for _, l := range g.links {
				if l.job == j && l.writes == writes && l.faded == faded {
					out = append(out, l.table)
				}
			}
			return out
		}
		if reads, writes := names(false, true), names(true, true); len(reads)+len(writes) > 0 {
			b.run(g.team[j], j, kind, id(), boardNow.Add(-100*24*time.Hour), reads, writes, lineage.Start, "", "")
		}
		for k := range n {
			at := boardNow.Add(-behind - time.Duration(n-k)*every)
			parent := ""
			if r.IntN(6) == 0 {
				parent = id()
				above := g.jobs[r.IntN(len(g.jobs))]
				b.run(g.team[above], above+"dag", store.Batch, parent, at, nil, nil, lineage.Fail, "reason of "+above, "")
			}
			if parent == "" && nightly {
				parent = id()
				// Half an hour before, so that a schedule tells another time
				// than the runs do.
				nominal := at.Add(-30*time.Minute + time.Duration(k%2)*time.Minute)
				b.scheduled = &nominal
				b.run(g.team[scheduler], scheduler+"dag", store.Batch, parent, at, nil, nil, lineage.Complete, "", "")
			}
			run := id()
			b.run(g.team[j], j, kind, run, at, names(false, false), names(true, false), lineage.Start, "", parent)
			if k == n-1 && r.IntN(3) == 0 {
				continue
			}
			typ, reason := lineage.Complete, ""
			if r.IntN(6) == 0 {
				typ, reason = []lineage.Type{lineage.Fail, lineage.Abort}[r.IntN(2)], []string{"", "", "reason of " + j}[r.IntN(3)]
			}
			b.run(g.team[j], j, kind, run, at.Add(10*time.Minute), nil, names(true, false), typ, reason, parent)
		}
	}
	judged := map[string]health.Job{}
	runs, err := b.st.AllJobRuns(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	drawn, err := b.st.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range drawn.Jobs {
		judged[j.Name] = health.Defaults().NewJob(j.Name, j.Kind, storesrc.Unscheduled(j.Ref, runs[j.Ref]))
	}
	for _, e := range drawn.Edges {
		for i, l := range g.links {
			if l.job == e.Job.Name && l.table == e.Dataset.Name && l.writes == (e.Access == store.Writes) {
				g.links[i].faded = health.Defaults().Faded(judged[l.job], e.LastSeen, boardNow)
			}
		}
	}
	return b.st
}

// steady is a Live whose answers follow from the name asked about. It
// writes down each question, with who it was asked for and as.
type steady struct {
	mu    sync.Mutex
	asked []string
	// engine gives the engine ID of the run that wrote a table last.
	engine func(table string) string
}

func (s *steady) ask(what string, as view.Credential, name, team string) {
	key := "nobody"
	if as != nil {
		key = as.Key()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, fmt.Sprintf("%s of %s, %s, as %s", what, name, team, key))
}

// questions gives what was asked since the last call, in one order.
func (s *steady) questions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.asked
	s.asked = nil
	slices.Sort(out)
	return out
}

// person is a credential that is only told apart.
type person string

func (p person) Key() string { return string(p) }

func (person) Token(context.Context, string, string) (string, error) { return "", nil }

func (*steady) of(name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return h.Sum64() >> 7
}

func (s *steady) Stream(_ context.Context, as view.Credential, job, team string) (health.StreamAnswers, []journey.Number) {
	s.ask("stream", as, job, team)
	a := health.StreamAnswers{CheckpointAge: health.Answer{Asked: true, Series: []health.Series{{Value: float64(s.of(job) % 1200)}}}}
	if s.of(job)%5 == 0 {
		a.Alerts = health.Answer{Asked: true, Series: []health.Series{{Name: "Down"}}}
	}
	return a, []journey.Number{{Label: "lag", Value: fmt.Sprint(s.of(job) % 100)}}
}

func (s *steady) Lag(_ context.Context, as view.Credential, job, team string) health.Answer {
	s.ask("lag", as, job, team)
	if s.of(job)%4 == 0 {
		return health.Answer{Asked: true, Err: errors.New("no lag of " + job)}
	}
	return health.Answer{Asked: true, Series: []health.Series{{Value: float64(s.of(job) % 5000)}}}
}

func (s *steady) Table(_ context.Context, as view.Credential, d lineage.Ref) health.Snapshots {
	s.ask("table", as, d.Name, "")
	n := s.of(d.Name)
	switch n % 6 {
	case 0:
		return health.Snapshots{Asked: true, Err: errors.New("the catalog is down")}
	case 1:
		return health.Snapshots{Asked: true}
	case 2:
		return health.Snapshots{Asked: true, Found: true}
	}
	var log []time.Time
	for i := range 9 {
		log = append(log, boardNow.Add(-time.Duration(9-i+int(n/6%3))*time.Hour))
	}
	return health.Snapshots{Asked: true, Found: true, Last: &log[8], Engine: "spark", EngineID: strings.ToUpper(s.engine(d.Name)), Log: log}
}

// same fails the test unless two answers have the same JSON or the same
// error, and returns the JSON.
func same(t *testing.T, what string, got any, gotErr error, want any, wantErr error) string {
	t.Helper()
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || errors.Is(gotErr, journey.ErrNotFound) != errors.Is(wantErr, journey.ErrNotFound) {
		t.Fatalf("%s: %v, want %v", what, gotErr, wantErr)
	}
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	w, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(g, w) {
		t.Fatalf("%s:\n got %s\nwant %s", what, g, w)
	}
	return string(g)
}

// everyThrough opens every box.
func everyThrough() []journey.Through {
	var out []journey.Through
	for _, side := range []journey.Direction{journey.Upstream, journey.Downstream} {
		for _, team := range []string{"unowned", "team-c", "team-b", "team-a", "team-z"} {
			out = append(out, journey.Through{Side: side, Team: team})
		}
	}
	return out
}

// Whatever the graph, the viewer and the question, an answer is byte for
// byte the reference's, and holds no name of a hidden hop.
func TestDrawnAsTheReference(t *testing.T) {
	seen := map[string]int{}
	var log strings.Builder
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(before)
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 5))
		g := randomLake(r)
		st := g.recordRuns(t, r)
		src := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
		// The last job to write a table, hidden or not, is known by the ID an
		// engine gave its runs.
		asked := &steady{engine: func(table string) string {
			by := ""
			for _, l := range g.links {
				if l.table == table && l.writes && !l.faded {
					by = "engine of " + l.job
				}
			}
			return by
		}}
		live := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return boardNow }).Reading(asked, time.Minute)
		names := slices.Concat(g.jobs, g.tables)
		for _, v := range viewers {
			v.As = person(fmt.Sprint("a person of ", v.Teams))
			got, gotErr := src.Summaries(ctx, v)
			want, wantErr := storesrc.Reference{Source: src.Source}.Summaries(ctx, v)
			what := fmt.Sprintf("graph %d, seen by %v", seed, v.Teams)
			g.hiddenIn(t, v, same(t, what+", the list", got, gotErr, want, wantErr), what)
			seen["summary"] += len(got.Journeys)

			for k := range 6 {
				root := names[r.IntN(len(names))]
				dir := []journey.Direction{journey.Upstream, journey.Downstream, journey.Both, journey.Both, journey.Both, ""}[r.IntN(6)]
				depth := r.IntN(7)
				var through []journey.Through
				for _, one := range everyThrough() {
					if r.IntN(2) == 0 {
						through = append(through, one)
					}
				}
				s := []*storesrc.Level{src, live}[k%2]
				what := fmt.Sprintf("%s, %s %q %d through %v, live %v", what, root, dir, depth, through, s == live)
				got, gotErr := s.Journey(ctx, v, g.id(root), dir, depth, through...)
				questions := asked.questions()
				want, wantErr := storesrc.Reference{Source: s.Source}.Journey(ctx, v, g.id(root), dir, depth, through...)
				if again := asked.questions(); !slices.Equal(questions, again) {
					t.Fatalf("%s: asked %q, want %q", what, questions, again)
				}
				seen["question"] += len(questions)
				body := same(t, what, got, gotErr, want, wantErr)
				if gotErr != nil {
					seen["refused"]++
				} else {
					g.hiddenIn(t, v, body, what)
					count(seen, got)
				}

				hist, gotErr := src.History(ctx, v, g.id(root))
				old, wantErr := storesrc.Reference{Source: src.Source}.History(ctx, v, g.id(root))
				body = same(t, what+", the history", hist, gotErr, old, wantErr)
				if gotErr == nil {
					g.hiddenIn(t, v, body, what+", the history")
					seen["history run"] += len(hist.Runs)
				}
			}
		}
		for _, l := range g.links {
			if l.faded {
				seen["faded edge"]++
			}
		}
	}
	if log.Len() > 0 {
		t.Errorf("logged: %.500s", log.String())
	}
	t.Logf("compared %v", seen)
	for _, what := range []string{"summary", "question", "written by a hidden job", "refused", "history run", "faded edge", "box", "opened", "continues", "cut at 20", "neighbour", "cycle",
		"cause outside", "cause of two", "ok", "late", "failed", "unknown", "topic", "stream", "dashboard", "beyond", "a hidden writer"} {
		if seen[what] < 20 {
			t.Errorf("%s was compared %d times, too few to say anything", what, seen[what])
		}
	}
}

// count counts what a journey holds.
func count(seen map[string]int, j journey.Journey) {
	state := map[string]journey.State{}
	joined := map[string]bool{}
	for _, h := range j.Hops {
		state[h.ID] = h.State
		seen[string(h.State)]++
		seen[string(h.Kind)]++
		if h.Beyond != nil {
			seen["beyond"]++
		}
		if h.AtRisk != nil && h.AtRisk.Cause == "" {
			seen["cause outside"]++
		}
		if h.Box != nil {
			seen["box"]++
			if h.Box.Continues {
				seen["continues"]++
			}
		} else if h.Role == journey.RoleDataset && h.Detail.Reason != "" && strings.HasPrefix(h.Detail.Reason, "another team's") {
			seen["neighbour"]++
		}
		if h.Detail != nil && slices.ContainsFunc(h.Detail.Inputs, func(n string) bool { return strings.HasPrefix(n, "a job ") }) {
			seen["a hidden writer"]++
		}
		if h.Kind == journey.KindTable && h.Detail != nil && strings.Contains(h.Detail.Status, " by a job ") {
			seen["written by a hidden job"]++
		}
	}
	behind, feeding := map[string]int{}, map[string]int{}
	for _, e := range j.Edges {
		joined[e.From+e.To] = true
		if joined[e.To+e.From] {
			seen["cycle"]++
		}
		if s := state[e.From]; s == journey.StateLate || s == journey.StateFailed {
			feeding[e.To]++
			if feeding[e.To] == 2 {
				seen["cause of two"]++
			}
		}
		for _, h := range j.Hops {
			if h.Box != nil && (h.ID == e.From && h.Box.Side == journey.Downstream || h.ID == e.To && h.Box.Side == journey.Upstream) {
				behind[h.ID]++
			}
		}
	}
	for _, h := range j.Hops {
		if n := behind[h.ID]; n > 0 {
			seen["opened"]++
			if n == journey.MostOpened && h.Box.Continues {
				seen["cut at 20"]++
			}
		}
	}
}

// Behind a box of as many hidden hops as are searched, one the viewer sees
// is found, and with one hop more the search gives up.
func TestTheSearchBehindABoxEndsAsTheReference(t *testing.T) {
	a := view.Viewer{Teams: []string{"team-a"}}
	for _, tc := range []struct {
		hidden    int
		found     bool
		continues bool
	}{{journey.MostSearched - 1, true, false}, {journey.MostSearched, true, false}, {journey.MostSearched + 1, false, true}} {
		// root -> first (b) -> many tables of b, the last of which feeds a job
		// of b that writes a table of a. first is next to a.two as well, and
		// is searched once.
		b := &board{t: t, st: memory.New(), team: map[string]string{"a.root": "team-a", "a.two": "team-a", "a.end": "team-a"}}
		var tables []string
		for i := range tc.hidden - 2 {
			n := fmt.Sprintf("b.t%05d", i)
			b.team[n], tables = "team-b", append(tables, n)
		}
		at := boardNow.Add(-time.Hour)
		b.run("team-a", "mine", store.Batch, storetest.RunID(3), at, []string{"a.root"}, []string{"a.two"}, lineage.Complete, "", "")
		b.run("team-b", "first", store.Batch, storetest.RunID(1), at, []string{"a.root", "a.two"}, tables, lineage.Complete, "", "")
		b.run("team-b", "second", store.Batch, storetest.RunID(2), at, []string{tables[len(tables)-1]}, []string{"a.end"}, lineage.Complete, "", "")
		src := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
		for _, through := range [][]journey.Through{nil, {{Side: journey.Downstream, Team: "team-b"}}} {
			root := storesrc.DatasetID(tableRef("a.root"))
			got, gotErr := src.Journey(ctx, a, root, journey.Downstream, 3, through...)
			want, wantErr := storesrc.Reference{Source: src.Source}.Journey(ctx, a, root, journey.Downstream, 3, through...)
			same(t, fmt.Sprintf("%d hidden hops through %v", tc.hidden, through), got, gotErr, want, wantErr)
			found := slices.ContainsFunc(got.Hops, func(h journey.Hop) bool { return h.Name == "a.end" })
			box := got.Hops[slices.IndexFunc(got.Hops, func(h journey.Hop) bool { return h.Box != nil })].Box
			if found != (tc.found && through != nil) || box.Continues != (tc.continues || through == nil) {
				t.Errorf("%d hidden hops through %v: found %v, continues %v", tc.hidden, through, found, box.Continues)
			}
		}
	}
}
