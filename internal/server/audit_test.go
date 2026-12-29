// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

const justOver = sameView + time.Second

// rooted answers any root with a journey of that one hop.
func rooted(_ int, j journey.Journey) (journey.Journey, error) {
	hop := j.Hops[0]
	hop.ID = j.Root
	j.Hops = []journey.Hop{hop}
	return j, nil
}

// ask gets path and checks the answer's status.
func (g *guarded) ask(t *testing.T, path string, status int) {
	t.Helper()
	if res, body := g.get(t, path); res.StatusCode != status {
		t.Fatalf("%s: %d %s, want %d", path, res.StatusCode, body, status)
	}
}

// follow opens a stream and reads its first journey.
func (g *guarded) follow(t *testing.T, path string) (<-chan string, io.Closer) {
	t.Helper()
	res, err := g.browser.Get(g.url + path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	in := lines(res.Body)
	block(t, in, "the retry interval")
	journeyEvent(t, in, "the first journey")
	return in, res.Body
}

// logs compares every view in the log, as "hop page result", with want.
func (g *guarded) logs(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, v := range g.log.views(t) {
		got = append(got, fmt.Sprintf("%s %s %s", v["hop"], v["page"], v["result"]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the log has the views %q, want %q", got, want)
	}
}

func TestAViewIsOneLine(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, 20*time.Millisecond)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	in, _ := g.follow(t, "/api/v1/journeys/dash/live")
	go func() { f.refresh(); f.refresh() }()
	seen := map[string]int{}
	for n := 0; seen["event: journey"] < 2 || seen["event: alive"] < 1; n++ {
		if n == 200 {
			t.Fatalf("the stream sent %v", seen)
		}
		seen[block(t, in, "the stream")[0]]++
	}
	g.logs(t, "dash journey shown")
	line := g.log.views(t)[0]
	subject, _ := line["subject"].(string)
	if line["username"] != "alice" || subject == "" || line["time"] == nil || line["level"] != "INFO" || len(line) != 8 {
		t.Errorf("the line is %v", line)
	}
}

func TestAReloadWithinFiveMinutesIsTheSameView(t *testing.T) {
	g := serveLogin(t, liveFake(oneHop()), time.Hour)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.advance(4 * time.Minute)
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.advance(4 * time.Minute)
	g.ask(t, "/api/v1/journeys/dash?depth=5", http.StatusOK)
	g.logs(t, "dash journey shown")
	g.advance(justOver)
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.logs(t, "dash journey shown", "dash journey shown")
}

func TestAnOpenStreamKeepsItsView(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	// Once the source is told that a stream stopped, its view has ended.
	leave := func(stream io.Closer) {
		t.Helper()
		_ = stream.Close()
		released(t, f, "the stream")
		f.stopped = make(chan struct{})
	}
	_, stream := g.follow(t, "/api/v1/journeys/dash/live")
	g.advance(time.Hour)
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.advance(time.Hour)
	leave(stream)
	g.advance(4 * time.Minute)
	_, stream = g.follow(t, "/api/v1/journeys/dash/live")
	leave(stream)
	g.logs(t, "dash journey shown")
	g.advance(justOver)
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.logs(t, "dash journey shown", "dash journey shown")
}

func TestEachHopPageAndSessionIsItsOwnView(t *testing.T) {
	f := liveFake(oneHop())
	f.script = rooted
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/job", http.StatusOK)
	g.ask(t, "/api/v1/hops/job/history", http.StatusOK)
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.browser = newBrowser(t)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/job", http.StatusOK)
	g.logs(t, "job journey shown", "job history shown", "dash journey shown", "job journey shown")
}

func TestAHopNotFoundIsLogged(t *testing.T) {
	f := liveFake(oneHop())
	f.script = func(int, journey.Journey) (journey.Journey, error) { return journey.Journey{}, journey.ErrNotFound }
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	g.ask(t, "/api/v1/hops/nowhere/history", http.StatusNotFound)
	g.ask(t, "/api/v1/journeys/x", http.StatusNotFound)
	g.ask(t, "/api/v1/journeys/x/live", http.StatusNotFound)
	g.logs(t, "nowhere history not found", "x journey not found")
}

func TestAStreamOfAHopNotFoundIsLogged(t *testing.T) {
	f := liveFake(oneHop())
	f.err = journey.ErrNotFound
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/x/live", http.StatusNotFound)
	g.logs(t, "x journey not found")
}

func TestAChangeOfResultIsANewView(t *testing.T) {
	f := liveFake(oneHop())
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		if n == 1 || n == 4 {
			return journey.Journey{}, journey.ErrNotFound
		}
		return j, nil
	}
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	for _, status := range []int{http.StatusNotFound, http.StatusOK, http.StatusOK, http.StatusNotFound, http.StatusOK} {
		g.ask(t, "/api/v1/journeys/dash", status)
	}
	g.logs(t, "dash journey not found", "dash journey shown", "dash journey not found", "dash journey shown")
}

func TestAHopShownAgainInAnOpenStreamIsLogged(t *testing.T) {
	f := liveFake(oneHop())
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		if n == 2 {
			return journey.Journey{}, journey.ErrNotFound
		}
		j.ObservedAt = time.Unix(int64(n), 0).UTC()
		return j, nil
	}
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	in, _ := g.follow(t, "/api/v1/journeys/dash/live")
	g.ask(t, "/api/v1/journeys/dash", http.StatusNotFound)
	for range 2 {
		f.refresh()
		journeyEvent(t, in, "the refreshed journey")
	}
	g.logs(t, "dash journey shown", "dash journey not found", "dash journey shown")
}

// An answer under way when its person logs out still reaches them.
func TestAViewThatOutlivesItsSessionIsLogged(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, time.Hour)
	f.script = func(_ int, j journey.Journey) (journey.Journey, error) {
		r, _ := http.NewRequest(http.MethodPost, g.url+"/auth/logout", nil)
		r.Header.Set("Origin", g.url)
		res, err := g.browser.Do(r)
		if err != nil {
			return j, err
		}
		_ = res.Body.Close()
		return j, nil
	}
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/dash", http.StatusOK)
	g.ask(t, "/api/v1/journeys/dash", http.StatusUnauthorized)
	g.logs(t, "dash journey shown")
}

func TestAHopLostInAnOpenStreamIsLogged(t *testing.T) {
	f := liveFake(oneHop())
	f.script = func(n int, j journey.Journey) (journey.Journey, error) {
		if n > 1 {
			return journey.Journey{}, journey.ErrNotFound
		}
		return j, nil
	}
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	in, _ := g.follow(t, "/api/v1/journeys/dash/live")
	f.refresh()
	if b := block(t, in, "the end"); b[0] != "event: failed" {
		t.Fatalf("got %q, want a failed event", b)
	}
	g.logs(t, "dash journey shown", "dash journey not found")
}

func TestWhatShowsNothingIsNoView(t *testing.T) {
	invalid := oneHop()
	invalid.Hops = append(invalid.Hops, invalid.Hops[0])
	for name, tc := range map[string]struct {
		f      *fake
		status int
	}{
		"the store cannot be reached": {&fake{err: unavailable()}, http.StatusServiceUnavailable},
		"the source fails":            {&fake{err: errors.New("broken")}, http.StatusInternalServerError},
		"the answer is invalid":       {&fake{j: invalid, hist: &journey.History{}}, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			tc.f.stopped = make(chan struct{})
			g := serveLogin(t, tc.f, time.Hour)
			g.ask(t, "/api/v1/journeys/dash", http.StatusUnauthorized)
			g.get(t, "/")
			g.ask(t, "/api/v1/journeys/dash", tc.status)
			g.ask(t, "/api/v1/journeys/dash/live", tc.status)
			g.ask(t, "/api/v1/hops/job/history", tc.status)
			g.logs(t)
		})
	}
	g := serveLogin(t, liveFake(oneHop()), time.Hour)
	g.get(t, "/")
	g.ask(t, "/api/v1/journeys/dash?depth=99", http.StatusBadRequest)
	g.ask(t, "/api/v1/journeys/dash/live?depth=99", http.StatusBadRequest)
	g.ask(t, "/api/v1/journeys", http.StatusOK)
	g.logs(t)
}

func TestRequestsTogetherAreOneView(t *testing.T) {
	g := serveLogin(t, liveFake(oneHop()), time.Hour)
	g.get(t, "/")
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			res, err := g.browser.Get(g.url + "/api/v1/journeys/dash")
			if err != nil {
				t.Error(err)
				return
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("status %d", res.StatusCode)
			}
		})
	}
	all.Wait()
	g.logs(t, "dash journey shown")
}

func TestALongHopIsCut(t *testing.T) {
	g := serveLogin(t, liveFake(oneHop()), time.Hour)
	g.get(t, "/")
	for range 2 {
		g.ask(t, "/api/v1/hops/"+strings.Repeat("a", 4000)+"/history", http.StatusNotFound)
	}
	g.logs(t, strings.Repeat("a", 128)+" history not found")
}

func TestWithoutALoginNoLineIsWritten(t *testing.T) {
	log := &logged{}
	f := liveFake(oneHop())
	f.script = func(_ int, j journey.Journey) (journey.Journey, error) {
		if j.Root == "down" {
			return journey.Journey{}, unavailable()
		}
		return j, nil
	}
	s := httptest.NewServer(New(f, ui, slog.New(slog.NewJSONHandler(log, nil)), Options{}))
	t.Cleanup(s.Close)
	for path, status := range map[string]int{
		"/api/v1/journeys/dash": http.StatusOK, "/api/v1/hops/job/history": http.StatusOK,
		"/api/v1/hops/nowhere/history": http.StatusNotFound, "/api/v1/journeys/down": http.StatusServiceUnavailable,
	} {
		if res, body := get(t, s.URL+path); res.StatusCode != status {
			t.Errorf("%s: %d %s, want %d", path, res.StatusCode, body, status)
		}
	}
	if v := log.views(t); len(v) != 0 {
		t.Errorf("views %v", v)
	}
	if !strings.Contains(log.String(), "the store cannot be reached") {
		t.Errorf("the server does not write to this log: %q", log)
	}
}

// Views that are over are forgotten, and those still open are not.
func TestViewsThatAreOverAreForgotten(t *testing.T) {
	now := time.Now()
	a := newAudit(func() time.Time { return now })
	for i := range 100 {
		_, leave := a.enter(viewKey{session: 1, hop: fmt.Sprint(i)}, "shown")
		leave()
	}
	open := viewKey{session: 1, hop: "open"}
	a.enter(open, "shown")
	now = now.Add(justOver)
	a.enter(viewKey{session: 2}, "shown")
	if len(a.views) != 2 || a.views[open] == nil {
		t.Errorf("%d views are kept, want the open one and the new one", len(a.views))
	}
}

// Past the most views kept, each request is a line and nothing is kept.
func TestTheViewsKeptAreLimited(t *testing.T) {
	a := newAudit(time.Now)
	for i := range mostViews {
		a.enter(viewKey{hop: fmt.Sprint(i)}, "shown")
	}
	for range 2 {
		if starts, leave := a.enter(viewKey{hop: "more"}, "shown"); !starts {
			t.Error("a request past the limit is not logged")
		} else {
			leave()
		}
	}
	if starts, _ := a.enter(viewKey{hop: "0"}, "shown"); starts || len(a.views) != mostViews {
		t.Errorf("%d views are kept, want %d; the first starts again: %t", len(a.views), mostViews, starts)
	}
}
