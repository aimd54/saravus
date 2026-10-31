// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

type fake struct {
	j       journey.Journey
	err     error
	gotDir  journey.Direction
	gotDep  int
	ticks   chan struct{}
	stopped chan struct{}
}

func (f *fake) Journey(root string, dir journey.Direction, depth int) (journey.Journey, error) {
	f.gotDir, f.gotDep = dir, depth
	if f.err != nil {
		return journey.Journey{}, f.err
	}
	j := f.j
	j.Root = root
	return j, nil
}

func (f *fake) Summaries() journey.Summaries {
	return journey.Summaries{Journeys: []journey.Summary{{ID: "dash", Name: "Daily revenue", State: journey.StateFailed}}}
}

func (f *fake) History(id string) (journey.History, error) {
	if id != "job" {
		return journey.History{}, journey.ErrNotFound
	}
	return journey.History{Hop: journey.Hop{ID: "job"}, Runs: []journey.HistoryRun{{ID: "r1"}}}, nil
}

func (f *fake) Subscribe() (<-chan struct{}, func()) {
	return f.ticks, func() { close(f.stopped) }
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
	s := httptest.NewServer(New(f, files, slog.New(slog.NewTextHandler(io.Discard, nil))))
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
	if f.gotDir != journey.Upstream || f.gotDep != 3 {
		t.Fatalf("source asked for %s %d, want upstream 3", f.gotDir, f.gotDep)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q", ct)
	}
}

func TestJourneyParameters(t *testing.T) {
	f := &fake{j: oneHop()}
	s := serve(t, f, ui)
	if res, _ := get(t, s.URL+"/api/v1/journeys/dash?direction=both&depth=7"); res.StatusCode != 200 || f.gotDir != journey.Both || f.gotDep != 7 {
		t.Fatalf("status %d, asked %s %d", res.StatusCode, f.gotDir, f.gotDep)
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

func TestLiveSendsOnConnectAndPerRefresh(t *testing.T) {
	f := &fake{j: oneHop(), ticks: make(chan struct{}, 1), stopped: make(chan struct{})}
	s := serve(t, f, ui)
	res, err := http.Get(s.URL + "/api/v1/journeys/dash/live")
	if err != nil {
		t.Fatal(err)
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	r := bufio.NewReader(res.Body)
	events := make(chan string)
	go func() {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				close(events)
				return
			}
			if strings.HasPrefix(line, "data: ") {
				events <- line
			}
		}
	}()
	wait := func(what string) {
		select {
		case e, ok := <-events:
			if !ok || !strings.Contains(e, `"root":"dash"`) {
				t.Fatalf("%s: got %q", what, e)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no event", what)
		}
	}
	wait("on connect")
	f.ticks <- struct{}{}
	wait("after a refresh")
	_ = res.Body.Close()
	select {
	case <-f.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the subscription was not stopped when the client left")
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
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
	} {
		if got := res.Header.Get(name); got != want {
			t.Fatalf("%s %q, want %q", name, got, want)
		}
	}
}

func TestAppNotBuilt(t *testing.T) {
	s := serve(t, &fake{}, fstest.MapFS{})
	if res, body := get(t, s.URL+"/"); res.StatusCode != 503 || !strings.Contains(body, "make web") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
}
