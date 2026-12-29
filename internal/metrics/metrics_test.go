// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package metrics_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.yaml.in/yaml/v3"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/metrics"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/relay"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// scrape reads every series but those of the process, which the library
// names.
func scrape(t *testing.T, m *metrics.Metrics) map[string]float64 {
	t.Helper()
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/metrics: %d %s", w.Code, w.Body)
	}
	all := map[string]float64{}
	for line := range strings.Lines(w.Body.String()) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "process_") {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		v, err := strconv.ParseFloat(line[i+1:], 64)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		all[line[:i]] = v
	}
	return all
}

// want checks some series, and that the process has them.
func want(t *testing.T, when string, got map[string]float64, series map[string]float64) {
	t.Helper()
	for name, v := range series {
		if g, ok := got[name]; !ok || g != v {
			t.Errorf("%s, %s is %v (there: %v), want %v", when, name, g, ok, v)
		}
	}
}

// fakePG is the memory store with what intake and web use of Postgres.
type fakePG struct {
	*memory.Store
	err  error
	away atomic.Bool
	// oldest is when the oldest event was received; unread says why nothing
	// tells.
	oldest time.Time
	unread error
	// some is what a pass that fails has removed.
	some store.Pruned
}

func (f *fakePG) OldestEvent(context.Context) (time.Time, error) { return f.oldest, f.unread }
func (f *fakePG) Rotate(context.Context) error                   { return f.err }
func (f *fakePG) Pool() postgres.Pool {
	return postgres.Pool{InUse: 3, Idle: 1, Max: 8, Waited: 1500 * time.Millisecond}
}
func (f *fakePG) Ping(context.Context) error {
	if f.away.Load() {
		return store.ErrUnavailable
	}
	return nil
}
func (f *fakePG) Prune(ctx context.Context, now time.Time, keep store.Retention) (store.Pruned, error) {
	if f.err != nil {
		return f.some, f.err
	}
	return f.Store.Prune(ctx, now, keep)
}

// fakeSource draws one hop, or fails with err.
type fakeSource struct {
	server.Source
	err error
	// broken gives answers that are not fit to serve.
	broken bool
	// quiet is set while an open journey has nothing to send.
	quiet bool
}

var hop = journey.Hop{ID: "x", Role: journey.RoleDashboard, Kind: journey.KindDashboard, KindLabel: "DASHBOARD",
	Name: "Daily revenue", Team: "team-sales", State: journey.StateOK}

func (f *fakeSource) journey() journey.Journey {
	j := journey.Journey{Root: "x", Direction: journey.Both, Depth: 1, Hops: []journey.Hop{hop}, Edges: []journey.Edge{}}
	if f.broken {
		j.Edges = nil
	}
	return j
}

func (f *fakeSource) Journey(context.Context, view.Viewer, string, journey.Direction, int, ...journey.Through) (journey.Journey, error) {
	return f.journey(), f.err
}
func (f *fakeSource) Follow(string, journey.Direction, int, ...journey.Through) (<-chan struct{}, server.Next, func()) {
	return nil, func(context.Context, view.Viewer) (journey.Journey, bool, error) {
		return f.journey(), f.err == nil && !f.quiet, f.err
	}, func() {}
}
func (f *fakeSource) Summaries(context.Context, view.Viewer) (journey.Summaries, error) {
	if f.broken {
		return journey.Summaries{}, f.err
	}
	return journey.Summaries{Journeys: []journey.Summary{}}, f.err
}
func (f *fakeSource) History(context.Context, view.Viewer, string) (journey.History, error) {
	if f.broken {
		return journey.History{Hop: hop}, f.err
	}
	return journey.History{Hop: hop, Runs: []journey.HistoryRun{}}, f.err
}
func newRelay(t *testing.T) *relay.Relay {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := relay.New(config.Relay{Target: "http://127.0.0.1:1", TokenFile: token, JobNamespace: "trino",
		DatasetNamespace: "trino://trino.internal:8080", MaxEventBytes: 1 << 20, Queue: 7}, owner.Rules{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// everyRole gives the measures of each role, over stores that end with the
// test.
func everyRole(t *testing.T) map[string]*metrics.Metrics {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	in, web, rel := metrics.New("intake"), metrics.New("web"), metrics.New("relay")
	in.Recording(ctx, &fakePG{Store: memory.New()})
	in.Intake()
	web.Watch(ctx, &fakePG{Store: memory.New()})
	web.Graph(func() storesrc.Kept { return storesrc.Kept{} })
	web.Source(&fakeSource{})
	web.Streams()
	rel.Relay(newRelay(t))
	return map[string]*metrics.Metrics{"intake": in, "web": web, "relay": rel}
}

var bucket = regexp.MustCompile(`,?\ble="[^"]*"`)

// Every series a role can have is there from the start, so an increase is
// seen, and nothing else ever is: each label's values are listed here.
func TestTheSeriesOfEachRole(t *testing.T) {
	const events = "saravus_intake_events_total"
	expected := map[string][]string{
		"intake": {
			`saravus_build_info{commit="none",role="intake",version="dev"}`,
			`saravus_started`,
			events + `{outcome="duplicate",reason=""}`,
			events + `{outcome="failed",reason="issuer_unreachable"}`,
			events + `{outcome="failed",reason="not_started"}`,
			events + `{outcome="failed",reason="not_stored"}`,
			events + `{outcome="failed",reason="other"}`,
			events + `{outcome="failed",reason="queue_full"}`,
			events + `{outcome="failed",reason="store_busy"}`,
			events + `{outcome="failed",reason="store_disk_full"}`,
			events + `{outcome="failed",reason="store_unreachable"}`,
			events + `{outcome="refused",reason="bad_team"}`,
			events + `{outcome="refused",reason="bad_token"}`,
			events + `{outcome="refused",reason="job_claimed"}`,
			events + `{outcome="refused",reason="job_namespace"}`,
			events + `{outcome="refused",reason="job_namespace_kept"}`,
			events + `{outcome="refused",reason="no_team"}`,
			events + `{outcome="refused",reason="no_token"}`,
			events + `{outcome="refused",reason="not_json"}`,
			events + `{outcome="refused",reason="not_member"}`,
			events + `{outcome="refused",reason="other"}`,
			events + `{outcome="refused",reason="rate"}`,
			events + `{outcome="refused",reason="schema"}`,
			events + `{outcome="refused",reason="size"}`,
			events + `{outcome="refused",reason="slow_body"}`,
			events + `{outcome="refused",reason="team_not_allowed"}`,
			events + `{outcome="refused",reason="unread_body"}`,
			events + `{outcome="refused",reason="unstorable"}`,
			events + `{outcome="stored",reason=""}`,
			`saravus_store_oldest_event_timestamp_seconds`,
			`saravus_store_pool_connections{state="idle"}`,
			`saravus_store_pool_connections{state="in_use"}`,
			`saravus_store_pool_max_connections`,
			`saravus_store_pool_wait_seconds_total`,
			`saravus_store_pruned_total{data="datasets"}`,
			`saravus_store_pruned_total{data="edges"}`,
			`saravus_store_pruned_total{data="events"}`,
			`saravus_store_pruned_total{data="jobs"}`,
			`saravus_store_pruned_total{data="runs"}`,
			`saravus_store_reachable`,
			`saravus_store_record_duration_seconds_bucket`,
			`saravus_store_record_duration_seconds_count`,
			`saravus_store_record_duration_seconds_sum`,
			`saravus_store_retention_seconds{data="datasets"}`,
			`saravus_store_retention_seconds{data="edges"}`,
			`saravus_store_retention_seconds{data="events"}`,
			`saravus_store_retention_seconds{data="jobs"}`,
			`saravus_store_retention_seconds{data="runs"}`,
			`saravus_store_task_last_success_timestamp_seconds{task="prune"}`,
			`saravus_store_task_last_success_timestamp_seconds{task="rotate"}`,
			`saravus_store_task_runs_total{result="failed",task="prune"}`,
			`saravus_store_task_runs_total{result="failed",task="rotate"}`,
			`saravus_store_task_runs_total{result="ok",task="prune"}`,
			`saravus_store_task_runs_total{result="ok",task="rotate"}`,
		},
		"web": {
			`saravus_build_info{commit="none",role="web",version="dev"}`,
			`saravus_started`,
			`saravus_store_pool_connections{state="idle"}`,
			`saravus_store_pool_connections{state="in_use"}`,
			`saravus_store_pool_max_connections`,
			`saravus_store_pool_wait_seconds_total`,
			`saravus_store_reachable`,
			`saravus_web_draw_duration_seconds_bucket{view="history"}`,
			`saravus_web_draw_duration_seconds_bucket{view="journey"}`,
			`saravus_web_draw_duration_seconds_bucket{view="list"}`,
			`saravus_web_draw_duration_seconds_count{view="history"}`,
			`saravus_web_draw_duration_seconds_count{view="journey"}`,
			`saravus_web_draw_duration_seconds_count{view="list"}`,
			`saravus_web_draw_duration_seconds_sum{view="history"}`,
			`saravus_web_draw_duration_seconds_sum{view="journey"}`,
			`saravus_web_draw_duration_seconds_sum{view="list"}`,
			`saravus_web_draw_failures_total{reason="not_loaded",view="history"}`,
			`saravus_web_draw_failures_total{reason="not_loaded",view="journey"}`,
			`saravus_web_draw_failures_total{reason="not_loaded",view="list"}`,
			`saravus_web_draw_failures_total{reason="other",view="history"}`,
			`saravus_web_draw_failures_total{reason="other",view="journey"}`,
			`saravus_web_draw_failures_total{reason="other",view="list"}`,
			`saravus_web_draw_failures_total{reason="store_unreachable",view="history"}`,
			`saravus_web_draw_failures_total{reason="store_unreachable",view="journey"}`,
			`saravus_web_draw_failures_total{reason="store_unreachable",view="list"}`,
			`saravus_web_graph_level_timestamp_seconds`,
			`saravus_web_graph_load_duration_seconds`,
			`saravus_web_graph_loads_total{result="behind"}`,
			`saravus_web_graph_loads_total{result="level"}`,
			`saravus_web_graph_unread_hops`,
			`saravus_web_streams`,
		},
		"relay": {
			`saravus_build_info{commit="none",role="relay",version="dev"}`,
			`saravus_started`,
			`saravus_relay_events_total{verdict="airflow"}`,
			`saravus_relay_events_total{verdict="canceled"}`,
			`saravus_relay_events_total{verdict="created"}`,
			`saravus_relay_events_total{verdict="crowded"}`,
			`saravus_relay_events_total{verdict="mistagged"}`,
			`saravus_relay_events_total{verdict="queued"}`,
			`saravus_relay_events_total{verdict="repeated"}`,
			`saravus_relay_events_total{verdict="throttled"}`,
			`saravus_relay_events_total{verdict="unnamed"}`,
			`saravus_relay_events_total{verdict="unproven"}`,
			`saravus_relay_events_total{verdict="unreadable"}`,
			`saravus_relay_events_total{verdict="unrecorded"}`,
			`saravus_relay_events_total{verdict="unstorable"}`,
			`saravus_relay_queries_total{outcome="dropped"}`,
			`saravus_relay_queries_total{outcome="refused"}`,
			`saravus_relay_queries_total{outcome="sent"}`,
			`saravus_relay_queue_max_queries`,
			`saravus_relay_queue_queries`,
		},
	}
	for role, m := range everyRole(t) {
		var got []string
		for name := range scrape(t, m) {
			got = append(got, strings.Replace(bucket.ReplaceAllString(name, ""), "{}", "", 1))
		}
		slices.Sort(got)
		slices.Sort(expected[role])
		if got = slices.Compact(got); !slices.Equal(got, expected[role]) {
			t.Errorf("%s has\n%s\nwant\n%s", role, strings.Join(got, "\n"), strings.Join(expected[role], "\n"))
		}
	}
}

func TestIntakeCountsWhatItsStoreDoes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, pg := metrics.New("intake"), &fakePG{Store: memory.New()}
	st := m.Recording(ctx, pg)
	eventually(t, func() bool { return scrape(t, m)["saravus_store_reachable"] == 1 })
	before := float64(time.Now().Unix())
	if stored, err := st.Record(ctx, storetest.Sales()[0]); !stored || err != nil {
		t.Fatalf("recorded %v, %v", stored, err)
	}
	for range 2 {
		if err := st.Rotate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got := scrape(t, m)
	want(t, "after an event and two rotations", got, map[string]float64{
		"saravus_store_record_duration_seconds_count":                     1,
		`saravus_store_record_duration_seconds_bucket{le="5"}`:            1,
		`saravus_store_task_runs_total{result="ok",task="rotate"}`:        2,
		`saravus_store_task_last_success_timestamp_seconds{task="prune"}`: 0,
		`saravus_store_pool_connections{state="in_use"}`:                  3,
		`saravus_store_pool_connections{state="idle"}`:                    1,
		`saravus_store_pool_max_connections`:                              8,
		`saravus_store_pool_wait_seconds_total`:                           1.5,
		`saravus_store_task_runs_total{result="failed",task="rotate"}`:    0,
	})
	rotated := got[`saravus_store_task_last_success_timestamp_seconds{task="rotate"}`]
	if rotated < before || rotated > float64(time.Now().Unix()+1) {
		t.Errorf("last rotated at %v, now %v", rotated, before)
	}
	pg.err = store.ErrUnavailable
	if _, err := st.Prune(ctx, time.Now(), storetest.Keep); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("pruned: %v", err)
	}
	pg.err = store.ErrPruning
	if _, err := st.Prune(ctx, time.Now(), storetest.Keep); !errors.Is(err, store.ErrPruning) {
		t.Fatalf("pruned beside another process: %v", err)
	}
	pg.err = store.ErrUnavailable
	stopping, stop := context.WithCancel(ctx)
	stop()
	_ = st.Rotate(stopping)
	want(t, "after a failed prune, one left to another process, and a rotation cut short", scrape(t, m), map[string]float64{
		`saravus_store_task_runs_total{result="ok",task="prune"}`:          0,
		`saravus_store_task_runs_total{result="failed",task="prune"}`:      1,
		`saravus_store_task_runs_total{result="failed",task="rotate"}`:     0,
		`saravus_store_task_last_success_timestamp_seconds{task="prune"}`:  0,
		`saravus_store_task_last_success_timestamp_seconds{task="rotate"}`: rotated,
	})
}

// What a pass removed is counted, whether or not it went to its end, and the
// oldest event is read after it.
func TestIntakeCountsWhatItRemoves(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	const day = 24 * time.Hour
	m, pg := metrics.New("intake"), &fakePG{Store: memory.New(), oldest: time.UnixMilli(1_800_000_000_250)}
	st := m.Recording(ctx, pg)
	table := lineage.Ref{Namespace: "lake", Name: "orders"}
	if stored, err := st.Record(ctx, store.Record{Key: "k", ReceivedAt: now, Time: now, Sender: "s", Team: "team-sales",
		Job:      &store.JobClaim{Ref: lineage.Ref{Namespace: "shared", Name: "daily"}, Kind: store.Batch},
		Run:      &store.RunUpdate{ID: storetest.RunID(1), Type: lineage.Complete},
		Datasets: []store.Dataset{{Ref: table, Team: "team-sales"}}, Edges: []store.EdgeClaim{{Dataset: table, Access: store.Writes}},
	}); !stored || err != nil {
		t.Fatalf("recorded %v, %v", stored, err)
	}
	keep := store.Retention{Events: day, Runs: 7 * day, Hops: 35 * day}
	want(t, "before any pass", scrape(t, m), map[string]float64{
		`saravus_store_pruned_total{data="events"}`: 0, `saravus_store_pruned_total{data="datasets"}`: 0,
		"saravus_store_oldest_event_timestamp_seconds": 0,
	})
	p, err := st.Prune(ctx, now.Add(10000*day), keep)
	if err != nil || p.EventDays != 1 || p.Jobs == 0 || p.Datasets == 0 || p.Edges == 0 {
		t.Fatalf("pruned %+v, %v", p, err)
	}
	counted := map[string]float64{
		`saravus_store_pruned_total{data="events"}`:        1,
		`saravus_store_pruned_total{data="runs"}`:          float64(p.Runs),
		`saravus_store_pruned_total{data="edges"}`:         float64(p.Edges),
		`saravus_store_pruned_total{data="jobs"}`:          float64(p.Jobs),
		`saravus_store_pruned_total{data="datasets"}`:      float64(p.Datasets),
		`saravus_store_retention_seconds{data="events"}`:   86400,
		`saravus_store_retention_seconds{data="runs"}`:     7 * 86400,
		`saravus_store_retention_seconds{data="edges"}`:    35 * 86400,
		`saravus_store_retention_seconds{data="jobs"}`:     35 * 86400,
		`saravus_store_retention_seconds{data="datasets"}`: 35 * 86400,
		"saravus_store_oldest_event_timestamp_seconds":     1_800_000_000.25,
	}
	want(t, "after a pass", scrape(t, m), counted)

	// A pass that fails has removed something all the same.
	pg.err, pg.some, pg.unread = store.ErrUnavailable, store.Pruned{Runs: 5}, store.ErrUnavailable
	if _, err := st.Prune(ctx, now, keep); err == nil {
		t.Fatal("no error")
	}
	counted[`saravus_store_pruned_total{data="runs"}`] += 5
	want(t, "after a pass cut short, and no answer on the oldest event", scrape(t, m), counted)
	pg.oldest, pg.unread = time.Time{}, nil
	_, _ = st.Prune(ctx, now, keep)
	want(t, "without an event", scrape(t, m), map[string]float64{"saravus_store_oldest_event_timestamp_seconds": 0})
}

// A ping every 10 seconds says whether the store answers, with nobody
// using it.
func TestTheStoreIsAskedWhetherItAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, pg := metrics.New("web"), &fakePG{Store: memory.New()}
		m.Watch(t.Context(), pg)
		reachable := func(when string, v float64) {
			t.Helper()
			want(t, when, scrape(t, m), map[string]float64{"saravus_store_reachable": v})
		}
		synctest.Wait()
		reachable("at the start", 1)
		pg.away.Store(true)
		time.Sleep(10*time.Second + time.Millisecond)
		reachable("with the store away", 0)
		pg.away.Store(false)
		time.Sleep(10 * time.Second)
		reachable("with the store back", 1)
	})
}

func TestWebCountsWhatItDraws(t *testing.T) {
	m, src := metrics.New("web"), &fakeSource{}
	s := m.Source(src)
	draw := func(ctx context.Context, err error) {
		t.Helper()
		src.err = err
		_, e1 := s.Journey(ctx, view.Viewer{}, "x", journey.Both, 1)
		_, next, stop := s.Follow("x", journey.Both, 1)
		_, _, e2 := next(ctx, view.Viewer{})
		stop()
		_, e3 := s.Summaries(ctx, view.Viewer{})
		_, e4 := s.History(ctx, view.Viewer{}, "x")
		for _, e := range []error{e1, e2, e3, e4} {
			if !errors.Is(e, err) {
				t.Fatalf("gave %v, want %v", e, err)
			}
		}
	}
	draw(t.Context(), nil)
	draw(t.Context(), journey.ErrNotFound)
	draw(t.Context(), journey.ErrUnavailable)
	draw(t.Context(), fmt.Errorf("%w: %w", journey.ErrUnavailable, store.ErrUnavailable))
	draw(t.Context(), errors.New("of team-sales"))
	left, leave := context.WithCancel(t.Context())
	leave()
	draw(left, context.Canceled)
	src.broken = true
	draw(t.Context(), nil)
	src.err, src.quiet = nil, true
	_, next, _ := s.Follow("x", journey.Both, 1)
	if _, ok, err := next(t.Context(), view.Viewer{}); ok || err != nil {
		t.Fatalf("nothing to send: %v %v", ok, err)
	}
	stream := m.Streams()
	stream()
	stream()
	stream()()
	want(t, "after seven rounds", scrape(t, m), map[string]float64{
		`saravus_web_draw_duration_seconds_count{view="journey"}`:                    2,
		`saravus_web_draw_duration_seconds_count{view="list"}`:                       1,
		`saravus_web_draw_duration_seconds_count{view="history"}`:                    1,
		`saravus_web_draw_failures_total{reason="store_unreachable",view="journey"}`: 2,
		`saravus_web_draw_failures_total{reason="store_unreachable",view="list"}`:    1,
		`saravus_web_draw_failures_total{reason="store_unreachable",view="history"}`: 1,
		`saravus_web_draw_failures_total{reason="not_loaded",view="journey"}`:        2,
		`saravus_web_draw_failures_total{reason="not_loaded",view="list"}`:           1,
		`saravus_web_draw_failures_total{reason="not_loaded",view="history"}`:        1,
		`saravus_web_draw_failures_total{reason="other",view="journey"}`:             4,
		`saravus_web_draw_failures_total{reason="other",view="list"}`:                2,
		`saravus_web_draw_failures_total{reason="other",view="history"}`:             2,
		`saravus_web_streams`: 2,
	})
}

func TestNothingIsMeasuredWithoutMetrics(t *testing.T) {
	var m *metrics.Metrics
	pg, src := &fakePG{Store: memory.New()}, &fakeSource{}
	if m.Recording(t.Context(), pg) != metrics.Postgres(pg) || m.Source(src) != server.Source(src) || m.Intake() != nil || m.Streams() != nil {
		t.Error("something is wrapped")
	}
	m.Relay(newRelay(t))
	m.Watch(t.Context(), pg)
	m.Graph(nil)
	m.Started()
}

func TestOnlyTheMetricsAreServed(t *testing.T) {
	srv := httptest.NewServer(metrics.New("web").Handler())
	defer srv.Close()
	for path, status := range map[string]int{"/metrics": 200, "/": 404, "/metrics/x": 404, "/debug/pprof/": 404, "/debug/vars": 404, "/healthz": 404, "/readyz": 404, "/status": 404, "/version": 404, "/api/v1/journeys": 404} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != status || strings.Contains(string(b), "saravus_build_info") != (status == 200) {
			t.Errorf("%s: %d %.80s", path, res.StatusCode, b)
		}
	}
}

func TestTheMetricsAreOnlyRead(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions, "CANARY"} {
		w := httptest.NewRecorder()
		metrics.New("web").Handler().ServeHTTP(w, httptest.NewRequest(method, "/metrics", nil))
		if w.Code != http.StatusMethodNotAllowed || strings.Contains(w.Body.String(), "saravus_") {
			t.Errorf("%s: %d %.80s", method, w.Code, w.Body)
		}
	}
}

// slow is a measure that takes a minute to read.
type slow struct{}

func (slow) Describe(ch chan<- *prometheus.Desc) { ch <- prometheus.NewDesc("slow", "Slow.", nil, nil) }
func (slow) Collect(chan<- prometheus.Metric)    { time.Sleep(time.Minute) }

// Four pages are made at once at most, and nobody waits over 10 seconds.
func TestThePageIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := metrics.New("web")
		m.Register(slow{})
		h, start := m.Handler(), time.Now()
		read := func() (int, time.Duration) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			return w.Code, time.Since(start)
		}
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if code, took := read(); code != http.StatusServiceUnavailable || took != 10*time.Second {
					t.Errorf("a slow page: %d after %v, want 503 after 10s", code, took)
				}
			})
		}
		synctest.Wait()
		if code, took := read(); code != http.StatusServiceUnavailable || took != 0 {
			t.Errorf("a fifth page: %d after %v, want 503 at once", code, took)
		}
		wg.Wait()
		time.Sleep(time.Hour)
	})
}

func TestARoleSaysWhenItHasStarted(t *testing.T) {
	m := metrics.New("intake")
	want(t, "before", scrape(t, m), map[string]float64{"saravus_started": 0})
	m.Started()
	want(t, "after", scrape(t, m), map[string]float64{"saravus_started": 1})
}

// Web has started once it holds a graph.
func TestTheGraphsFigures(t *testing.T) {
	m, kept := metrics.New("web"), storesrc.Kept{}
	m.Graph(func() storesrc.Kept { return kept })
	kept.Unread = 1
	want(t, "during the first load", scrape(t, m), map[string]float64{
		"saravus_started": 0, "saravus_web_graph_level_timestamp_seconds": 0, "saravus_web_graph_unread_hops": 1})
	kept = storesrc.Kept{Level: time.UnixMilli(1_800_000_000_250), Loads: 2, Behind: 3, Took: 4500 * time.Millisecond, Unread: 5}
	want(t, "with a graph", scrape(t, m), map[string]float64{
		"saravus_started": 1,
		"saravus_web_graph_level_timestamp_seconds":      1_800_000_000.25,
		`saravus_web_graph_loads_total{result="level"}`:  2,
		`saravus_web_graph_loads_total{result="behind"}`: 3,
		"saravus_web_graph_load_duration_seconds":        4.5,
		"saravus_web_graph_unread_hops":                  5,
	})
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it did not happen in 5 s")
}

var (
	selector = regexp.MustCompile(`(saravus_\w+)(?:\{([^}]*)\})?`)
	matcher  = regexp.MustCompile(`(\w+)="([^"]*)"`)
)

// An alert over a name or a label no role has would never fire. The guide
// has a heading for each alert and names each measure.
func TestTheAlertsAndTheGuideFollowTheMeasures(t *testing.T) {
	var series []string
	families := map[string]bool{}
	for _, m := range everyRole(t) {
		for name := range scrape(t, m) {
			series = append(series, name)
			family, _, _ := strings.Cut(name, "{")
			for _, end := range []string{"_bucket", "_sum", "_count"} {
				family = strings.TrimSuffix(family, end)
			}
			families[family] = true
		}
	}
	guide, err := os.ReadFile("../../docs/metrics.md")
	if err != nil {
		t.Fatal(err)
	}
	for f := range families {
		if !strings.Contains(string(guide), "`"+f+"`") {
			t.Errorf("docs/metrics.md does not name %s", f)
		}
	}
	b, err := os.ReadFile("../../alerts/saravus.rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Groups []struct {
			Rules []struct{ Alert, Expr string }
		}
	}
	if err := yaml.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Groups) != 1 || len(file.Groups[0].Rules) < 10 {
		t.Fatalf("read %+v", file)
	}
	for _, r := range file.Groups[0].Rules {
		if !strings.Contains(string(guide), "\n### "+r.Alert+"\n") {
			t.Errorf("docs/metrics.md has no heading for %s", r.Alert)
		}
		found := selector.FindAllStringSubmatch(r.Expr, -1)
		if len(found) == 0 {
			t.Errorf("%s reads no measure: %s", r.Alert, r.Expr)
		}
		for _, s := range found {
			if !slices.ContainsFunc(series, func(have string) bool {
				if name, _, _ := strings.Cut(have, "{"); name != s[1] {
					return false
				}
				for _, l := range matcher.FindAllString(s[2], -1) {
					if !strings.Contains(have, l) {
						return false
					}
				}
				return true
			}) {
				t.Errorf("%s reads %s, which no role has", r.Alert, s[0])
			}
		}
	}
}

// A role's count of answers reaches the page.
func TestAnAnswerIsCounted(t *testing.T) {
	m := metrics.New("intake")
	count := m.Intake()
	count(intake.Result{Outcome: intake.Refused, Reason: "schema"})
	count(intake.Result{Outcome: intake.Stored})
	want(t, "after two answers", scrape(t, m), map[string]float64{
		`saravus_intake_events_total{outcome="refused",reason="schema"}`: 1, `saravus_intake_events_total{outcome="stored",reason=""}`: 1})
}
