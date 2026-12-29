// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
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

// ticking is a clock a millisecond later each time it is read, so that no two
// journeys drawn are observed at one moment.
func ticking() func() time.Time {
	var n atomic.Int64
	return func() time.Time { return boardNow.Add(time.Duration(n.Add(1)) * time.Millisecond) }
}

// page is an open journey, and what it shows.
type page struct {
	s       *storesrc.Source
	v       view.Viewer
	root    string
	dir     journey.Direction
	depth   int
	through []journey.Through

	told <-chan struct{}
	next server.Next
	stop func()
	// last was given last, and shown is its JSON.
	last  journey.Journey
	shown string
	// sent is what a stream would have sent, and built what its reader has made
	// of it.
	sent  journey.Sent
	built journey.Journey
}

func (p *page) open() {
	p.told, p.next, p.stop = p.s.Follow(p.root, p.dir, p.depth, p.through...)
	p.shown, p.sent, p.built = "", journey.Sent{}, journey.Journey{}
}

// take asks for another journey, as a stream does once it is told.
func (p *page) take(t testing.TB) (sent bool, err error) {
	t.Helper()
	select {
	case <-p.told:
	default:
	}
	j, ok, err := p.next(ctx, p.v)
	if ok {
		p.last, p.shown = j, text(t, j, err)
		p.build(t)
	}
	return ok, err
}

// changed and wholes count what the pages were sent.
var changed, wholes atomic.Int64

// build does what a reader does with the next event of a stream that sends
// changes, and checks that it ends with the journey as it is.
func (p *page) build(t testing.TB) {
	t.Helper()
	c, whole, err := p.sent.Next(p.last)
	if err != nil {
		t.Fatal(err)
	}
	switch {
	case whole:
		wholes.Add(1)
		p.built = p.last
	case c != nil:
		changed.Add(1)
		p.built.ObservedAt = c.ObservedAt
		p.built.Hops = replaced(t, p.built.Hops, c.Hops, func(h journey.Hop) string { return h.ID })
		p.built.Edges = replaced(t, p.built.Edges, c.Edges, func(e journey.Edge) string { return e.ID })
	}
	if got := text(t, p.built, nil); got != p.shown {
		t.Fatalf("%s: built from changes\n%s\nwant\n%s", p.what(), got, p.shown)
	}
}

func replaced[T any](t testing.TB, all, by []T, id func(T) string) []T {
	t.Helper()
	all = slices.Clone(all)
	for _, x := range by {
		i := slices.IndexFunc(all, func(y T) bool { return id(x) == id(y) })
		if i < 0 {
			t.Fatalf("a change of %s, which the reader does not have", id(x))
		}
		all[i] = x
	}
	return all
}

// what names what the page looks at, and as whom.
func (p *page) what() string {
	return fmt.Sprintf("%v %q %s %s %d %v", p.v.Admin, p.v.Teams, p.root, p.dir, p.depth, p.through)
}

// afresh is what the reference draws from the store as it is now, judged when
// the page was.
func (p *page) afresh(t testing.TB) string {
	t.Helper()
	j, err := storesrc.Reference{Source: p.s}.At(p.last.ObservedAt).Journey(ctx, p.v, p.root, p.dir, p.depth, p.through...)
	if errors.Is(err, journey.ErrNotFound) {
		return "not found"
	}
	return text(t, j, err)
}

// One run in a journey of 300 readers sends a few kilobytes, and a refresh
// that finds nothing new next to nothing.
func TestAChangeIsSmall(t *testing.T) {
	var at atomic.Int64
	now := func() time.Time { return boardNow.Add(time.Duration(at.Load()) * time.Second) }
	b := &board{t: t, st: memory.New(), team: map[string]string{"orders": "team-a"}}
	n := 0
	run := func(job string, when time.Time, typ lineage.Type) {
		n++
		b.team["of."+job] = "team-a"
		b.run("team-a", job, store.Batch, storetest.RunID(n), when, []string{"orders"}, []string{"of." + job}, typ, "", "")
	}
	for i := range 300 {
		for day := 6; day >= 0; day-- {
			run(fmt.Sprintf("job-%03d", i), boardNow.Add(-time.Duration(day)*24*time.Hour-time.Duration(i+10)*time.Minute), lineage.Complete)
		}
	}
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Minute, now)
	var sent journey.Sent
	next := func() (int, bool) {
		j, err := s.Journey(ctx, view.Everything(), storesrc.DatasetID(tableRef("orders")), journey.Both, 3)
		if err != nil {
			t.Fatal(err)
		}
		c, whole, err := sent.Next(j)
		if whole {
			return len(text(t, j, err)), true
		}
		return len(text(t, c, err)), false
	}
	if size, whole := next(); !whole || size < 300_000 {
		t.Fatalf("the first is %d bytes, whole %v", size, whole)
	}
	at.Add(15)
	if size, whole := next(); whole || size > 200 {
		t.Errorf("a quiet refresh is %d bytes, whole %v", size, whole)
	}
	run("job-005", now(), lineage.Fail)
	at.Add(1)
	if size, whole := next(); whole || size > 10_000 || size < 500 {
		t.Errorf("one failed job is %d bytes, whole %v", size, whole)
	}
}

// Whatever is recorded, pruned or left to age, each open journey shows what
// one drawn afresh for that person would, though most are not drawn again, and
// is sent nothing that says the same.
func TestOpenJourneysAreAsDrawnAfresh(t *testing.T) {
	sent, quiet, untold, shared, ended, moved, aged := 0, 0, 0, 0, 0, 0, 0
	changesBefore, wholesBefore := changed.Load(), wholes.Load()
	for seed := range uint64(10) {
		// Without people who come and go, each version is one that everybody
		// was sent, and what they were sent last tells whether another is due.
		steady := seed%2 == 0
		c, st := &clock{}, memory.New()
		r := rand.New(rand.NewPCG(seed, 23))
		tale := &story{r: r, c: c}
		kept := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
		for range 6 {
			tale.step(t, st)
		}
		kept.Level(ctx)
		var pages []*page
		// newest holds what was given last to anybody for one drawing.
		newest := map[string]page{}
		for i := range 36 {
			p := &page{s: kept.Source, v: viewers[i%len(viewers)], dir: []journey.Direction{journey.Both, journey.Upstream, journey.Downstream}[r.IntN(3)], depth: 1 + r.IntN(4)}
			if i%3 == 0 {
				p.dir, p.depth = journey.Both, 4 // so that some look at one thing
			}
			if job, _ := storyJob(r.IntN(storyJobs)); r.IntN(2) == 0 {
				p.root = storesrc.JobID(job)
			} else {
				p.root = storesrc.DatasetID(tableRef(fmt.Sprintf("t%d", r.IntN(storyTables))))
			}
			if r.IntN(2) == 0 {
				p.through = everyThrough()
			}
			p.open()
			pages = append(pages, p)
		}
		for i := range 24 {
			did := tale.step(t, st)
			refreshed := i%6 == 5
			kept.Level(ctx)
			if refreshed {
				kept.Refresh()
			}
			for k, p := range pages {
				what := fmt.Sprintf("story %d, step %d: %s, page %d of %v", seed, i, did, k, p.v.Teams)
				first := p.shown == ""
				if !steady && !first && r.IntN(8) == 0 {
					if r.IntN(2) == 0 {
						p.stop()
						p.open()
					} else {
						// The next of them, so that it is always somebody else.
						at := slices.IndexFunc(viewers, func(v view.Viewer) bool { return storesrc.Shared(v, p.v) })
						p.v = viewers[(at+1+r.IntN(len(viewers)-1))%len(viewers)]
						moved++
					}
					first = true
				}
				if !first && len(p.told) == 0 {
					if refreshed {
						t.Fatalf("%s: not told of a refresh", what)
					}
					untold++
				} else {
					before := p.shown
					stale := first || before != p.afresh(t)
					ok, err := p.take(t)
					switch {
					case errors.Is(err, journey.ErrNotFound):
						p.last.ObservedAt = c.now()
						if got := p.afresh(t); got != "not found" {
							t.Fatalf("%s: ended, and is drawn afresh as %s", what, got)
						}
						p.stop()
						p.open()
						ended++
						continue
					case err != nil:
						t.Fatalf("%s: %v", what, err)
					case ok:
						sent++
						if !stale && !refreshed && steady {
							t.Fatalf("%s: sent another journey, and nothing they see changed", what)
						}
					default:
						if refreshed || first {
							t.Fatalf("%s: sent nothing", what)
						}
						quiet++
					}
					if refreshed && !p.last.ObservedAt.Equal(c.now()) {
						t.Fatalf("%s: observed at %v after a refresh at %v", what, p.last.ObservedAt, c.now())
					}
				}
				if at, ok := newest[p.what()]; !ok || !p.last.ObservedAt.Before(at.last.ObservedAt) {
					newest[p.what()] = *p
				}
				want := p.afresh(t)
				if at := newest[p.what()]; p.shown != want && p.last.ObservedAt.Before(at.last.ObservedAt) && at.shown == at.afresh(t) {
					// What changed counted then, and no longer does in the
					// drawing that somebody who came since was given.
					aged++
					continue
				}
				if p.shown != want {
					t.Fatalf("%s:\nshows %s\n want %s", what, p.shown, want)
				}
			}
			shared += len(pages) - kept.Open()
		}
		for _, p := range pages {
			p.stop()
		}
		if n := kept.Open(); n != 0 {
			t.Fatalf("%d drawings are kept for nobody", n)
		}
	}
	t.Logf("%d sent, %d with nothing to send, %d not told, %d shared, %d ended, %d moved, %d aged", sent, quiet, untold, shared, ended, moved, aged)
	if aged*100 > sent {
		t.Errorf("%d pages await the next refresh, of %d sent", aged, sent)
	}
	for what, n := range map[string]int{"sent": sent, "with nothing to send": quiet, "not told": untold, "shared": shared, "ended": ended, "moved": moved,
		"sent as a change": int(changed.Load() - changesBefore), "sent whole": int(wholes.Load() - wholesBefore)} {
		if n < 100 {
			t.Errorf("%d %s, too few to say anything", n, what)
		}
	}
}

// Only people with the very same teams, or two admins, have one drawing.
func TestWhoSharesADrawing(t *testing.T) {
	teams := func(of ...string) view.Viewer { return view.Viewer{Teams: of} }
	for _, tc := range []struct {
		a, b view.Viewer
		want bool
	}{
		{teams("a", "b"), teams("b", "a", "b"), true},
		{teams(), view.Viewer{}, true},
		{view.Viewer{Admin: true, Teams: []string{"a"}}, view.Everything(), true},
		{view.Viewer{Teams: []string{"a"}, As: person("x")}, view.Viewer{Teams: []string{"a"}, As: person("y")}, true},
		{teams("a", "b"), teams("a"), false},
		{teams("a", "b"), teams("a", "b", "c"), false},
		{teams("a", "b"), teams("a", "c"), false},
		{teams("a", "b"), teams("ab"), false},
		{teams("a,b"), teams("a", "b"), false},
		{teams(`a""b`), teams("a", "b"), false},
		{teams(`a"`, "b"), teams("a", `"b`), false},
		{teams("a\xff"), teams("a\xfe"), false},
		{teams(""), teams(), false},
		{teams("a"), view.Viewer{Admin: true, Teams: []string{"a"}}, false},
		{teams(), view.Everything(), false},
	} {
		if got := storesrc.Shared(tc.a, tc.b); got != tc.want {
			t.Errorf("%q and %q share: %v, want %v", tc.a.Teams, tc.b.Teams, got, tc.want)
		}
	}
}

// People open the same journey, each with other teams than the next by one.
// Nobody is sent a word of a hop hidden from them, at any time, and nothing of
// one is logged.
func TestNoStreamHoldsAHiddenName(t *testing.T) {
	t.Run("whole journeys", func(t *testing.T) { noStreamHoldsAHiddenName(t, "") })
	t.Run("changes", func(t *testing.T) { noStreamHoldsAHiddenName(t, "&changes=1") })
}

func noStreamHoldsAHiddenName(t *testing.T, query string) {
	var log strings.Builder
	var logs sync.Mutex
	logger := slog.New(slog.NewTextHandler(locked{&logs, &log}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b := &board{t: t, st: shared(t), n: 1000, team: map[string]string{"b.raw": "team-b", "b.mid": "team-b", "b.shared": "team-b",
		"b.private": "team-b", "a.daily": "team-a", "c.copy": "team-c", "c.extra": "team-c", "b.extra": "team-b"}}
	now := &atomic.Int64{}
	s := storesrc.NewLevel(b.st, health.Defaults(), 40*time.Millisecond, func() time.Time { return boardNow.Add(time.Duration(now.Add(1)) * time.Second) }).LogTo(logger)
	s.Linking(boardLinks(t))
	s.Level(ctx)
	all := hops()
	all["c.extra"] = secrets{id: storesrc.DatasetID(tableRef("c.extra")), name: "c.extra"}
	all["b.extra"] = secrets{id: storesrc.DatasetID(tableRef("b.extra")), name: "b.extra"}
	people := []view.Viewer{{}, {Teams: []string{"team-a"}}, {Teams: []string{"team-a", "team-b"}}, {Teams: []string{"team-a", "team-c"}}, {Teams: []string{"team-a", "team-d"}}, view.Everything()}
	hidden := map[int][]string{1: {"dag", "load", "relay", "fix", "copy", "back", "board", "tail", "twin", "b.raw", "b.mid", "c.copy", "free.far", "c.extra", "b.extra"},
		2: {"copy", "board", "c.extra"}, 3: {"dag", "load", "relay", "fix", "back", "tail", "twin", "b.mid", "b.extra"}}
	hidden[4] = hidden[1]
	c, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	bodies := make([]strings.Builder, len(people))
	journeys := make([]int, len(people))
	var wg sync.WaitGroup
	for i, v := range people {
		h := httptest.NewServer(server.New(s.Source, fstest.MapFS{}, logger, server.Options{Viewer: func(context.Context) view.Viewer { return v }}))
		defer h.Close()
		req, err := http.NewRequestWithContext(c, http.MethodGet, h.URL+"/api/v1/journeys/"+all["a.daily"].id+"/live?direction=both&depth=10&through=upstream:team-b&through=downstream:team-c"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := h.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if want := map[bool]int{true: http.StatusNotFound, false: http.StatusOK}[i == 0]; resp.StatusCode != want {
			t.Fatalf("%v: status %d, want %d", v.Teams, resp.StatusCode, want)
		}
		wg.Go(func() {
			lines := bufio.NewScanner(resp.Body)
			lines.Buffer(nil, 1<<20)
			for journeys[i] < 12 && lines.Scan() {
				bodies[i].WriteString(lines.Text() + "\n")
				if l := lines.Text(); l == "event: journey" || l == "event: change" {
					journeys[i]++
				}
			}
		})
	}
	for i := range 20 {
		at := boardNow.Add(time.Duration(i) * time.Second)
		b.run("team-c", "copy", store.Batch, storetest.RunID(100+i), at, []string{"a.daily"}, []string{"c.copy", "c.extra"}, lineage.Fail, "copy-reason", "")
		b.run("team-b", "load", store.Batch, storetest.RunID(200+i), at, []string{"b.raw"}, []string{"b.mid", "b.extra"}, lineage.Fail, "load-reason", "")
		b.run("team-a", "build", store.Batch, storetest.RunID(300+i), at, []string{"b.shared"}, []string{"a.daily"}, lineage.Complete, "", "")
		s.Level(ctx)
		time.Sleep(30 * time.Millisecond)
	}
	wg.Wait()
	for i, v := range people[1:] {
		body := bodies[i+1].String()
		if journeys[i+1] < 12 {
			t.Fatalf("%v was sent %d journeys, want 12", v.Teams, journeys[i+1])
		}
		if !strings.Contains(body, "https://tool.internal/job/build/team-a/") {
			t.Errorf("%v does not see build and its link", v.Teams)
		}
		// b.shared is drawn for all of them, and in full only for its team.
		if full := v.Admin || slices.Contains(v.Teams, "team-b"); !names(body, "b.shared") || strings.Contains(body, "https://tool.internal/dataset/b.shared?") != full {
			t.Errorf("%v is not sent b.shared with a link only if in full: %v", v.Teams, full)
		}
		for _, n := range hidden[i+1] {
			for _, word := range append([]string{all[n].id}, all[n].rest...) {
				if strings.Contains(body, word) {
					t.Errorf("%v is sent %q of %s", v.Teams, word, n)
				}
			}
			if names(body, all[n].name) {
				t.Errorf("%v is sent the name of %s", v.Teams, n)
			}
		}
	}
	for i, n := range map[int]string{2: "load", 3: "copy", 5: "c.extra"} {
		if !names(bodies[i].String(), n) {
			t.Errorf("%v is not sent %s, which they see", people[i].Teams, n)
		}
	}
	logs.Lock()
	defer logs.Unlock()
	for n, x := range all {
		if names(log.String(), x.name) || strings.Contains(log.String(), x.name+"-reason") {
			t.Errorf("the log names %s:\n%s", n, &log)
		}
	}
}

// locked is a writer that many may use.
type locked struct {
	mu *sync.Mutex
	b  *strings.Builder
}

func (l locked) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// personal answers each person with their own name.
type personal struct{ asked atomic.Int64 }

func (p *personal) Stream(_ context.Context, as view.Credential, _, _ string) (health.StreamAnswers, []journey.Number) {
	p.asked.Add(1)
	return health.StreamAnswers{Alerts: health.Answer{Asked: true, Series: []health.Series{{Name: "alert of " + as.Key()}}}},
		[]journey.Number{{Label: "for", Value: "number of " + as.Key()}}
}

func (p *personal) Lag(_ context.Context, as view.Credential, _, _ string) health.Answer {
	return health.Answer{Asked: true, Err: errors.New("lag of " + as.Key())}
}

func (p *personal) Table(_ context.Context, as view.Credential, _ lineage.Ref) health.Snapshots {
	return health.Snapshots{Asked: true, Err: errors.New("table of " + as.Key())}
}

// People of one team share what is recorded, and are each told only what was
// read live with their own rights. One without rights of their own is told
// nothing of the others' either.
func TestALiveAnswerReachesNobodyElse(t *testing.T) {
	b := &board{t: t, st: memory.New(), topics: map[string]bool{"a.events": true}, team: map[string]string{"a.events": "team-a", "a.out": "team-a"}}
	at := boardNow.Add(-time.Hour)
	b.run("team-a", "pump", store.Stream, storetest.RunID(1), at, []string{"a.events"}, []string{"a.out"}, lineage.Start, "", "")
	c, live := &clock{}, &personal{}
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, c.now).Reading(live, time.Second)
	s.Level(ctx)
	people := []string{"ann", "bob", "cat", "dan"}
	var pages []*page
	for _, n := range people {
		p := &page{s: s.Source, v: view.Viewer{Teams: []string{"team-a"}, As: person(n)}, root: storesrc.JobID(jobRef("team-a", "pump")), dir: journey.Both, depth: 2}
		p.open()
		defer p.stop()
		pages = append(pages, p)
	}
	for round := range 20 {
		c.add(time.Second)
		b.run("team-a", "pump", store.Stream, storetest.RunID(2+round), at.Add(time.Duration(round)*time.Minute), []string{"a.events"}, []string{"a.out"}, lineage.Start, "", "")
		s.Level(ctx)
		before := s.Draws()
		var wg sync.WaitGroup
		for _, p := range pages {
			wg.Go(func() {
				if ok, err := p.take(t); err != nil || !ok {
					t.Errorf("round %d: %v %v", round, ok, err)
				}
			})
		}
		wg.Wait()
		if n := s.Draws() - before; n > 2 || s.Open() != 1 {
			t.Errorf("round %d: %d drawings of %d boards for one change, want 2 at most, to compare and to show", round, n, s.Open())
		}
		for i, p := range pages {
			for k, n := range people {
				for _, what := range []string{"alert of ", "number of ", "lag of ", "table of "} {
					if strings.Contains(p.shown, what+n) != (i == k) {
						t.Fatalf("round %d: %s is shown %q %v, want %v", round, people[i], what+n, i != k, i == k)
					}
				}
			}
		}
	}
	if n := live.asked.Load(); n != 80 {
		t.Errorf("asked %d times about the stream, want once for each person and round", n)
	}
	s.Reading(nil, 0)
	p := &page{s: s.Source, v: view.Viewer{Teams: []string{"team-a"}}, root: pages[0].root, dir: journey.Both, depth: 2}
	p.open()
	defer p.stop()
	if ok, err := p.take(t); err != nil || !ok || strings.Contains(p.shown, " of ann") || s.Open() != 1 {
		t.Errorf("the shared part: %v %v %s", ok, err, p.shown)
	}
}

// Somebody who opens a journey is given one of the last second. Those who
// have it open are not told, and what the newcomer brought does not reach them
// with the next event that they may not see.
func TestANewcomerGivesNoEventAway(t *testing.T) {
	b := &board{t: t, st: shared(t), n: 1000, team: map[string]string{"b.mid": "team-b", "b.raw": "team-b", "a.daily": "team-a", "b.shared": "team-b"}}
	c := &clock{}
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	open := func() *page {
		p := &page{s: s.Source, v: ofA, root: storesrc.DatasetID(tableRef("a.daily")), dir: journey.Both, depth: 10}
		p.open()
		t.Cleanup(p.stop)
		if ok, err := p.take(t); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return p
	}
	old := open()
	<-old.told
	c.add(5 * time.Second)
	s.Level(ctx)
	if came := open(); !came.last.ObservedAt.Equal(c.now()) {
		t.Errorf("a newcomer is given a journey of %v, want one of now, %v", came.last.ObservedAt, c.now())
	}
	if len(old.told) != 0 {
		t.Error("the others are told of a newcomer")
	}
	b.run("team-b", "load", store.Batch, storetest.RunID(50), c.now(), []string{"b.raw"}, []string{"b.mid"}, lineage.Complete, "", "")
	c.add(5 * time.Second)
	s.Level(ctx)
	if ok, err := old.take(t); ok || err != nil {
		t.Errorf("an event of a hidden job: sent %v, %v", ok, err)
	}

	// The event is there when the newcomer comes, and the others are told.
	b.run("team-a", "build", store.Batch, storetest.RunID(51), c.now(), []string{"b.shared"}, []string{"a.daily"}, lineage.Complete, "", "")
	s.Level(ctx)
	<-old.told
	came := open()
	if len(old.told) != 1 {
		t.Error("a newcomer hides an event from the others")
	}
	if ok, err := old.take(t); !ok || err != nil || old.shown != came.shown {
		t.Errorf("a run of their own job: sent %v, %v\n%s\n%s", ok, err, old.shown, came.shown)
	}
}

// While every worker is busy nothing is drawn, and what was missed meanwhile is
// drawn once.
func TestOneThatFellBehindIsDrawnOnce(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 5)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	p := &page{s: s.Source, v: view.Everything(), root: storesrc.JobID(jobRef("team-a", "job00003")), dir: journey.Both, depth: 1}
	p.open()
	defer p.stop()
	if _, err := p.take(t); err != nil {
		t.Fatal(err)
	}
	release, before := s.Busy(), s.Draws()
	var sent atomic.Bool
	done := make(chan struct{})
	for n := 2; n < 8; n++ {
		c.add(time.Second)
		run(3, n)
		s.Level(ctx)
		if n == 3 {
			go func() {
				defer close(done)
				ok, err := p.take(t)
				sent.Store(ok && err == nil)
			}()
			time.Sleep(20 * time.Millisecond)
		}
	}
	if n := s.Draws() - before; n != 0 {
		t.Errorf("%d drawings with no worker free", n)
	}
	release()
	<-done
	if n := s.Draws() - before; n != 2 || !sent.Load() {
		t.Errorf("sent %v after %d drawings, want one to compare and one to show", sent.Load(), n)
	}
	if !slices.ContainsFunc(p.last.Hops, func(h journey.Hop) bool { return runOf(h) == 7 }) {
		t.Errorf("the last run is not shown: %s", p.shown)
	}
}

// A change somewhere else draws nothing again.
func TestAChangeElsewhereDrawsNothing(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	run := row(t, st, 40)
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	var pages []*page
	for i := range 40 {
		p := &page{s: s.Source, v: view.Everything(), root: storesrc.JobID(jobRef("team-a", fmt.Sprintf("job%05d", i))), dir: journey.Downstream, depth: 1}
		p.open()
		defer p.stop()
		if _, err := p.take(t); err != nil {
			t.Fatal(err)
		}
		<-p.told
		pages = append(pages, p)
	}
	before := s.Draws()
	run(30, 2)
	s.Level(ctx)
	var told []int
	for i, p := range pages {
		if len(p.told) > 0 {
			told = append(told, i)
			if _, err := p.take(t); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A run changes its job and two tables. A journey that ends beside one of
	// them is told, and so is each one downstream, which risk comes to.
	if len(told) == 0 || told[0] < 28 || !slices.Contains(told, 30) || s.Draws() == before {
		t.Errorf("told %v, with %d drawings", told, s.Draws()-before)
	}
}

// Readers, newcomers and a graph that keeps changing, all at once: in the end
// each page shows what one drawn afresh does.
func TestOpenJourneysWhileEverythingChanges(t *testing.T) {
	st := memory.New()
	run := row(t, st, 12)
	now := &atomic.Int64{}
	s := storesrc.NewLevel(st, health.Defaults(), 20*time.Millisecond, func() time.Time { return boardNow.Add(time.Duration(now.Load())) })
	s.Level(ctx)
	c, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	pages := make([]*page, 48)
	for i := range pages {
		p := &page{s: s.Source, v: []view.Viewer{view.Everything(), ofA, {Teams: []string{"team-a", "team-b"}}}[i%3],
			root: storesrc.JobID(jobRef("team-a", fmt.Sprintf("job%05d", i%6))), dir: journey.Both, depth: 2}
		pages[i] = p
		p.open()
		wg.Go(func() {
			for n := 0; ; n++ {
				if _, err := p.take(t); err != nil {
					t.Error(err)
					return
				}
				if i%4 == 0 && n%5 == 4 {
					p.stop()
					p.open()
					continue
				}
				select {
				case <-p.told:
				case <-c.Done():
					return
				}
			}
		})
	}
	for n := 2; n < 120; n++ {
		now.Add(int64(300 * time.Millisecond))
		run(n%12, n)
		if n%40 == 0 {
			s.Drop()
		}
		s.Level(ctx)
		time.Sleep(time.Millisecond)
	}
	stop()
	wg.Wait()
	for i, p := range pages {
		if _, err := p.take(t); err != nil {
			t.Fatal(err)
		}
		if want := p.afresh(t); p.shown != want {
			t.Errorf("page %d:\nshows %s\n want %s", i, p.shown, want)
		}
		p.stop()
	}
	if n := s.Open(); n != 0 {
		t.Errorf("%d drawings are kept for nobody", n)
	}
}

// The list is read once a second whatever is open, and a page is told once the
// change can be drawn.
func TestOpenJourneysShareOneReaderOfChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &lab{Store: memory.New()}
		// A slow read leaves time between a change read and one drawn.
		st.hops = func([]storeHop) error { time.Sleep(300 * time.Millisecond); return nil }
		run := row(t, st, 5)
		s := keep(t, st, time.Hour)
		time.Sleep(2500 * time.Millisecond)
		var pages []*page
		for range 2 {
			p := &page{s: s, v: view.Everything(), root: storesrc.JobID(jobRef("team-a", "job00003")), dir: journey.Both, depth: 1}
			p.open()
			defer p.stop()
			if ok, err := p.take(t); err != nil || !ok {
				t.Fatal(ok, err)
			}
			pages = append(pages, p)
		}
		for _, p := range pages {
			_, _ = p.take(t)
		}
		before := st.reads.Load()
		time.Sleep(10 * time.Second)
		if n := st.reads.Load() - before; n < 9 || n > 11 {
			t.Errorf("%d reads in 10 s, want one a second", n)
		}
		run(3, 2)
		for _, p := range pages {
			select {
			case <-p.told:
			case <-time.After(5 * time.Second):
				t.Fatal("not told of an event")
			}
			if ok, err := p.take(t); err != nil || !ok || !slices.ContainsFunc(p.last.Hops, func(h journey.Hop) bool { return runOf(h) == 2 }) {
				t.Errorf("told of a run that is not drawn: %v %v", ok, err)
			}
		}
	})
}

// A graph replaced while a journey is drawn from the one before it has the
// journey drawn again.
func TestAChangeWhileDrawingIsNotLost(t *testing.T) {
	st := &lab{Store: memory.New()}
	run := row(t, st, 5)
	var meanwhile func()
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time {
		if f := meanwhile; f != nil {
			meanwhile = nil
			f()
		}
		return boardNow
	})
	s.Level(ctx)
	p := &page{s: s.Source, v: view.Everything(), root: storesrc.JobID(jobRef("team-a", "job00003")), dir: journey.Both, depth: 1}
	p.open()
	defer p.stop()
	meanwhile = func() {
		run(3, 2)
		s.Drop()
		s.Level(ctx)
	}
	shows := func(n int) bool {
		return slices.ContainsFunc(p.last.Hops, func(h journey.Hop) bool { return runOf(h) == n })
	}
	// The drawing tells of itself, which take has not heard yet.
	if ok, err := p.take(t); err != nil || !ok || shows(2) {
		t.Fatalf("drawn from the graph before: %v %v %s", ok, err, p.shown)
	}
	if len(p.told) != 1 {
		t.Fatal("not told of the new graph")
	}
	if ok, err := p.take(t); err != nil || !ok || !shows(2) {
		t.Errorf("sent %v (%v), without the run recorded meanwhile: %s", ok, err, p.shown)
	}
}

// Whatever changes between the two drawings made for somebody new, and however
// often, those who have the journey open are told of what they see.
func TestAChangeWhileANewcomerIsDrawnIsNotLost(t *testing.T) {
	for _, changes := range [][]string{{"near"}, {"far", "near"}, {"far", "far", "near"}, {"far", "far", "handed over"}, {"far", "far", "far"}} {
		t.Run(strings.Join(changes, ", "), func(t *testing.T) {
			st := &lab{Store: memory.New()}
			run := row(t, st, 30)
			moved, handed := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}, false
			st.owners = func(owners map[store.HopRef]string) error {
				if handed {
					owners[moved] = "team-b"
				}
				return nil
			}
			st.hops = func(refs []store.HopRef) error {
				if handed && slices.Contains(refs, moved) {
					return errRead
				}
				return nil
			}
			c := &clock{}
			s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
			s.Level(ctx)
			s.Level(ctx)
			var pages []*page
			open := func() {
				p := &page{s: s.Source, v: ofA, root: storesrc.DatasetID(tableRef("t00003")), dir: journey.Both, depth: 1}
				p.open()
				t.Cleanup(p.stop)
				if ok, err := p.take(t); err != nil || !ok {
					t.Fatal(ok, err)
				}
				pages = append(pages, p)
			}
			open()
			c.add(5 * time.Second)
			drawings, left := 0, changes
			s.Drawing(open, func() {
				// Each odd one is compared with the one after it.
				if drawings++; drawings%2 == 0 || len(left) == 0 {
					return
				}
				switch left[0] {
				case "near":
					run(3, 9)
				case "far":
					run(20, 5+len(left))
				default:
					handed = true
					c.add(2 * time.Minute)
				}
				s.Turn(ctx)
				left = left[1:]
			})
			if len(left) != 0 {
				t.Fatalf("%v did not come between two drawings", left)
			}
			for _, p := range pages {
				for len(p.told) > 0 {
					if _, err := p.take(t); err != nil {
						t.Fatal(err)
					}
				}
			}
			drawn := func(j journey.Journey) (out []string) {
				for _, h := range j.Hops {
					out = append(out, fmt.Sprintf("%s/%d", h.Name, runOf(h)))
				}
				slices.Sort(out)
				return out
			}
			now, err := s.Source.Journey(ctx, ofA, pages[0].root, journey.Both, 1)
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range pages {
				if got, want := drawn(p.last), drawn(now); !slices.Equal(got, want) {
					t.Errorf("page %d shows %v and is told nothing more, want %v", i, got, want)
				}
			}
		})
	}
}

// A hop taken out of the graph goes from the open journeys at once: when it has
// another owner, and when neither it nor its owner could be read for five
// minutes.
func TestAHopTakenOutLeavesOpenJourneys(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		st, c := &lab{Store: memory.New()}, &clock{}
		run := row(t, st, 6)
		moved, fails, gone := storeHop{Kind: store.JobHop, Ref: jobRef("team-a", "job00003")}, false, false
		st.owners = func(owners map[store.HopRef]string) error {
			if gone && unknown {
				return errRead
			}
			if gone {
				owners[moved] = "team-b"
			}
			return nil
		}
		st.hops = func(refs []store.HopRef) error {
			if fails && slices.Contains(refs, moved) {
				return errRead
			}
			return nil
		}
		s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
		s.Level(ctx)
		s.Level(ctx)
		fails = true
		run(3, 2)
		for range 20 {
			s.Turn(ctx)
		}
		if n := s.Kept().Unread; n != 1 {
			t.Fatalf("%d hops are stuck, want one", n)
		}
		p := &page{s: s.Source, v: ofA, root: storesrc.DatasetID(tableRef("t00003")), dir: journey.Both, depth: 1}
		p.open()
		defer p.stop()
		if _, err := p.take(t); err != nil || !strings.Contains(p.shown, moved.Name) {
			t.Fatalf("at first: %v %s", err, p.shown)
		}
		<-p.told
		gone = true
		c.add(6 * time.Minute)
		s.Turn(ctx)
		if len(p.told) == 0 {
			t.Errorf("owners unknown %v: not told", unknown)
		}
		if ok, err := p.take(t); err != nil || !ok || strings.Contains(p.shown, moved.Name) {
			t.Errorf("owners unknown %v: sent %v, %v: %s", unknown, ok, err, p.shown)
		}
	}
}

// Journeys opened all at once are drawn a few at one time.
func TestAFewJourneysAreDrawnAtOneTime(t *testing.T) {
	st := memory.New()
	row(t, st, 60)
	var drawing, most atomic.Int64
	var counts atomic.Bool
	// Each first drawing asks for the time once.
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time {
		if counts.Load() {
			n := drawing.Add(1)
			for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
			}
			time.Sleep(5 * time.Millisecond)
			drawing.Add(-1)
		}
		return boardNow
	})
	s.Level(ctx)
	counts.Store(true)
	var wg sync.WaitGroup
	for i := range 60 {
		p := &page{s: s.Source, v: view.Everything(), root: storesrc.JobID(jobRef("team-a", fmt.Sprintf("job%05d", i))), dir: journey.Both, depth: 1}
		p.open()
		defer p.stop()
		wg.Go(func() {
			if ok, err := p.take(t); err != nil || !ok {
				t.Error(ok, err)
			}
		})
	}
	wg.Wait()
	if limit := int64(max(1, runtime.GOMAXPROCS(0)/2)); most.Load() > limit || most.Load() < min(2, limit) {
		t.Errorf("%d drawn at one time, want up to %d", most.Load(), limit)
	}
}
