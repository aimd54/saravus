// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/iceberg"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/prom"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// The recorded answers were given at recordedAt; the store's journeys are
// judged at storeNow.
var (
	recordedAt = time.UnixMilli(1797523112000)
	storeNow   = storetest.At(5, 0, 0, 0)
	// adapterTimeout bounds every request in these tests, and the deadline
	// a journey gives its questions.
	adapterTimeout = 300 * time.Millisecond
)

var metricsCfg = config.Metrics{
	Streams: config.Streams{
		CheckpointAge: `age{stream_job="{{job.metricName}}"}`,
		Alerts:        `ALERTS{alertstate="firing", stream_job="{{job.metricName}}"}`,
		Numbers:       []config.Query{{Label: "restarts", Query: `restarts{stream_job="{{job.metricName}}"}`}},
	},
	Topics: config.Topics{Lag: `lag{stream_job="{{job.metricName}}"}`},
}

// metricsAnswers answers the questions of metricsCfg about the stream job
// as they were recorded.
func metricsAnswers(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	name, ok := map[string]string{
		`age{stream_job="ingest_orders"}`:                         "checkpoint-age",
		`ALERTS{alertstate="firing", stream_job="ingest_orders"}`: "nothing",
		`lag{stream_job="ingest_orders"}`:                         "lag",
		`restarts{stream_job="ingest_orders"}`:                    "restarts",
	}[r.Form.Get("query")]
	if !ok {
		http.Error(w, "unexpected query "+r.Form.Get("query"), http.StatusBadRequest)
		return
	}
	answers.Handler("http/"+name)(w, r)
}

// movedTable is the recorded table with every time moved from recordedAt
// to storeNow, and written by the store's stream job.
func movedTable(t *testing.T) http.HandlerFunc {
	t.Helper()
	b, err := answers.FS.ReadFile("catalog/table-refs.json")
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	shift := recordedAt.Sub(storeNow).Milliseconds()
	var move func(any)
	move = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if n, ok := x.(json.Number); ok && k == "timestamp-ms" {
					ms, _ := n.Int64()
					v[k] = json.Number(strconv.FormatInt(ms-shift, 10))
				} else if k == "flink.job-id" {
					v[k] = storetest.FlinkJobID
				} else {
					move(x)
				}
			}
		case []any:
			for _, x := range v {
				move(x)
			}
		}
	}
	move(v)
	moved, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(moved)
	}
}

// ingestOnly answers the ingest table with table and has no other.
func ingestOnly(table http.HandlerFunc) http.HandlerFunc {
	missing := answers.Handler("catalog/table-missing")
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/namespaces/ingest/tables/orders") {
			table(w, r)
			return
		}
		missing(w, r)
	}
}

// adapters are the test servers a reader asks, and how many requests each
// got.
type adapters struct {
	metrics, catalog          http.HandlerFunc
	asked, metricsN, catalogN atomic.Int32
	// asViewer reads as the viewer; audiences gives each API an audience
	// of its own name.
	asViewer, audiences bool
	mu                  sync.Mutex
	bearer              map[string]bool // each Authorization header sent
}

// bearers lists the Authorization headers the adapters were sent.
func (a *adapters) bearers() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(maps.Keys(a.bearer))
}

func (a *adapters) reader(t *testing.T) *live.Reader {
	t.Helper()
	count := func(n *atomic.Int32, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			a.asked.Add(1)
			n.Add(1)
			a.mu.Lock()
			if a.bearer == nil {
				a.bearer = map[string]bool{}
			}
			a.bearer[r.Header.Get("Authorization")] = true
			a.mu.Unlock()
			h(w, r)
		}
	}
	ps := httptest.NewServer(count(&a.metricsN, a.metrics))
	t.Cleanup(ps.Close)
	cfg := answers.Handler("catalog/config")
	cs := httptest.NewServer(count(&a.catalogN, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/config" {
			cfg(w, r)
			return
		}
		a.catalog(w, r)
	}))
	t.Cleanup(cs.Close)
	p, err := prom.New(ps.URL, prom.Options{Timeout: adapterTimeout})
	if err != nil {
		t.Fatal(err)
	}
	c, err := iceberg.New(cs.URL, "lake-wh", iceberg.Options{Timeout: adapterTimeout})
	if err != nil {
		t.Fatal(err)
	}
	tables, err := config.CompileTables([]config.TableMap{
		{Match: `iceberg://polaris\.internal/\w+/(\w+)\.(\w+)`, Namespace: "$1", Table: "$2"},
		{Match: `iceberg://lake/(\w+)\.(\w+)`, Namespace: "$1", Table: "$2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	o := live.Options{Prom: p, Metrics: metricsCfg, Catalog: c, Tables: tables, Fresh: time.Minute,
		Now: func() time.Time { return storeNow }, AsViewer: a.asViewer}
	if a.audiences {
		o.Metrics.Exchange = config.Exchange{Audience: "metrics", Scope: "metrics"}
		o.CatalogExchange = config.Exchange{Audience: "catalog", Scope: "catalog"}
	}
	return live.NewReader(o)
}

// source is the recorded store read with a, or with nothing live when a
// is nil.
func source(t *testing.T, a *adapters) *storesrc.Level {
	t.Helper()
	s := recorded(t)
	if a != nil {
		s = s.Reading(a.reader(t), adapterTimeout)
	}
	return s
}

func dashboard(t *testing.T, s *storesrc.Level) journey.Journey {
	t.Helper()
	return dashboardAs(t, s, view.Everything())
}

func dashboardAs(t *testing.T, s *storesrc.Level, v view.Viewer) journey.Journey {
	t.Helper()
	j, err := s.Journey(ctx, v, storesrc.JobID(storetest.Dash), journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.Validate(j); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestALiveJourney(t *testing.T) {
	a := &adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t))}
	s := source(t, a)
	j := dashboard(t, s)
	judged(t, j.Hops, map[string]string{
		"DASHBOARD revenue": "ok viewed", "ICEBERG TABLE gold.revenue": "unknown",
		"SPARK gold-revenue-daily": "unknown", "ICEBERG TABLE ingest.orders": "ok written",
		"FLINK ingest-orders": "ok", "KAFKA TOPIC ingest.orders": "ok lag 0",
	})
	byName := map[string]journey.Hop{}
	for _, h := range j.Hops {
		byName[h.Name] = h
	}
	flink := byName["ingest-orders"]
	if want := storeNow.Add(-11 * time.Second); flink.Figure == nil || flink.Figure.Since == nil || !flink.Figure.Since.Equal(want) {
		t.Fatalf("checkpoint at %v, want %v", flink.Figure.Since, want)
	}
	restarts := false
	for _, n := range flink.Detail.Numbers {
		restarts = restarts || n == (journey.Number{Label: "restarts", Value: "0"})
	}
	if !restarts {
		t.Fatalf("stream numbers %+v", flink.Detail.Numbers)
	}
	var table journey.Hop
	for _, h := range j.Hops {
		if h.Kind == journey.KindTable && h.Name == "ingest.orders" {
			table = h
		}
	}
	if !strings.Contains(table.Detail.Status, "by ingest-orders, 1 row added") {
		t.Fatalf("table status %q", table.Detail.Status)
	}
	golden(t, "journey-live.json", j)

	// The list of journeys stays on the runs.
	asked := a.asked.Load()
	if _, err := s.Summaries(ctx, view.Everything()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History(ctx, view.Everything(), storesrc.JobID(storetest.Flink)); err != nil {
		t.Fatal(err)
	}
	if a.asked.Load() != asked {
		t.Fatalf("summaries and history asked %d questions", a.asked.Load()-asked)
	}
}

// Only the walked hops are asked about: one step up from the dashboard is
// its table, read from the catalog, and no stream or topic.
func TestOnlyTheWalkedHopsAreAsked(t *testing.T) {
	a := &adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t))}
	s := source(t, a)
	if _, err := s.Journey(ctx, view.Everything(), storesrc.JobID(storetest.Dash), journey.Upstream, 1); err != nil {
		t.Fatal(err)
	}
	if m, c := a.metricsN.Load(), a.catalogN.Load(); m != 0 || c != 2 {
		t.Fatalf("the dashboard and its table cost %d questions to the metrics, %d to the catalog", m, c)
	}
}

// A failure the metrics report puts what the stream feeds at risk.
func TestALiveFailureIsARisk(t *testing.T) {
	firing := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if strings.HasPrefix(r.Form.Get("query"), "ALERTS") {
			answers.Handler("http/alerts-by-metric-name")(w, r)
			return
		}
		metricsAnswers(w, r)
	}
	j := dashboard(t, source(t, &adapters{metrics: firing, catalog: ingestOnly(movedTable(t))}))
	for _, h := range j.Hops {
		switch {
		case h.Kind == journey.KindStream:
			if h.State != journey.StateFailed || h.AtRisk != nil {
				t.Errorf("the stream is %s, at risk %+v", h.State, h.AtRisk)
			}
		case h.Kind == journey.KindTopic:
			if h.AtRisk != nil {
				t.Errorf("the topic it reads is at risk from %s", h.AtRisk.Cause)
			}
		case h.AtRisk == nil || h.AtRisk.Cause != storesrc.JobID(storetest.Flink):
			t.Errorf("%s is at risk %+v", h.Name, h.AtRisk)
		}
	}
}

// A batch job reading a topic reports no consumer lag, so the topic does
// not wait for one.
func TestOnlyStreamsAreATopicsConsumers(t *testing.T) {
	st := memory.New()
	for _, r := range storetest.Sales() {
		if _, err := st.Record(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	at := storetest.At(4, 3, 0, 0)
	topic := store.Dataset{Ref: storetest.Topic, Team: "team-ingest", Topic: true}
	audit := store.Record{Key: "audit", ReceivedAt: at, Time: at, Team: "team-ingest",
		Job:      &store.JobClaim{Ref: lineage.Ref{Namespace: "team-ingest", Name: "audit-orders"}, Kind: store.Batch},
		Run:      &store.RunUpdate{ID: storetest.RunID(70), Type: lineage.Complete},
		Datasets: []store.Dataset{topic}, Edges: []store.EdgeClaim{{Dataset: topic.Ref, Access: store.Reads}}}
	if _, err := st.Record(ctx, audit); err != nil {
		t.Fatal(err)
	}
	a := &adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t))}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return storeNow }).Reading(a.reader(t), adapterTimeout)
	j, err := s.Journey(ctx, view.Everything(), storesrc.DatasetID(storetest.Topic), journey.Downstream, 1)
	if err != nil {
		t.Fatal(err)
	}
	judged(t, j.Hops, map[string]string{"KAFKA TOPIC ingest.orders": "ok lag 0", "FLINK ingest-orders": "ok", "BATCH audit-orders": "unknown"})
}

type failure struct {
	name    string
	metrics http.HandlerFunc // nil when the metrics API has no such failure
	catalog http.HandlerFunc
}

// blocked answers only once the client has gone. The body is read first:
// until then the server cannot see the client leave.
func blocked(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	<-r.Context().Done()
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

var failures = []failure{
	{name: "timeout", metrics: blocked, catalog: blocked},
	{name: "500", metrics: status(http.StatusInternalServerError, "{}"), catalog: status(http.StatusInternalServerError, "{}")},
	{name: "401", metrics: status(http.StatusUnauthorized, ""), catalog: answers.Handler("catalog/table-refused")},
	{name: "empty", metrics: answers.Handler("http/nothing"),
		catalog: status(http.StatusOK, `{"metadata":{"current-snapshot-id":-1,"snapshots":[],"snapshot-log":[]}}`)},
	{name: "missing", catalog: answers.Handler("catalog/table-missing")},
}

func states(hops []journey.Hop) map[string]journey.Hop {
	out := map[string]journey.Hop{}
	for _, h := range hops {
		out[h.KindLabel+" "+h.Name] = h
	}
	return out
}

// For each adapter and each way it fails, a hop it judges is never ok on
// its account, a hop with no other evidence is unknown with a reason, and
// the other adapter's answers stay in place.
func TestAFailingAdapterNeverMakesAHopOK(t *testing.T) {
	baseline := states(dashboard(t, source(t, nil)).Hops)
	working := states(dashboard(t, source(t, &adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t))})).Hops)
	judges := map[string]func(journey.Hop) bool{
		"metrics": func(h journey.Hop) bool { return h.Kind == journey.KindStream || h.Kind == journey.KindTopic },
		"catalog": func(h journey.Hop) bool { return h.Kind == journey.KindTable },
	}
	for adapter, judgedBy := range judges {
		changed := false
		for name, h := range working {
			changed = changed || judgedBy(h) && h.State != baseline[name].State
		}
		if !changed {
			t.Fatalf("working, the %s judge no hop differently from the runs: the test would prove nothing", adapter)
		}
	}
	for _, f := range failures {
		for adapter, judgedBy := range judges {
			bad := f.metrics
			a := &adapters{metrics: bad, catalog: ingestOnly(movedTable(t))}
			if adapter == "catalog" {
				bad = f.catalog
				a = &adapters{metrics: metricsAnswers, catalog: bad}
			}
			if bad == nil {
				continue
			}
			t.Run(adapter+"/"+f.name, func(t *testing.T) {
				began := time.Now()
				got := states(dashboard(t, source(t, a)).Hops)
				if took := time.Since(began); took > 2*adapterTimeout+time.Second {
					t.Errorf("the journey took %v", took)
				}
				for name, h := range got {
					if h.State != journey.StateOK && h.Detail.Reason == "" {
						t.Errorf("%s is %s without a reason", name, h.State)
					}
					if !judgedBy(h) {
						if h.State != working[name].State {
							t.Errorf("%s is %s, %s with both adapters answering", name, h.State, working[name].State)
						}
						continue
					}
					if h.State == journey.StateOK && baseline[name].State != journey.StateOK {
						t.Errorf("%s is ok on the account of the failing %s: %s", name, adapter, h.Detail.Status)
					}
					if baseline[name].State == journey.StateUnknown && h.State != journey.StateUnknown {
						t.Errorf("%s has no other evidence, yet is %s", name, h.State)
					}
				}
			})
		}
	}
}

// One deadline holds for every question a journey asks.
func TestOneDeadline(t *testing.T) {
	a := &adapters{metrics: blocked, catalog: blocked}
	s := recorded(t).Reading(a.reader(t), 50*time.Millisecond)
	began := time.Now()
	j := dashboard(t, s)
	if took := time.Since(began); took > adapterTimeout {
		t.Fatalf("the journey took %v with a deadline of 50ms", took)
	}
	for _, h := range j.Hops {
		if (h.Kind == journey.KindStream || h.Kind == journey.KindTopic || h.Kind == journey.KindTable) && !strings.Contains(h.Detail.Reason, "deadline") {
			t.Errorf("%s: %q", h.Name, h.Detail.Reason)
		}
		// The figure is the answer's, not the one the runs gave.
		if h.Kind == journey.KindTopic && h.Figure != nil {
			t.Errorf("%s shows %q after its metrics were asked", h.Name, h.Figure.Text)
		}
	}
}

// alice is someone logged in; refuse makes every exchange of her token
// refused.
type alice struct{ refuse bool }

func (alice) Key() string { return "https://sso.internal\x00alice" }
func (a alice) Token(_ context.Context, audience, _ string) (string, error) {
	if a.refuse {
		return "", fmt.Errorf("no token for %s: %w with 400 %q", audience, oidc.ErrRefused, "invalid_scope")
	}
	return "token-for-" + audience, nil
}

// Beside a login, the viewer's own token reaches each API. A refused
// exchange, an API refusing that token and an API with no audience each
// leave the hops it judges never ok on its account, unknown when nothing
// else judges them, and with the reason.
func TestAsAPersonAFailureNeverMakesAHopOK(t *testing.T) {
	baseline := states(dashboard(t, source(t, nil)).Hops)
	as := func(a alice) view.Viewer { return view.Viewer{Admin: true, As: a} }
	judged := func(h journey.Hop) bool {
		return h.Kind == journey.KindStream || h.Kind == journey.KindTopic || h.Kind == journey.KindTable
	}
	working := &adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t)), asViewer: true, audiences: true}
	changed := false
	for name, h := range states(dashboardAs(t, source(t, working), as(alice{})).Hops) {
		changed = changed || judged(h) && h.State != baseline[name].State
	}
	if !changed {
		t.Fatal("as alice, the adapters judge no hop differently from the runs: the test would prove nothing")
	}
	if got := working.bearers(); !slices.Equal(got, []string{"Bearer token-for-catalog", "Bearer token-for-metrics"}) {
		t.Fatalf("the adapters were sent %q", got)
	}
	for name, tc := range map[string]struct {
		a      *adapters
		as     alice
		reason string
	}{
		"a refused exchange": {&adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t)), asViewer: true, audiences: true}, alice{refuse: true},
			`the provider refused with 400 "invalid_scope"`},
		"a refused token": {&adapters{metrics: status(http.StatusForbidden, ""), catalog: answers.Handler("catalog/table-refused"), asViewer: true, audiences: true}, alice{},
			"refused the request"},
		"no audience": {&adapters{metrics: metricsAnswers, catalog: ingestOnly(movedTable(t)), asViewer: true}, alice{}, "no audience is configured"},
	} {
		t.Run(name, func(t *testing.T) {
			gave := false
			for name, h := range states(dashboardAs(t, source(t, tc.a), as(tc.as)).Hops) {
				if h.State != journey.StateOK && h.Detail.Reason == "" {
					t.Errorf("%s is %s without a reason", name, h.State)
				}
				if !judged(h) {
					continue
				}
				if h.State == journey.StateOK && baseline[name].State != journey.StateOK {
					t.Errorf("%s is ok on the account of the failure: %s", name, h.Detail.Status)
				}
				if baseline[name].State == journey.StateUnknown && h.State != journey.StateUnknown {
					t.Errorf("%s has no other evidence, yet is %s", name, h.State)
				}
				gave = gave || strings.Contains(h.Detail.Reason, tc.reason)
			}
			if !gave {
				t.Errorf("no hop gives the reason %q", tc.reason)
			}
			if !tc.a.audiences && tc.a.asked.Load() != 0 {
				t.Errorf("APIs with no audience were asked %d times", tc.a.asked.Load())
			}
		})
	}
}
