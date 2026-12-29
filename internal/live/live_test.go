// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package live_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/iceberg"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/prom"
)

// counted serves h and counts the requests it gets.
func counted(t *testing.T, h http.HandlerFunc) (string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

func promAt(t *testing.T, url string) *prom.Client {
	t.Helper()
	c, err := prom.New(url, prom.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var lagOnly = config.Metrics{Topics: config.Topics{Lag: `lag{stream_job="{{job.metricName}}"}`}}

func TestAFreshAnswerIsReused(t *testing.T) {
	url, n := counted(t, answers.Handler("http/lag"))
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	r := live.NewReader(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Fresh: 15 * time.Second, Now: func() time.Time { return now }})
	ctx := context.Background()
	first := r.Lag(ctx, nil, "ingest-orders", "team-ingest")
	if first.Err != nil || len(first.Series) != 1 {
		t.Fatalf("lag %+v", first)
	}
	now = now.Add(14 * time.Second)
	if again := r.Lag(ctx, nil, "ingest-orders", "team-ingest"); len(again.Series) != 1 || n.Load() != 1 {
		t.Fatalf("after 14 s: %+v, %d requests", again, n.Load())
	}
	// Another job is another question.
	r.Lag(ctx, nil, "other", "team-ingest")
	if n.Load() != 2 {
		t.Fatalf("another job: %d requests", n.Load())
	}
	now = now.Add(time.Second)
	r.Lag(ctx, nil, "ingest-orders", "team-ingest")
	if n.Load() != 3 {
		t.Fatalf("after 15 s: %d requests, want the question asked again", n.Load())
	}
}

// An answer past its time is dropped when another question is asked.
func TestAStaleAnswerIsForgotten(t *testing.T) {
	url, _ := counted(t, answers.Handler("http/lag"))
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	r := live.NewReader(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Fresh: 15 * time.Second, Now: func() time.Time { return now }})
	r.Lag(context.Background(), nil, "a", "")
	r.Lag(context.Background(), nil, "b", "")
	now = now.Add(15 * time.Second)
	r.Lag(context.Background(), nil, "c", "")
	if n := r.Questions(); n != 1 {
		t.Fatalf("%d questions kept, want the fresh one", n)
	}
}

func TestAFailureIsReusedLikeAnAnswer(t *testing.T) {
	url, n := counted(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	r := live.NewReader(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Fresh: time.Minute, Now: time.Now})
	for range 3 {
		if a := r.Lag(context.Background(), nil, "ingest-orders", ""); !errors.Is(a.Err, prom.ErrRefused) {
			t.Fatalf("lag %+v", a)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("%d requests to an API that refuses", n.Load())
	}
}

// A question in flight is waited for, not asked again, and a viewer who
// leaves does not end it for the others.
func TestAQuestionInFlightIsShared(t *testing.T) {
	arrived, release := make(chan struct{}, 8), make(chan struct{})
	lag := answers.Handler("http/lag")
	url, n := counted(t, func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		lag(w, r)
	})
	r := live.NewReader(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Fresh: time.Minute, Now: time.Now})
	leaving, leave := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() { left <- r.Lag(leaving, nil, "ingest-orders", "").Err }()
	<-arrived
	var wg sync.WaitGroup
	got := make([]int, 4)
	for i := range got {
		wg.Go(func() { got[i] = len(r.Lag(context.Background(), nil, "ingest-orders", "").Series) })
	}
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("the viewer who left got %v", err)
	}
	close(release)
	wg.Wait()
	for i, s := range got {
		if s != 1 {
			t.Fatalf("viewer %d got %d series", i, s)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("%d requests for one question", n.Load())
	}
}

func catalogAt(t *testing.T, table http.HandlerFunc) (*iceberg.Client, *atomic.Int32) {
	t.Helper()
	config := answers.Handler("catalog/config")
	url, n := counted(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/config" {
			config(w, r)
			return
		}
		table(w, r)
	})
	c, err := iceberg.New(url, "lake-wh", iceberg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c, n
}

var ingest = lineage.Ref{Namespace: "iceberg://polaris.internal/ingest", Name: "ingest.orders"}

func TestATableIsReadFromTheCatalog(t *testing.T) {
	cat, n := catalogAt(t, answers.Handler("catalog/table-refs"))
	tables, err := config.CompileTables([]config.TableMap{{Match: `iceberg://polaris\.internal/(\w+)/(\w+)\.(\w+)`, Namespace: "$2", Table: "$3"}})
	if err != nil {
		t.Fatal(err)
	}
	r := live.NewReader(live.Options{Catalog: cat, Tables: tables, Fresh: time.Minute, Now: time.Now})
	s := r.Table(context.Background(), nil, ingest)
	if !s.Asked || s.Err != nil || !s.Found || s.Last == nil || !s.Last.Equal(time.UnixMilli(1797523111296)) {
		t.Fatalf("snapshots %+v", s)
	}
	// Times are given in UTC, whatever the machine's zone.
	if s.Last.Location() != time.UTC || s.Log[0].Location() != time.UTC {
		t.Fatalf("times in %v and %v", s.Last.Location(), s.Log[0].Location())
	}
	if s.Added == nil || *s.Added != 1 || s.EngineID != "04fd7a1e876d8e562781f8819aba2641" || s.Engine != "flink" || len(s.Log) != 25 || s.Rewrites != 0 {
		t.Fatalf("snapshots %+v", s)
	}
	r.Table(context.Background(), nil, ingest)
	if n.Load() != 2 {
		t.Fatalf("%d requests: want the prefix and the table once", n.Load())
	}
	if s := r.Table(context.Background(), nil, lineage.Ref{Namespace: "kafka://kafka.internal:9092", Name: "ingest.orders"}); s.Asked {
		t.Fatalf("a dataset no map names was asked: %+v", s)
	}
}

func TestATableTheCatalogLacks(t *testing.T) {
	cat, _ := catalogAt(t, answers.Handler("catalog/table-missing"))
	tables, _ := config.CompileTables([]config.TableMap{{Match: `.*/(\w+)\.(\w+)`, Namespace: "$1", Table: "$2"}})
	r := live.NewReader(live.Options{Catalog: cat, Tables: tables, Fresh: time.Minute, Now: time.Now})
	if s := r.Table(context.Background(), nil, ingest); !s.Asked || s.Err != nil || s.Found {
		t.Fatalf("snapshots %+v", s)
	}
	cat, _ = catalogAt(t, answers.Handler("catalog/table-refused"))
	r = live.NewReader(live.Options{Catalog: cat, Tables: tables, Fresh: time.Minute, Now: time.Now})
	if s := r.Table(context.Background(), nil, ingest); !s.Asked || !errors.Is(s.Err, iceberg.ErrRefused) {
		t.Fatalf("snapshots %+v", s)
	}
}

func TestNothingIsReadWithoutAdapters(t *testing.T) {
	tables, _ := config.CompileTables([]config.TableMap{{Match: `.*/(\w+)\.(\w+)`, Namespace: "$1", Table: "$2"}})
	r := live.NewReader(live.Options{Metrics: lagOnly, Tables: tables, Fresh: time.Minute, Now: time.Now})
	a, numbers := r.Stream(context.Background(), nil, "ingest-orders", "")
	if r.Lag(context.Background(), nil, "ingest-orders", "").Asked || a.Alerts.Asked || numbers != nil || r.Table(context.Background(), nil, ingest).Asked {
		t.Fatal("asked without an adapter")
	}
}

// person is someone logged in, whose token for an audience is
// token-<name>-<audience>, granted only through the scope of that name.
type person struct{ name string }

func (p person) Key() string { return "https://sso.internal\x00" + p.name }
func (p person) Token(_ context.Context, audience, scope string) (string, error) {
	if scope != audience {
		return "", errors.New("no scope carries " + audience)
	}
	return "token-" + p.name + "-" + audience, nil
}

// asViewer reads as each person, the metrics through the audience metrics
// and the catalog through catalog.
func asViewer(o live.Options) *live.Reader {
	o.AsViewer = true
	o.Metrics.Exchange = config.Exchange{Audience: "metrics", Scope: "metrics"}
	o.CatalogExchange = config.Exchange{Audience: "catalog", Scope: "catalog"}
	o.Fresh, o.Now = time.Minute, time.Now
	return live.NewReader(o)
}

// only answers alice's token for audience with h, and refuses any other.
func only(audience string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/config" && r.Header.Get("Authorization") != "Bearer token-alice-"+audience {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

// Alice may read and Bob may not: what is kept for one is never given to
// the other, in either order.
func TestAnAnswerIsNeverGivenToAnotherPerson(t *testing.T) {
	url, n := counted(t, only("metrics", answers.Handler("http/lag")))
	cat, catN := catalogAt(t, only("catalog", answers.Handler("catalog/table-refs")))
	tables, _ := config.CompileTables([]config.TableMap{{Match: `iceberg://polaris\.internal/(\w+)/(\w+)\.(\w+)`, Namespace: "$2", Table: "$3"}})
	r := asViewer(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Catalog: cat, Tables: tables})
	alice, bob := person{"alice"}, person{"bob"}
	for _, as := range []person{alice, bob, alice, bob} {
		lag := r.Lag(context.Background(), as, "ingest-orders", "team-ingest")
		table := r.Table(context.Background(), as, ingest)
		switch read := as == alice; {
		case read && (lag.Err != nil || len(lag.Series) != 1 || table.Err != nil || !table.Found):
			t.Fatalf("alice: lag %+v, table %+v", lag, table)
		case !read && (!errors.Is(lag.Err, prom.ErrRefused) || !errors.Is(table.Err, iceberg.ErrRefused)):
			t.Fatalf("bob was given %+v and %+v", lag, table)
		}
	}
	if n.Load() != 2 || catN.Load() != 3 || r.Questions() != 4 {
		t.Fatalf("%d metrics and %d catalog requests, %d questions kept: want each person asked once", n.Load(), catN.Load(), r.Questions())
	}
}

// Beside a login, a question with nobody to ask as, or to an API with no
// audience, is answered with the reason and not asked.
func TestBesideALoginSomeQuestionsAreNotAsked(t *testing.T) {
	url, n := counted(t, answers.Handler("http/lag"))
	cat, catN := catalogAt(t, answers.Handler("catalog/table-refs"))
	tables, _ := config.CompileTables([]config.TableMap{{Match: `.*/(\w+)\.(\w+)`, Namespace: "$1", Table: "$2"}})
	r := asViewer(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Catalog: cat, Tables: tables})
	if a := r.Lag(context.Background(), nil, "ingest-orders", ""); !a.Asked || !errors.Is(a.Err, live.ErrNobody) {
		t.Errorf("lag as nobody: %+v", a)
	}
	if s := r.Table(context.Background(), nil, ingest); !s.Asked || !errors.Is(s.Err, live.ErrNobody) {
		t.Errorf("table as nobody: %+v", s)
	}
	r = live.NewReader(live.Options{Prom: promAt(t, url), Metrics: lagOnly, Catalog: cat, Tables: tables, AsViewer: true, Fresh: time.Minute, Now: time.Now})
	if a := r.Lag(context.Background(), person{"alice"}, "ingest-orders", ""); !a.Asked || !errors.Is(a.Err, live.ErrNoAudience) {
		t.Errorf("lag with no audience: %+v", a)
	}
	if s := r.Table(context.Background(), person{"alice"}, ingest); !s.Asked || !errors.Is(s.Err, live.ErrNoAudience) {
		t.Errorf("table with no audience: %+v", s)
	}
	if n.Load()+catN.Load() != 0 {
		t.Fatalf("asked %d times", n.Load()+catN.Load())
	}
}
