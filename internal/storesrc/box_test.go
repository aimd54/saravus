// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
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

// link is a job reading or writing a table. A faded one was last seen too
// long ago to be drawn.
type link struct {
	job, table    string
	writes, faded bool
}

// lake is a random graph as recorded: the team of each hop, by name, and
// what joins them.
type lake struct {
	team         map[string]string
	jobs, tables []string
	links        []link
}

func randomLake(r *rand.Rand) lake {
	g := lake{team: map[string]string{}}
	// In a wide graph, a few jobs of one team join many tables of another.
	wide := r.IntN(6) == 0
	teams := []string{"team-a", "team-b", "team-c", "unowned"}[:2+r.IntN(3)]
	// A name of a fixed width, so that none is a part of another.
	name := func(i int) string { return fmt.Sprintf("canary%03d", i) }
	jobs, tables, most := 3+r.IntN(12), 3+r.IntN(12), 4
	if wide {
		jobs, tables, most = 3, 40, 60
	}
	order := r.Perm(jobs + tables)
	for i := range jobs + tables {
		n := name(order[i])
		g.team[n] = teams[r.IntN(len(teams))]
		if wide && r.IntN(8) > 0 {
			g.team[n] = map[bool]string{true: "team-b", false: "team-a"}[i < jobs]
		}
		if i < jobs {
			g.jobs = append(g.jobs, n)
		} else {
			g.tables = append(g.tables, n)
		}
	}
	for _, j := range g.jobs {
		taken := map[string]bool{}
		for range 1 + r.IntN(most) {
			l := link{job: j, table: g.tables[r.IntN(tables)], writes: r.IntN(2) == 0, faded: r.IntN(8) == 0}
			if key := fmt.Sprint(l.table, l.writes); !taken[key] {
				taken[key] = true
				g.links = append(g.links, l)
			}
		}
	}
	return g
}

func (g lake) record(t *testing.T) store.Store {
	b := &board{t: t, st: memory.New(), team: map[string]string{}, topics: map[string]bool{}}
	for _, n := range g.tables {
		b.team[n] = g.team[n]
		// A table is recorded once named, even when nothing drawn joins it.
		b.run("team-z", "first", store.Batch, storetest.RunID(9999), boardNow.Add(-101*24*time.Hour), []string{n}, nil, lineage.Start, "", "")
	}
	for i, j := range g.jobs {
		for k, faded := range []bool{true, false} {
			var reads, writes []string
			for _, l := range g.links {
				if l.job == j && (l.faded || !faded) && l.faded == faded {
					if l.writes {
						writes = append(writes, l.table)
					} else {
						reads = append(reads, l.table)
					}
				}
			}
			at, end := boardNow.Add(-time.Hour), lineage.Fail
			if faded {
				at, end = boardNow.Add(-100*24*time.Hour), lineage.Start
			}
			b.run(g.team[j], j, store.Batch, storetest.RunID(2*i+k+1), at, reads, writes, end, "reason of "+j, "")
		}
	}
	return b.st
}

func (g lake) id(name string) string {
	if slices.Contains(g.jobs, name) {
		return storesrc.JobID(jobRef(g.team[name], name))
	}
	return storesrc.DatasetID(tableRef(name))
}

// drawnEdges are the pairs of names, from what feeds to what is fed.
func (g lake) drawnEdges() [][2]string {
	var out [][2]string
	for _, l := range g.links {
		switch {
		case l.faded:
		case l.writes:
			out = append(out, [2]string{l.job, l.table})
		default:
			out = append(out, [2]string{l.table, l.job})
		}
	}
	return out
}

// visible is the rule for what v sees, by name.
func (g lake) visible(v view.Viewer) map[string]bool {
	mine := func(n string) bool {
		return v.Admin || g.team[n] != "unowned" && slices.Contains(v.Teams, g.team[n])
	}
	out := map[string]bool{}
	for n := range g.team {
		out[n] = mine(n)
	}
	for _, l := range g.links {
		if !l.faded && mine(l.job) {
			out[l.table] = true
		}
	}
	return out
}

// expected is a journey by the rule for boxes, written for reading alone:
// each step scans every edge.
func (g lake) expected(v view.Viewer, root string, dir journey.Direction, depth int, through []journey.Through) (lines []string, cut bool) {
	sees, edges := g.visible(v), g.drawnEdges()
	// beside lists what the hops of set are next to on a side.
	beside := func(side journey.Direction, set map[string]bool) map[string]bool {
		out := map[string]bool{}
		for _, e := range edges {
			if side == journey.Upstream && set[e[1]] {
				out[e[0]] = true
			}
			if side == journey.Downstream && set[e[0]] {
				out[e[1]] = true
			}
		}
		return out
	}
	type team struct {
		side journey.Direction
		name string
	}
	reached, boxes := map[journey.Direction]map[string]bool{}, map[team]bool{}
	drawn := map[string]bool{root: true}
	for _, side := range []journey.Direction{journey.Upstream, journey.Downstream} {
		if dir != side && dir != journey.Both {
			continue
		}
		set := map[string]bool{root: true}
		for range depth {
			for n := range beside(side, set) {
				if sees[n] {
					set[n], drawn[n] = true, true
				} else {
					boxes[team{side, g.team[n]}] = true
				}
			}
		}
		reached[side] = set
	}
	// behind lists what a box leads to, a step at a time.
	behind := func(b team) []string {
		hidden, visible := map[string]bool{}, map[string]bool{}
		for n := range beside(b.side, reached[b.side]) {
			if !sees[n] && g.team[n] == b.name {
				hidden[n] = true
			}
		}
		var out []string
		for range len(g.team) {
			var step []string
			for n := range beside(b.side, hidden) {
				if sees[n] && !visible[n] {
					visible[n] = true
					step = append(step, n)
				}
				if !sees[n] && g.team[n] == b.name {
					hidden[n] = true
				}
			}
			slices.Sort(step)
			out = append(out, step...)
		}
		return out
	}
	shown, before := map[team][]string{}, map[string]bool{}
	for n := range drawn {
		before[n] = true
	}
	for b := range boxes {
		if !slices.Contains(through, journey.Through{Side: b.side, Team: b.name}) {
			continue
		}
		for _, n := range behind(b) {
			if before[n] {
				continue
			}
			if len(shown[b]) == 20 {
				cut = true
				break
			}
			shown[b], drawn[n] = append(shown[b], n), true
		}
	}
	for n := range drawn {
		left := map[journey.Direction]int{}
		for side, set := range reached {
			if !set[n] {
				continue
			}
			teams := map[string]bool{}
			for m := range beside(side, map[string]bool{n: true}) {
				if sees[m] && !drawn[m] {
					left[side]++
				}
				if !sees[m] && !boxes[team{side, g.team[m]}] {
					teams[g.team[m]] = true
				}
			}
			left[side] += len(teams)
		}
		lines = append(lines, fmt.Sprintf("hop %s +%d +%d", n, left[journey.Upstream], left[journey.Downstream]))
	}
	for _, e := range edges {
		if drawn[e[0]] && drawn[e[1]] {
			lines = append(lines, fmt.Sprintf("edge %s %s", e[0], e[1]))
		}
	}
	for b := range boxes {
		label := fmt.Sprintf("%s box of %s", b.side, b.name)
		more := slices.ContainsFunc(behind(b), func(n string) bool { return !drawn[n] })
		lines = append(lines, fmt.Sprintf("%s, continues %v", label, more))
		join := func(near bool, n string) {
			if near == (b.side == journey.Upstream) {
				lines = append(lines, fmt.Sprintf("edge %s %s", label, n))
			} else {
				lines = append(lines, fmt.Sprintf("edge %s %s", n, label))
			}
		}
		for n := range reached[b.side] {
			for m := range beside(b.side, map[string]bool{n: true}) {
				if !sees[m] && g.team[m] == b.name {
					join(true, n)
					break
				}
			}
		}
		for _, n := range shown[b] {
			join(false, n)
		}
	}
	slices.Sort(lines)
	return lines, cut
}

// told is a journey as served, in the words of expected.
func told(j journey.Journey) []string {
	name := map[string]string{}
	var lines []string
	for _, h := range j.Hops {
		if h.Box != nil {
			name[h.ID] = fmt.Sprintf("%s box of %s", h.Box.Side, h.Team)
			lines = append(lines, fmt.Sprintf("%s, continues %v", name[h.ID], h.Box.Continues))
			continue
		}
		name[h.ID] = h.Name
		b := journey.Beyond{}
		if h.Beyond != nil {
			b = *h.Beyond
		}
		lines = append(lines, fmt.Sprintf("hop %s +%d +%d", h.Name, b.Upstream, b.Downstream))
	}
	for _, e := range j.Edges {
		lines = append(lines, fmt.Sprintf("edge %s %s", name[e.From], name[e.To]))
	}
	slices.Sort(lines)
	return lines
}

var viewers = []view.Viewer{{Teams: []string{"team-a"}}, {Teams: []string{"team-b", "unowned"}}, {Teams: []string{"team-a", "team-c"}}, {Admin: true}}

// hiddenIn fails the test when body holds the name or the ID of a hop that
// v does not see.
func (g lake) hiddenIn(t *testing.T, v view.Viewer, body, what string) {
	t.Helper()
	for n, sees := range g.visible(v) {
		if !sees && (strings.Contains(body, n) || strings.Contains(body, g.id(n))) {
			t.Fatalf("%s, seen by %v, holds hidden %s: %s", what, v.Teams, n, body)
		}
	}
}

// The journeys drawn are those of the rule, whatever the graph, the viewer
// and the boxes opened, and hold no name of a hidden hop.
func TestBoxesFollowTheRule(t *testing.T) {
	seen := map[string]int{}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		g := randomLake(r)
		s := storesrc.NewLevel(g.record(t), health.Defaults(), time.Hour, func() time.Time { return boardNow })
		for _, l := range g.links {
			if l.faded {
				seen["faded edge"]++
			} else if l.writes && slices.Contains(g.links, link{job: l.job, table: l.table}) {
				seen["cycle"]++
			}
		}
		for _, v := range viewers {
			sees := g.visible(v)
			for range 4 {
				all := slices.Concat(g.jobs, g.tables)
				root := all[r.IntN(len(all))]
				if !sees[root] {
					continue
				}
				dir := []journey.Direction{journey.Upstream, journey.Downstream, journey.Both}[r.IntN(3)]
				depth := 1 + r.IntN(5)
				var through []journey.Through
				for _, side := range []journey.Direction{journey.Upstream, journey.Downstream} {
					for _, team := range []string{"unowned", "team-c", "team-b", "team-a", "team-z"} {
						if r.IntN(2) == 0 {
							through = append(through, journey.Through{Side: side, Team: team})
						}
					}
				}
				what := fmt.Sprintf("graph %d, %s %s %d through %v", seed, root, dir, depth, through)
				j, err := s.Journey(ctx, v, g.id(root), dir, depth, through...)
				if err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				if err := journey.Validate(j); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				want, cut := g.expected(v, root, dir, depth, through)
				if got := told(j); !slices.Equal(got, want) {
					t.Fatalf("%s, seen by %v:\n got %s\nwant %s", what, v.Teams, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
				}
				body, err := json.Marshal(j)
				if err != nil {
					t.Fatal(err)
				}
				g.hiddenIn(t, v, string(body), what)
				if cut {
					seen["cut at 20"]++
				}
				for _, h := range j.Hops {
					if h.Box == nil {
						continue
					}
					seen["box"]++
					if h.Box.Continues {
						seen["continues"]++
					}
					far := func(e journey.Edge) bool { return e.To == h.ID }
					if h.Box.Side == journey.Downstream {
						far = func(e journey.Edge) bool { return e.From == h.ID }
					}
					if slices.ContainsFunc(j.Edges, far) {
						seen["opened"]++
					}
				}
			}
		}
	}
	t.Logf("compared %v", seen)
	for _, what := range []string{"box", "continues", "opened", "cut at 20", "faded edge", "cycle"} {
		if seen[what] < 20 {
			t.Errorf("%s was compared %d times, too few to say anything", what, seen[what])
		}
	}
}

// An opened box stays open once live answers are read, and what it shows
// counts when a stream asks whether an event changed the journey.
func TestAnOpenedBoxIsFollowed(t *testing.T) {
	b := &board{t: t, st: memory.New(), team: map[string]string{"a.first": "team-a", "a.second": "team-a", "a.end": "team-a"}}
	at := boardNow.Add(-time.Hour)
	b.run("team-b", "between", store.Batch, storetest.RunID(1), at, []string{"a.first"}, []string{"a.end"}, lineage.Complete, "", "")
	b.run("team-b", "other", store.Batch, storetest.RunID(2), at, []string{"a.second"}, nil, lineage.Complete, "", "")
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return boardNow }).Reading(answering{}, time.Second)
	a := view.Viewer{Teams: []string{"team-a"}}
	_, next, stop := s.Follow(storesrc.DatasetID(tableRef("a.end")), journey.Upstream, 3, journey.Through{Side: journey.Upstream, Team: "team-b"})
	defer stop()
	j, ok, err := next(ctx, a)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if !slices.ContainsFunc(j.Hops, func(h journey.Hop) bool { return h.Name == "a.first" }) {
		t.Errorf("the box shows %v", told(j))
	}
	box := func(j journey.Journey) string {
		return j.Hops[slices.IndexFunc(j.Hops, func(h journey.Hop) bool { return h.Box != nil })].ID
	}
	first := box(j)
	for _, want := range []bool{false, true} {
		if _, got, err := next(ctx, a); err != nil || got != want {
			t.Errorf("another to send %v (%v), want %v", got, err, want)
		}
		b.run("team-b", "between", store.Batch, storetest.RunID(3), at, []string{"a.first", "a.second"}, []string{"a.end"}, lineage.Complete, "", "")
	}
	// More jobs hidden in the box, listed before and after the one it held,
	// leave its ID as it was.
	for i := range 8 {
		b.run("team-b", fmt.Sprintf("a%d", i), store.Batch, storetest.RunID(10+i), at.Add(-time.Duration(i-4)*time.Minute), nil, []string{"a.end"}, lineage.Complete, "", "")
		now, err := s.Journey(ctx, a, storesrc.DatasetID(tableRef("a.end")), journey.Upstream, 3)
		if err != nil {
			t.Fatal(err)
		}
		if got := box(now); got != first {
			t.Fatalf("with %d more hidden jobs, the box is %s, and was %s", i+1, got, first)
		}
	}
}

// Every route and the stream, with every box opened, keep the names, the
// IDs and the failure reasons of hidden hops.
func TestNoHiddenNameIsServed(t *testing.T) {
	streams, boxes := 0, 0
	for seed := range uint64(4) {
		g := randomLake(rand.New(rand.NewPCG(seed, 2)))
		src := storesrc.NewLevel(g.record(t), health.Defaults(), 10*time.Millisecond, ticking())
		q := url.Values{"direction": {"both"}, "depth": {"10"}}
		for _, team := range []string{"team-a", "team-b", "team-c", "unowned"} {
			q["through"] = append(q["through"], "upstream:"+team, "downstream:"+team)
		}
		for _, v := range viewers {
			var log strings.Builder
			h := httptest.NewServer(server.New(src, fstest.MapFS{}, slog.New(slog.NewTextHandler(&log, nil)),
				server.Options{Viewer: func(context.Context) view.Viewer { return v }}))
			_, list := get(t, h, "/api/v1/journeys")
			g.hiddenIn(t, v, list, "the list")
			sees := g.visible(v)
			roots := slices.SortedFunc(slices.Values(slices.Concat(g.jobs, g.tables)), cmp.Compare)
			for _, n := range roots {
				for _, path := range []string{"/api/v1/journeys/" + g.id(n) + "?" + q.Encode(), "/api/v1/hops/" + g.id(n) + "/history",
					"/api/v1/journeys/" + g.id(n) + "/live?" + q.Encode()} {
					status, body := get(t, h, path)
					if want := map[bool]int{true: http.StatusOK, false: http.StatusNotFound}[sees[n]]; status != want {
						t.Fatalf("%s answered %d, want %d", path, status, want)
					}
					g.hiddenIn(t, v, body, path)
					if strings.HasPrefix(body, "retry") {
						streams++
						boxes += strings.Count(body, `"collapsed"`)
					}
				}
			}
			h.Close()
			g.hiddenIn(t, v, log.String(), "the log")
		}
	}
	if streams < 50 || boxes < 50 {
		t.Errorf("read %d streams holding %d boxes, too few to say anything", streams, boxes)
	}
}
