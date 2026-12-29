// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/version"
	"github.com/aimd54/saravus/internal/view"
)

type fake struct {
	j   journey.Journey
	err error
	// script, when set, shapes the answer of the n-th call to Journey, from 1.
	script func(n int, j journey.Journey) (journey.Journey, error)
	// sums and hist, when set, replace the valid summaries and history.
	sums *journey.Summaries
	hist *journey.History
	// same, when set, answers whether the recorded events still draw a journey.
	same    func(j journey.Journey) (bool, error)
	told    chan struct{}
	stopped chan struct{}

	mu sync.Mutex
	// due counts the refreshes not taken yet.
	due    int
	calls  int
	gotDir journey.Direction
	gotDep int
	gotWho view.Viewer
	gotBox []journey.Through
}

// ask remembers who the source was asked as.
func (f *fake) ask(v view.Viewer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotWho = v
}

// viewer is who the source was last asked as.
func (f *fake) viewer() view.Viewer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gotWho
}

func (f *fake) Journey(_ context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	f.ask(v)
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.gotDir, f.gotDep, f.gotBox = dir, depth, through
	f.mu.Unlock()
	if f.err != nil {
		return journey.Journey{}, f.err
	}
	j := f.j
	j.Root = root
	if f.script != nil {
		return f.script(n, j)
	}
	return j, nil
}

// asked is what the source was last asked for.
func (f *fake) asked() (journey.Direction, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gotDir, f.gotDep
}

// opened is what boxes the source was last asked to open, and it forgets.
func (f *fake) opened() []journey.Through {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := f.gotBox
	f.gotBox = nil
	return got
}

// called is how many times the source was asked for a journey.
func (f *fake) called() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fake) Summaries(_ context.Context, v view.Viewer) (journey.Summaries, error) {
	f.ask(v)
	if f.err != nil {
		return journey.Summaries{}, f.err
	}
	if f.sums != nil {
		return *f.sums, nil
	}
	return journey.Summaries{Journeys: []journey.Summary{{
		ID: "dash", Role: journey.RoleDashboard, Kind: journey.KindDashboard, KindLabel: "DASHBOARD",
		Name: "Daily revenue", Team: "team-sales", State: journey.StateFailed,
	}}}, nil
}

func (f *fake) History(_ context.Context, v view.Viewer, id string) (journey.History, error) {
	f.ask(v)
	if f.err != nil {
		return journey.History{}, f.err
	}
	if id != "job" {
		return journey.History{}, journey.ErrNotFound
	}
	if f.hist != nil {
		return *f.hist, nil
	}
	return journey.History{
		Hop: journey.Hop{ID: "job", Role: journey.RoleJob, Kind: journey.KindBatch, KindLabel: "SPARK",
			Name: "daily-revenue", Team: "team-sales", State: journey.StateFailed},
		Runs: []journey.HistoryRun{{ID: "r1", State: journey.StateOK}},
	}, nil
}

// Follow gives a journey the first time and for each refresh. For an event it
// asks same about the last one. Unless a script shapes them, each is observed a
// second after the one before.
func (f *fake) Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (<-chan struct{}, Next, func()) {
	var last journey.Journey
	first := true
	return f.told, func(ctx context.Context, v view.Viewer) (journey.Journey, bool, error) {
		f.ask(v)
		f.mu.Lock()
		due := first || f.due > 0
		if !first && f.due > 0 {
			f.due--
		}
		f.mu.Unlock()
		first = false
		if !due {
			if same, err := f.same(last); err == nil && same {
				return journey.Journey{}, false, nil
			}
		}
		j, err := f.Journey(ctx, v, root, dir, depth, through...)
		if f.script == nil {
			j.ObservedAt = j.ObservedAt.Add(time.Duration(f.called()) * time.Second)
		}
		last = j
		return j, err == nil, err
	}, func() { close(f.stopped) }
}

// refresh tells the stream of a refresh, unless it has stopped, as a real
// source forgets one that has.
func (f *fake) refresh() {
	select {
	case <-f.stopped:
	default:
		f.mu.Lock()
		f.due++
		f.mu.Unlock()
		f.told <- struct{}{}
	}
}

// event tells the stream of a recorded event.
func (f *fake) event() { f.told <- struct{}{} }

// liveFake is a fake whose subscription a test can drive and watch.
func liveFake(j journey.Journey) *fake {
	return &fake{j: j, told: make(chan struct{}, 1), stopped: make(chan struct{})}
}

func oneHop() journey.Journey {
	return journey.Journey{Direction: journey.Upstream, Depth: 3, Hops: []journey.Hop{{
		ID: "dash", Role: journey.RoleDashboard, Kind: journey.KindDashboard, KindLabel: "DASHBOARD",
		Name: "Daily revenue", Team: "team-sales", State: journey.StateOK,
	}}, Edges: []journey.Edge{}}
}

var ui = fstest.MapFS{
	"index.html":    {Data: []byte("<!doctype html><title>saravus</title>")},
	"assets/app.js": {Data: []byte("console.log(1)")},
	"licenses.md":   {Data: []byte("# Licenses")},
}

func serve(t *testing.T, f *fake, files fstest.MapFS) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(New(f, files, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{}))
	t.Cleanup(s.Close)
	return s
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestJourneyDefaults(t *testing.T) {
	f := &fake{j: oneHop()}
	s := serve(t, f, ui)
	res, body := get(t, s.URL+"/api/v1/journeys/dash")
	if res.StatusCode != 200 {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	var j journey.Journey
	if err := json.Unmarshal([]byte(body), &j); err != nil || j.Root != "dash" || len(j.Hops) != 1 {
		t.Fatalf("body %s (%v)", body, err)
	}
	if dir, dep := f.asked(); dir != journey.Upstream || dep != 3 {
		t.Fatalf("source asked for %s %d, want upstream 3", dir, dep)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
}

func TestJourneyParameters(t *testing.T) {
	f := &fake{j: oneHop()}
	s := serve(t, f, ui)
	if res, _ := get(t, s.URL+"/api/v1/journeys/dash?direction=both&depth=7"); res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	if dir, dep := f.asked(); dir != journey.Both || dep != 7 {
		t.Fatalf("source asked for %s %d, want both 7", dir, dep)
	}
	for _, depth := range []int{1, maxDepth} {
		if res, body := get(t, fmt.Sprintf("%s/api/v1/journeys/dash?depth=%d", s.URL, depth)); res.StatusCode != 200 {
			t.Fatalf("depth %d: status %d, body %s", depth, res.StatusCode, body)
		}
		if _, dep := f.asked(); dep != depth {
			t.Fatalf("source asked for depth %d, want %d", dep, depth)
		}
	}
	for _, q := range []string{"depth=0", "depth=11", "depth=two", "direction=sideways"} {
		if res, body := get(t, s.URL+"/api/v1/journeys/dash?"+q); res.StatusCode != 400 || !strings.Contains(body, `"error"`) {
			t.Fatalf("%s: status %d, body %s", q, res.StatusCode, body)
		}
	}
}

func TestJourneyErrors(t *testing.T) {
	s := serve(t, &fake{err: fmt.Errorf("%w: x", journey.ErrNotFound)}, ui)
	if res, body := get(t, s.URL+"/api/v1/journeys/x"); res.StatusCode != 404 || body != "{\"error\":\"no such hop\"}\n" {
		t.Fatalf("status %d, body %q", res.StatusCode, body)
	}
	bad := oneHop()
	bad.Hops = append(bad.Hops, bad.Hops[0])
	s = serve(t, &fake{j: bad}, ui)
	if res, _ := get(t, s.URL+"/api/v1/journeys/dash"); res.StatusCode != 500 {
		t.Fatalf("an invalid journey was served with status %d", res.StatusCode)
	}
}

// Both routes open the boxes the address names, a stream at each journey it
// sends, and what names none is passed over.
func TestBoxesToOpen(t *testing.T) {
	f := liveFake(oneHop())
	f.same = func(journey.Journey) (bool, error) { return false, nil }
	s := serve(t, f, ui)
	want := []journey.Through{{Side: journey.Upstream, Team: "team-b"}, {Side: journey.Downstream, Team: "a&b:c"}}
	const query = "?through=upstream:team-b&through=both:x&through=&through=team-b&through=downstream:a%26b:c"
	if res, body := get(t, s.URL+"/api/v1/journeys/dash"+query); res.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	if got := f.opened(); !slices.Equal(got, want) {
		t.Errorf("a journey opened %+v, want %+v", got, want)
	}
	in := lines(openLive(t, s.URL+"/api/v1/journeys/dash/live"+query).Body)
	block(t, in, "the retry hint")
	for _, c := range []struct {
		what string
		send func()
	}{{"on connect", func() {}}, {"a refresh", f.refresh}, {"an event", f.event}} {
		c.send()
		journeyEvent(t, in, c.what)
		if got := f.opened(); !slices.Equal(got, want) {
			t.Errorf("%s opened %+v, want %+v", c.what, got, want)
		}
	}
}

// A request opens the first 100 boxes it names, each counted once, and
// passes over the rest.
func TestAtMostAHundredBoxesOpen(t *testing.T) {
	f := &fake{j: oneHop()}
	s := serve(t, f, ui)
	var q strings.Builder
	var want []journey.Through
	for i := range 101 {
		team := fmt.Sprintf("team-%d", i)
		fmt.Fprintf(&q, "&through=upstream:%s&through=upstream:%s&through=nothing%d", team, team, i)
		want = append(want, journey.Through{Side: journey.Upstream, Team: team})
	}
	if res, body := get(t, s.URL+"/api/v1/journeys/dash?"+q.String()[1:]); res.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	if got := f.opened(); !slices.Equal(got, want[:100]) {
		t.Errorf("opened %d boxes, %+v", len(got), got)
	}
}

func TestSummariesAndHistory(t *testing.T) {
	s := serve(t, &fake{}, ui)
	if res, body := get(t, s.URL+"/api/v1/journeys"); res.StatusCode != 200 || !strings.Contains(body, `"Daily revenue"`) {
		t.Fatalf("summaries: %d %s", res.StatusCode, body)
	}
	if res, body := get(t, s.URL+"/api/v1/hops/job/history"); res.StatusCode != 200 || !strings.Contains(body, `"r1"`) {
		t.Fatalf("history: %d %s", res.StatusCode, body)
	}
	if res, _ := get(t, s.URL+"/api/v1/hops/nope/history"); res.StatusCode != 404 {
		t.Fatalf("unknown history: %d", res.StatusCode)
	}
	if res, body := get(t, s.URL+"/api/v1/nothing"); res.StatusCode != 404 || !strings.Contains(body, `"error"`) {
		t.Fatalf("unknown API path: %d %s", res.StatusCode, body)
	}
}

func TestInvalidSummariesAndHistoryRefused(t *testing.T) {
	bad := journey.Summaries{Journeys: []journey.Summary{{ID: "dash", Name: "Daily revenue"}}}
	s := serve(t, &fake{sums: &bad}, ui)
	if res, body := get(t, s.URL+"/api/v1/journeys"); res.StatusCode != 500 || body != "{\"error\":\"the journeys could not be listed\"}\n" {
		t.Fatalf("invalid summaries: %d %q", res.StatusCode, body)
	}
	badHist := journey.History{Hop: journey.Hop{ID: "job"}, Runs: []journey.HistoryRun{{ID: "r1"}}}
	s = serve(t, &fake{hist: &badHist}, ui)
	if res, body := get(t, s.URL+"/api/v1/hops/job/history"); res.StatusCode != 500 || body != "{\"error\":\"the history could not be built\"}\n" {
		t.Fatalf("invalid history: %d %q", res.StatusCode, body)
	}
}

// openLive connects to a stream and checks only its status. A stream has no
// end to read to, so the body is closed when the test is done and read line
// by line, each line with a deadline.
func openLive(t *testing.T, url string) *http.Response {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

// lines reads a body line by line on its own goroutine, closing the channel
// at the end of the body.
func lines(body io.Reader) <-chan string {
	out := make(chan string, 64)
	go func() {
		defer close(out)
		r := bufio.NewReader(body)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			out <- strings.TrimSuffix(line, "\n")
		}
	}()
	return out
}

// block returns the lines up to the next blank one, the end of an event.
func block(t *testing.T, in <-chan string, what string) []string {
	t.Helper()
	var b []string
	for {
		select {
		case l, ok := <-in:
			if !ok {
				t.Fatalf("%s: the stream ended after %q", what, b)
			}
			if l == "" {
				return b
			}
			b = append(b, l)
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no event", what)
		}
	}
}

// journeyEvent reads the next event and decodes it as a journey.
func journeyEvent(t *testing.T, in <-chan string, what string) journey.Journey {
	t.Helper()
	b := block(t, in, what)
	if len(b) != 2 || b[0] != "event: journey" || !strings.HasPrefix(b[1], "data: ") {
		t.Fatalf("%s: got %q, want an event: journey line then a data line", what, b)
	}
	var j journey.Journey
	if err := json.Unmarshal([]byte(strings.TrimPrefix(b[1], "data: ")), &j); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return j
}

// ended fails unless the stream closes without another line.
func ended(t *testing.T, in <-chan string, what string) {
	t.Helper()
	select {
	case l, ok := <-in:
		if ok {
			t.Fatalf("%s: the stream sent %q instead of closing", what, l)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: the stream stayed open", what)
	}
}

func TestLiveSendsOnConnectAndPerRefresh(t *testing.T) {
	f := liveFake(oneHop())
	start := time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC)
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		j.ObservedAt = start.Add(time.Duration(n) * time.Minute)
		return j, nil
	}
	s := serve(t, f, ui)
	res := openLive(t, s.URL+"/api/v1/journeys/dash/live")
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	in := lines(res.Body)
	if b := block(t, in, "the retry hint"); len(b) != 1 || b[0] != "retry: 3000" {
		t.Fatalf("first block %q, want the retry hint", b)
	}
	first := journeyEvent(t, in, "on connect")
	if first.Root != "dash" || !first.ObservedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("on connect: root %q observed %v", first.Root, first.ObservedAt)
	}
	f.refresh()
	second := journeyEvent(t, in, "after a refresh")
	if !second.ObservedAt.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("a refresh sent the journey observed %v, want a rebuilt one at %v", second.ObservedAt, start.Add(2*time.Minute))
	}
	if n := f.called(); n != 2 {
		t.Fatalf("the source was asked %d times, want 2", n)
	}
	_ = res.Body.Close()
	released(t, f, "when the client left")
}

// A recorded event sends a journey only when it changes what the recorded
// events draw. The source here draws another journey at every call, as one
// reading live figures does, so only its own answer can hold a message back.
func TestLiveSendsOnlyTheEventsThatChangeTheJourney(t *testing.T) {
	f := liveFake(oneHop())
	start := time.Date(2026, 10, 16, 2, 40, 0, 0, time.UTC)
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		j.ObservedAt = start.Add(time.Duration(n) * time.Minute)
		return j, nil
	}
	type answer struct {
		same bool
		err  error
	}
	answers, compared := make(chan answer, 1), make(chan journey.Journey, 1)
	f.same = func(j journey.Journey) (bool, error) {
		compared <- j
		a := <-answers
		return a.same, a.err
	}
	in := lines(openLive(t, serve(t, f, ui).URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	event := func(a answer, against int, what string) {
		t.Helper()
		answers <- a
		f.event()
		select {
		case j := <-compared:
			if want := start.Add(time.Duration(against) * time.Minute); !j.ObservedAt.Equal(want) {
				t.Fatalf("%s: compared with the journey observed %v, want the last one sent, %v", what, j.ObservedAt, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: the source was not asked whether the journey changed", what)
		}
	}
	sent := func(n int, what string) {
		t.Helper()
		if j := journeyEvent(t, in, what); !j.ObservedAt.Equal(start.Add(time.Duration(n) * time.Minute)) {
			t.Fatalf("%s: sent the journey observed %v, want build %d", what, j.ObservedAt, n)
		}
	}
	event(answer{same: true}, 1, "an event that changes nothing")
	event(answer{same: true}, 1, "another that changes nothing")
	f.refresh()
	sent(2, "a refresh after events that changed nothing")
	event(answer{same: false}, 2, "an event that changes the journey")
	sent(3, "an event that changes the journey")
	event(answer{err: errors.New("store lost")}, 3, "an event that cannot be compared")
	sent(4, "an event that cannot be compared")
	if n := f.called(); n != 4 {
		t.Fatalf("the journey was built %d times, want 4", n)
	}
}

// A journey equal to the last one sent is not sent again, whatever the source
// takes it for.
func TestLiveSendsNoJourneyTwice(t *testing.T) {
	f := liveFake(oneHop())
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		j.ObservedAt = time.Unix(int64(n/3), 0).UTC()
		return j, nil
	}
	in := lines(openLive(t, serve(t, f, ui).URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	f.refresh() // equal
	f.refresh()
	if j := journeyEvent(t, in, "after two refreshes"); j.ObservedAt.Unix() != 1 {
		t.Errorf("sent the journey observed %v, want the one that differs", j.ObservedAt)
	}
}

// A stream asked for changes sends the journey once, then what differs. Any
// other is sent whole journeys.
func TestLiveSendsWhatChanged(t *testing.T) {
	script := func(n int, j journey.Journey) (journey.Journey, error) {
		j.ObservedAt = time.Unix(int64(n), 0).UTC()
		j.Hops = slices.Clone(j.Hops)
		if n >= 3 {
			j.Hops[0].State = journey.StateFailed
		}
		if n >= 4 {
			h := j.Hops[0]
			h.ID, h.Name = "other", "Other"
			j.Hops = append(j.Hops, h)
		}
		return j, nil
	}
	f := liveFake(oneHop())
	f.script = script
	in := lines(openLive(t, serve(t, f, ui).URL+"/api/v1/journeys/dash/live?changes=1").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	change := func(what string) journey.Change {
		t.Helper()
		b := block(t, in, what)
		if len(b) != 2 || b[0] != "event: change" {
			t.Fatalf("%s: got %q, want a change", what, b)
		}
		var c journey.Change
		if err := json.Unmarshal([]byte(strings.TrimPrefix(b[1], "data: ")), &c); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		return c
	}
	f.refresh()
	if c := change("a quiet refresh"); c.After != 0 || len(c.Hops) != 0 || c.ObservedAt.Unix() != 2 {
		t.Errorf("a quiet refresh: %+v", c)
	}
	f.refresh()
	if c := change("a failure"); c.After != 1 || len(c.Hops) != 1 || c.Hops[0].State != journey.StateFailed {
		t.Errorf("a failure: %+v", c)
	}
	f.refresh()
	if j := journeyEvent(t, in, "a hop joins"); len(j.Hops) != 2 {
		t.Errorf("a hop joins: %d hops", len(j.Hops))
	}

	old := liveFake(oneHop())
	old.script = script
	in = lines(openLive(t, serve(t, old, ui).URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	old.refresh()
	journeyEvent(t, in, "a refresh of a stream that did not ask")
}

// A stream with nothing to send still says it is there, so a client can
// tell a quiet server from a stuck one. Nothing is rebuilt for it.
func TestLiveSaysItIsStillThere(t *testing.T) {
	f := liveFake(oneHop())
	srv := httptest.NewServer(New(f, fstest.MapFS{}, slog.New(slog.DiscardHandler), Options{Alive: 50 * time.Millisecond}))
	t.Cleanup(srv.Close)
	res := openLive(t, srv.URL+"/api/v1/journeys/dash/live")
	in := lines(res.Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	for i := range 4 {
		b := block(t, in, fmt.Sprintf("alive event %d", i))
		if len(b) != 2 || b[0] != "event: alive" || !strings.HasPrefix(b[1], "data: ") {
			t.Fatalf("block %d: %q", i, b)
		}
		var a journey.Alive
		if err := json.Unmarshal([]byte(strings.TrimPrefix(b[1], "data: ")), &a); err != nil {
			t.Fatal(err)
		}
		if a.EverySeconds != 1 || time.Since(a.At) > 5*time.Second || time.Since(a.At) < 0 {
			t.Fatalf("alive %+v", a)
		}
	}
	if n := f.called(); n != 1 {
		t.Fatalf("the journey was built %d times with no refresh", n)
	}
}

// The interval an alive event states is the one the server keeps, in
// whole seconds rounded up, so a client's silence limit follows it.
func TestAliveStatesItsInterval(t *testing.T) {
	srv := httptest.NewServer(New(liveFake(oneHop()), fstest.MapFS{}, slog.New(slog.DiscardHandler), Options{Alive: 1500 * time.Millisecond}))
	t.Cleanup(srv.Close)
	in := lines(openLive(t, srv.URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	b := block(t, in, "the alive event")
	var a journey.Alive
	if len(b) != 2 || json.Unmarshal([]byte(strings.TrimPrefix(b[1], "data: ")), &a) != nil || a.EverySeconds != 2 {
		t.Fatalf("alive %q", b)
	}
}

// released fails unless the stream stops its subscription.
func released(t *testing.T, f *fake, what string) {
	t.Helper()
	select {
	case <-f.stopped:
	case <-time.After(2 * time.Second):
		t.Fatalf("the subscription was not stopped %s", what)
	}
}

func TestLiveRefusesAnInvalidJourney(t *testing.T) {
	bad := oneHop()
	bad.Hops = append(bad.Hops, bad.Hops[0])
	f := liveFake(bad)
	s := serve(t, f, ui)
	res := openLive(t, s.URL+"/api/v1/journeys/dash/live")
	if res.StatusCode != 500 {
		t.Fatalf("an invalid journey was streamed with status %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
	if b, _ := io.ReadAll(res.Body); string(b) != "{\"error\":\"the journey could not be built\"}\n" {
		t.Fatalf("body %q", b)
	}
	released(t, f, "after a refused connect")
}

func TestLiveEndsWithAFailedEvent(t *testing.T) {
	invalid := func(j journey.Journey) (journey.Journey, error) {
		j.Hops = append(j.Hops, j.Hops[0])
		return j, nil
	}
	for _, tc := range []struct {
		name, want string
		then       func(journey.Journey) (journey.Journey, error)
	}{
		{"invalid journey", `data: {"error":"the journey could not be built","status":500}`, invalid},
		{"hop gone", `data: {"error":"no such hop","status":404}`, func(journey.Journey) (journey.Journey, error) {
			return journey.Journey{}, fmt.Errorf("%w: dash", journey.ErrNotFound)
		}},
		{"source failure", `data: {"error":"the journey could not be built","status":500}`, func(journey.Journey) (journey.Journey, error) {
			return journey.Journey{}, errors.New("store unreachable")
		}},
		{"store unreachable", `data: {"error":"the store cannot be reached","status":503}`, func(journey.Journey) (journey.Journey, error) {
			return journey.Journey{}, unavailable()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := liveFake(oneHop())
			f.script = func(n int, j journey.Journey) (journey.Journey, error) {
				if n == 1 {
					return j, nil
				}
				return tc.then(j)
			}
			s := serve(t, f, ui)
			res := openLive(t, s.URL+"/api/v1/journeys/dash/live")
			if res.StatusCode != 200 {
				t.Fatalf("status %d", res.StatusCode)
			}
			in := lines(res.Body)
			block(t, in, "the retry hint")
			journeyEvent(t, in, "on connect")
			f.refresh()
			if b := block(t, in, "after a refresh"); len(b) != 2 || b[0] != "event: failed" || b[1] != tc.want {
				t.Fatalf("after a refresh: got %q, want a failed event with %s", b, tc.want)
			}
			ended(t, in, "after the failed event")
			released(t, f, "after the failed event")
		})
	}
}

func TestApp(t *testing.T) {
	s := serve(t, &fake{}, ui)
	for _, p := range []string{"/", "/journey/daily-revenue-dashboard", "/hop/daily-revenue/history"} {
		if res, body := get(t, s.URL+p); res.StatusCode != 200 || !strings.Contains(body, "<title>saravus</title>") {
			t.Fatalf("%s: %d %q", p, res.StatusCode, body)
		}
	}
	res, body := get(t, s.URL+"/assets/app.js")
	if res.StatusCode != 200 || body != "console.log(1)" {
		t.Fatalf("asset: %d %q", res.StatusCode, body)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("asset cache control %q", cc)
	}
	res, _ = get(t, s.URL+"/")
	wantSecure(t, "/", res)
}

// The link to the source is followed by nobody here: it leaves the machine.
func TestSourceLeadsToTheSourceCode(t *testing.T) {
	stay := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for given, want := range map[string]string{"": version.Source(), "https://git.internal/saravus": "https://git.internal/saravus"} {
		s := httptest.NewServer(New(&fake{}, ui, slog.New(slog.DiscardHandler), Options{Source: given}))
		res, err := stay.Get(s.URL + "/source")
		s.Close()
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if to := res.Header.Get("Location"); res.StatusCode != http.StatusFound || to != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("with %q: %d to %q, want %q", given, res.StatusCode, to, want)
		}
		wantSecure(t, "/source", res)
	}
}

func wantSecure(t *testing.T, path string, res *http.Response) {
	t.Helper()
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
	} {
		if got := res.Header.Get(name); got != want {
			t.Fatalf("%s: %s %q, want %q", path, name, got, want)
		}
	}
}

func TestAPIAnswersAreSecured(t *testing.T) {
	s := serve(t, &fake{}, ui)
	for path, status := range map[string]int{"/api/v1/journeys": 200, "/api/v1/nothing": 404} {
		res, _ := get(t, s.URL+path)
		if res.StatusCode != status {
			t.Fatalf("%s: status %d, want %d", path, res.StatusCode, status)
		}
		wantSecure(t, path, res)
	}
}

// A proxy that keeps to HTTP does not compress an answer marked this way
// (ADR-0037).
func TestAPIAnswersAreNotToBeTransformed(t *testing.T) {
	s := serve(t, liveFake(oneHop()), ui)
	want := func(path string, res *http.Response, status int) {
		t.Helper()
		if cc := res.Header.Get("Cache-Control"); res.StatusCode != status || cc != "no-store, no-transform" {
			t.Errorf("%s: status %d, Cache-Control %q", path, res.StatusCode, cc)
		}
	}
	for path, status := range map[string]int{
		"/api/v1/journeys":         200,
		"/api/v1/journeys/dash":    200,
		"/api/v1/hops/job/history": 200,
		"/api/v1/nothing":          404,
	} {
		res, _ := get(t, s.URL+path)
		want(path, res, status)
	}
	live := "/api/v1/journeys/dash/live"
	want(live, openLive(t, s.URL+live), 200)
}

func TestAppNotBuilt(t *testing.T) {
	s := serve(t, &fake{}, fstest.MapFS{})
	if res, body := get(t, s.URL+"/"); res.StatusCode != 503 || !strings.Contains(body, "make web") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
}

func unavailable() error { return fmt.Errorf("%w: connection refused", journey.ErrUnavailable) }

func TestAStoreThatCannotBeReachedAnswers503(t *testing.T) {
	f := liveFake(oneHop())
	f.err = unavailable()
	srv := serve(t, f, nil)
	for _, path := range []string{"/api/v1/journeys/dash", "/api/v1/journeys", "/api/v1/hops/job/history", "/api/v1/journeys/dash/live"} {
		res, body := get(t, srv.URL+path)
		if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") != "5" ||
			strings.TrimSpace(body) != `{"error":"the store cannot be reached"}` {
			t.Errorf("%s: %d %q %s", path, res.StatusCode, res.Header.Get("Retry-After"), body)
		}
	}
}

func TestReadyz(t *testing.T) {
	for _, tc := range []struct {
		ready func(context.Context) error
		code  int
	}{
		{nil, http.StatusOK},
		{func(context.Context) error { return nil }, http.StatusOK},
		{func(context.Context) error { return unavailable() }, http.StatusServiceUnavailable},
	} {
		srv := httptest.NewServer(New(liveFake(oneHop()), fstest.MapFS{}, slog.New(slog.DiscardHandler), Options{Ready: tc.ready}))
		res, _ := get(t, srv.URL+"/readyz")
		srv.Close()
		if res.StatusCode != tc.code {
			t.Errorf("readyz: %d, want %d", res.StatusCode, tc.code)
		}
	}
}

// Every answer is asked for as the viewer of its request, and a stream
// finds out again who is watching at every refresh. Without a Viewer the
// source is asked as someone who sees nothing.
func TestTheSourceIsAskedAsTheViewer(t *testing.T) {
	f := liveFake(oneHop())
	var n atomic.Int32
	srv := httptest.NewServer(New(f, fstest.MapFS{}, slog.New(slog.DiscardHandler), Options{Viewer: func(context.Context) view.Viewer {
		return view.Viewer{Teams: []string{fmt.Sprint("team-", n.Add(1))}}
	}}))
	t.Cleanup(srv.Close)
	want := func(team string) {
		t.Helper()
		if v := f.viewer(); v.Admin || !slices.Equal(v.Teams, []string{team}) {
			t.Fatalf("asked as %+v, want %s", v, team)
		}
	}
	for i, path := range []string{"/api/v1/journeys", "/api/v1/journeys/dash", "/api/v1/hops/job/history"} {
		if res, body := get(t, srv.URL+path); res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
		want(fmt.Sprint("team-", i+1))
	}
	in := lines(openLive(t, srv.URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	want("team-4")
	f.refresh()
	journeyEvent(t, in, "on a refresh")
	want("team-5")

	if _, body := get(t, serve(t, f, ui).URL+"/api/v1/journeys/dash"); body == "" {
		t.Fatal("no answer")
	}
	if v := f.viewer(); v.Admin || len(v.Teams) != 0 {
		t.Fatalf("asked as %+v without a Viewer", v)
	}
}

// The time a page compares its data with is that of the clock journeys are
// observed by.
func TestTheServersTimeIsToldByItsClock(t *testing.T) {
	now := time.Date(2026, 11, 5, 2, 40, 0, 0, time.UTC)
	srv := httptest.NewServer(New(liveFake(oneHop()), fstest.MapFS{}, slog.New(slog.DiscardHandler),
		Options{Alive: 20 * time.Millisecond, Now: func() time.Time { return now }}))
	t.Cleanup(srv.Close)
	res, _ := get(t, srv.URL+"/api/v1/journeys")
	if got := res.Header.Get("Date"); res.StatusCode != http.StatusOK || got != "Thu, 05 Nov 2026 02:40:00 GMT" {
		t.Errorf("the list: %d, at %q", res.StatusCode, got)
	}
	in := lines(openLive(t, srv.URL+"/api/v1/journeys/dash/live").Body)
	block(t, in, "the retry hint")
	journeyEvent(t, in, "on connect")
	if b := block(t, in, "an alive event"); len(b) != 2 || !strings.Contains(b[1], `"at":"2026-11-05T02:40:00Z"`) {
		t.Errorf("an alive event says %q", b)
	}
}

// A client that does not ask for the marks of a read without an answer is
// sent none, by either route, and the source's own journey keeps them.
func TestMarksAreSentToThoseWhoAsk(t *testing.T) {
	j := oneHop()
	j.Hops[0].Detail = &journey.Detail{Status: "Unknown", NoAnswer: []journey.NoAnswer{{From: "catalog", Refused: true}},
		Numbers: []journey.Number{{Label: "restarts", Value: "unavailable", Refused: true, Failed: true}}}
	const every = "[{catalog true}] {restarts unavailable false true true}"
	marked := func(j journey.Journey) string {
		d := j.Hops[0].Detail
		return fmt.Sprint(d.NoAnswer, d.Numbers[0])
	}
	for q, want := range map[string]string{"": "[] {restarts unavailable false false false}", "marks=1": every} {
		f := liveFake(j)
		s := serve(t, f, ui)
		_, body := get(t, s.URL+"/api/v1/journeys/dash?"+q)
		var plain journey.Journey
		if err := json.Unmarshal([]byte(body), &plain); err != nil {
			t.Fatal(err)
		}
		in := lines(openLive(t, s.URL+"/api/v1/journeys/dash/live?"+q).Body)
		block(t, in, "the retry hint")
		if got, live := marked(plain), marked(journeyEvent(t, in, "on connect")); got != want || live != want {
			t.Errorf("%q: %s, and %s by the stream; want %s", q, got, live, want)
		}
		if got := marked(j); got != every {
			t.Errorf("%q: the source's journey is now %s", q, got)
		}
	}
}
