// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// asked is what the adapters were asked: the queries, and the paths of the
// catalog's tables.
type asked struct {
	mu   sync.Mutex
	what []string
}

func (a *asked) note(s string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.what = append(a.what, s)
}

func (a *asked) holds(part string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(a.what, func(s string) bool { return strings.Contains(s, part) })
}

// One recorded store is drawn by sources that differ in their kinds alone,
// as web is before and after its file changes.
func TestConfiguredKindsDecideWhatRecordedDatasetsAre(t *testing.T) {
	st := memory.New()
	queue := lineage.Ref{Namespace: "amqp://rabbitmq.internal:5672", Name: "orders"}
	for _, r := range storetest.Sales() {
		// The stream reads a queue beside the topic.
		if r.Job != nil && r.Job.Ref == storetest.Flink {
			d, e := r.Datasets[0], r.Edges[0]
			d.Ref, d.Topic, e.Dataset = queue, false, queue
			r.Datasets, r.Edges = append(slices.Clone(r.Datasets), d), append(slices.Clone(r.Edges), e)
		}
		if _, err := st.Record(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	const lag, table = "lag{", "/tables/orders"
	for _, tc := range []struct {
		name  string
		kinds []config.DatasetKind
		root  lineage.Ref
		kind  journey.Kind
		// card is the label, name, state and figure drawn.
		card             string
		asksLag, asksOne bool
	}{
		{"a queue, none configured", nil, queue, journey.KindTable, "TABLE orders unknown no writer", false, false},
		{"a queue", []config.DatasetKind{{Match: `amqp://.*`, Kind: "topic", Label: "RABBITMQ QUEUE"}}, queue, journey.KindTopic, "RABBITMQ QUEUE orders ok lag 0", true, false},
		{"a queue without a label", []config.DatasetKind{{Match: `amqp://.*`, Kind: "topic"}}, queue, journey.KindTopic, "TOPIC orders ok lag 0", true, false},
		{"a queue, another configured", []config.DatasetKind{{Match: `pubsub/topic:.*`, Kind: "topic"}}, queue, journey.KindTable, "TABLE orders unknown no writer", false, false},
		{"Kafka, none configured", nil, storetest.Topic, journey.KindTopic, "KAFKA TOPIC ingest.orders ok lag 0", true, false},
		{"Kafka, another configured", []config.DatasetKind{{Match: `amqp://.*`, Kind: "topic"}}, storetest.Topic, journey.KindTopic, "KAFKA TOPIC ingest.orders ok lag 0", true, false},
		{"Kafka, named otherwise", []config.DatasetKind{{Match: `kafka://.*`, Kind: "topic", Label: "REDPANDA TOPIC"}}, storetest.Topic, journey.KindTopic, "REDPANDA TOPIC ingest.orders ok lag 0", true, false},
		{"Kafka as a table", []config.DatasetKind{{Match: `kafka://.*`, Kind: "table"}}, storetest.Topic, journey.KindTable, "KAFKA TABLE ingest.orders unknown no writer", false, false},
		{"a table, none configured", nil, storetest.Ingest, journey.KindTable, "ICEBERG TABLE ingest.orders ok written", false, true},
		// The catalog holds a table of that name, and is not asked for it.
		{"a table as a topic", []config.DatasetKind{{Match: `iceberg://.*`, Kind: "topic"}}, storetest.Ingest, journey.KindTopic, "ICEBERG TOPIC ingest.orders unknown no metrics", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kinds, err := config.CompileKinds(tc.kinds)
			if err != nil {
				t.Fatal(err)
			}
			var got asked
			var log lines
			catalog := ingestOnly(movedTable(t))
			a := &adapters{metrics: func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				got.note(r.Form.Get("query"))
				metricsAnswers(w, r)
			}, catalog: func(w http.ResponseWriter, r *http.Request) {
				got.note(r.URL.Path)
				catalog(w, r)
			}}
			s := storesrc.NewLevel(st, health.Defaults(), time.Hour, func() time.Time { return storeNow }).Reading(a.reader(t), adapterTimeout).LogTo(log.logger())
			s.WithKinds(kinds)
			id := storesrc.DatasetID(tc.root)
			// A table's job is one step up, a topic's one step down.
			dir := journey.Downstream
			if tc.root == storetest.Ingest {
				dir = journey.Upstream
			}
			j, err := s.Journey(ctx, view.Everything(), id, dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := journey.Validate(j); err != nil {
				t.Fatal(err)
			}
			hops := slices.DeleteFunc(slices.Clone(j.Hops), func(h journey.Hop) bool { return h.ID != id })
			judged(t, hops, cardOf(tc.card, tc.root.Name))
			if hops[0].Kind != tc.kind {
				t.Errorf("drawn as a %s, want a %s", hops[0].Kind, tc.kind)
			}
			if got.holds(lag) != tc.asksLag || got.holds(table) != tc.asksOne {
				t.Errorf("asked %q, want a lag: %v, a table: %v", got.what, tc.asksLag, tc.asksOne)
			}
			h, err := s.History(ctx, view.Everything(), id)
			if err != nil || h.Hop.Kind != tc.kind || h.Hop.KindLabel != hops[0].KindLabel {
				t.Errorf("history of a %s %q, %v", h.Hop.Kind, h.Hop.KindLabel, err)
			}
			// What is held is what the store answers, by the same kinds.
			for range storesrc.Parts {
				if !s.Compare(ctx, s.NextPart()) {
					t.Fatal("a comparison failed")
				}
			}
			if log.count("ERROR") != 0 {
				t.Errorf("held otherwise than recorded: %s", log.String())
			}
		})
	}
}

// cardOf splits "LABEL name state figure" into what judged wants.
func cardOf(card, name string) map[string]string {
	label, rest, _ := strings.Cut(card, " "+name+" ")
	return map[string]string{label + " " + name: rest}
}

// queues are the kinds that make a topic of any dataset called events.
func queues(t *testing.T, label string) config.Kinds {
	t.Helper()
	kinds, err := config.CompileKinds([]config.DatasetKind{{Match: `.*\.events`, Kind: "topic", Label: label}})
	if err != nil {
		t.Fatal(err)
	}
	return kinds
}

// People of one team share the drawing of a configured topic, with its label.
// Each is told only the lag read with their own rights, and the drawing they
// share holds none.
func TestAConfiguredTopicInASharedDrawing(t *testing.T) {
	b := &board{t: t, st: memory.New(), topics: map[string]bool{}, team: map[string]string{"a.events": "team-a", "a.out": "team-a"}}
	b.run("team-a", "pump", store.Stream, storetest.RunID(1), boardNow.Add(-time.Hour), []string{"a.events"}, []string{"a.out"}, lineage.Start, "", "")
	s := storesrc.NewLevel(b.st, health.Defaults(), time.Hour, func() time.Time { return boardNow }).Reading(&personal{}, time.Second)
	s.WithKinds(queues(t, "RABBITMQ QUEUE"))
	s.Level(ctx)
	open := func(as view.Credential) *page {
		p := &page{s: s.Source, v: view.Viewer{Teams: []string{"team-a"}, As: as}, root: storesrc.DatasetID(tableRef("a.events")), dir: journey.Downstream, depth: 1}
		p.open()
		t.Cleanup(p.stop)
		if ok, err := p.take(t); err != nil || !ok {
			t.Fatal(ok, err)
		}
		return p
	}
	lags := func(p *page) (of []string) {
		for _, n := range []string{"ann", "bob"} {
			if strings.Contains(p.shown, "lag of "+n) {
				of = append(of, n)
			}
		}
		return of
	}
	ann, bob := open(person("ann")), open(person("bob"))
	s.Reading(nil, 0)
	recorded := open(nil)
	if s.Open() != 1 || s.Draws() != 1 {
		t.Errorf("%d drawings of %d boards, want one", s.Draws(), s.Open())
	}
	for _, tc := range []struct {
		name string
		p    *page
		want []string
	}{{"ann", ann, []string{"ann"}}, {"bob", bob, []string{"bob"}}, {"the shared drawing", recorded, nil}} {
		if got := lags(tc.p); !slices.Equal(got, tc.want) {
			t.Errorf("%s holds the lags of %v, want %v", tc.name, got, tc.want)
		}
		if n := strings.Count(tc.p.shown, `"kind":"topic","kindLabel":"RABBITMQ QUEUE"`); n != 1 {
			t.Errorf("%s has %d queues, want 1: %s", tc.name, n, tc.p.shown)
		}
	}
	// What is recorded of a queue no job writes is judged as a topic's.
	if why := "a topic is judged by its consumers' lag, and no metrics are read"; recorded.last.Hops[0].Detail.Reason != why {
		t.Errorf("the shared drawing says %q, want %q", recorded.last.Hops[0].Detail.Reason, why)
	}
}

// A dataset whose row was not read is what its name says by the configured
// kinds, and is asked nothing about. The label of one that a viewer does not
// see reaches them no more than its name does.
func TestTheKindOfADatasetNotReadYet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds config.Kinds
		kind  journey.Kind
		label string
	}{
		{"none configured", config.Kinds{}, journey.KindTable, "DATASET"},
		{"with a label", queues(t, "RABBITMQ QUEUE"), journey.KindTopic, "RABBITMQ QUEUE"},
		{"without one", queues(t, ""), journey.KindTopic, "ICEBERG TOPIC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &board{t: t, st: memory.New(), topics: map[string]bool{}, team: map[string]string{
					"a.events": "team-a", "a.out": "team-a", "b.events": "team-b", "b.out": "team-b"}}
				at := boardNow.Add(-time.Hour)
				b.run("team-b", "behind", store.Stream, storetest.RunID(1), at, []string{"b.events"}, []string{"b.out"}, lineage.Start, "", "")
				b.run("team-a", "pump", store.Stream, storetest.RunID(2), at, []string{"a.events", "b.out"}, []string{"a.out"}, lineage.Start, "", "")
				st := &heavy{Store: b.st, rows: true, jobs: func(r store.HopRef) bool { return strings.HasSuffix(r.Name, ".events") }}
				st.on.Store(true)
				live := &personal{}
				s := storesrc.New(st, health.Defaults(), time.Hour, func() time.Time { return boardNow }).WithKinds(tc.kinds).Reading(live, time.Second)
				c, stop := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { defer close(done); s.Keep(c, slog.New(slog.DiscardHandler)) }()
				defer func() { stop(); <-done }()
				time.Sleep(2 * time.Minute)
				for _, who := range []struct {
					v    view.Viewer
					want []string
				}{{ofA, []string{"a.events"}}, {view.Everything(), []string{"a.events", "b.events"}}} {
					who.v.As = person("ann")
					j, err := s.Journey(ctx, who.v, storesrc.DatasetID(tableRef("a.out")), journey.Upstream, 5)
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, h := range j.Hops {
						if !strings.HasSuffix(h.Name, ".events") {
							if h.KindLabel == tc.label {
								t.Errorf("%s is called %s", h.Name, h.KindLabel)
							}
							continue
						}
						got = append(got, h.Name)
						if h.Kind != tc.kind || h.KindLabel != tc.label || h.State != journey.StateUnknown || !strings.HasSuffix(h.Detail.Reason, "not been read yet") {
							t.Errorf("%s is a %s %q, %s: %q; want a %s %q", h.Name, h.Kind, h.KindLabel, h.State, h.Detail.Reason, tc.kind, tc.label)
						}
					}
					if slices.Sort(got); !slices.Equal(got, who.want) {
						t.Errorf("%v sees %v, want %v", who.v.Teams, got, who.want)
					}
					if n := strings.Count(text(t, j, err), `"`+tc.label+`"`); n != len(who.want) {
						t.Errorf("%v reads %q %d times, want %d", who.v.Teams, tc.label, n, len(who.want))
					}
				}
			})
		})
	}
}

// workloads takes a token for the namespace of the workload that sent it.
type workloads struct{}

func (workloads) Verify(_ context.Context, raw string) (sender.Sender, error) {
	return sender.Sender{Issuer: "https://issuer.internal", Subject: raw, Kind: sender.Workload, Namespace: raw}, nil
}

// lateInto is a store with what intake records of a job of team b, which
// wrote d every day until three days ago, and one of team a, which read it an
// hour ago and wrote a table. Both datasets are team a's.
func lateInto(t *testing.T, d lineage.Ref) (st store.Store, out lineage.Ref) {
	t.Helper()
	rules, err := owner.Compile(config.Ownership{Workloads: []config.Pattern{{Match: "team-[ab]", Team: "$0"}}, Datasets: []config.Pattern{{Match: "^", Team: "team-a"}}})
	if err != nil {
		t.Fatal(err)
	}
	st, out = memory.New(), lineage.Ref{Namespace: "iceberg://lakehouse", Name: "a.out"}
	h := intake.New(intake.Options{Verifier: workloads{}, Owners: rules, Store: st, Log: slog.New(slog.DiscardHandler),
		MaxBytes: 1 << 20, Rate: 1000, Burst: 1000, Now: func() time.Time { return boardNow }})
	n := 0
	send := func(team, job, typ string, at time.Time, sets string) {
		body := fmt.Sprintf(`{"eventType":%q,"eventTime":%q,"producer":"https://producer.internal",
			"schemaURL":"https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent",
			"run":{"runId":%q},"job":{"namespace":%q,"name":%q},%s}`, typ, at.Format(time.RFC3339), storetest.RunID(n), team, job, sets)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/lineage", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+team)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("intake answered %d %s", w.Code, w.Body)
		}
	}
	run := func(team, job string, at time.Time, sets string) {
		n++
		send(team, job, "START", at.Add(-time.Minute), sets)
		send(team, job, "COMPLETE", at, sets)
	}
	named := func(r lineage.Ref) string { return fmt.Sprintf(`[{"namespace":%q,"name":%q}]`, r.Namespace, r.Name) }
	for day := 12; day >= 3; day-- {
		run("team-b", "fill", boardNow.AddDate(0, 0, -day), `"inputs":[],"outputs":`+named(d))
	}
	run("team-a", "use", boardNow.Add(-time.Hour), `"inputs":`+named(d)+`,"outputs":`+named(out))
	return st, out
}

// A late write puts what lies behind a table at risk once the table's row was
// read, and never what lies behind a topic. It does so whether or not the
// dataset is drawn. Its writer is of another team, so that the dataset alone
// can be the cause.
func TestTheRiskBehindADatasetNotReadYet(t *testing.T) {
	topic := lineage.Ref{Namespace: "kafka://kafka.internal:9092", Name: "a.orders"}
	table := lineage.Ref{Namespace: "iceberg://lakehouse", Name: "a.orders"}
	queue := lineage.Ref{Namespace: "amqp://rabbitmq.internal:5672", Name: "a.orders"}
	for _, tc := range []struct {
		name  string
		d     lineage.Ref
		kinds []config.DatasetKind
		kind  journey.Kind
	}{
		{"a topic", topic, nil, journey.KindTopic},
		{"a table", table, nil, journey.KindTable},
		{"a queue, none configured", queue, nil, journey.KindTable},
		{"a queue configured as a topic", queue, []config.DatasetKind{{Match: `amqp://.*`, Kind: "topic"}}, journey.KindTopic},
		{"Kafka configured as a table", topic, []config.DatasetKind{{Match: `kafka://.*`, Kind: "table"}}, journey.KindTable},
	} {
		for _, read := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, read %v", tc.name, read), func(t *testing.T) {
				kinds, err := config.CompileKinds(tc.kinds)
				if err != nil {
					t.Fatal(err)
				}
				recorded, out := lateInto(t, tc.d)
				synctest.Test(t, func(t *testing.T) {
					st := &heavy{Store: recorded, rows: true, jobs: func(r store.HopRef) bool { return r.Ref == tc.d }}
					st.on.Store(!read)
					s := storesrc.New(st, health.Defaults(), time.Hour, func() time.Time { return boardNow }).WithKinds(kinds)
					c, stop := context.WithCancel(ctx)
					done := make(chan struct{})
					go func() { defer close(done); s.Keep(c, slog.New(slog.DiscardHandler)) }()
					defer func() { stop(); <-done }()
					time.Sleep(2 * time.Minute)

					j, err := s.Journey(ctx, ofA, storesrc.DatasetID(tc.d), journey.Downstream, 1)
					if err != nil {
						t.Fatal(err)
					}
					i := slices.IndexFunc(j.Hops, func(h journey.Hop) bool { return h.Name == tc.d.Name })
					if i < 0 {
						t.Fatal("the dataset is not drawn")
					}
					if h := j.Hops[i]; h.Kind != tc.kind || (h.KindLabel == "DATASET") != (!read && tc.kinds == nil) {
						t.Errorf("drawn as a %s %q, want a %s", h.Kind, h.KindLabel, tc.kind)
					}
					// The dataset is two steps up: not drawn, then drawn.
					for depth, drawn := range map[int][]string{1: {"use", out.Name}, 2: {"use", out.Name, tc.d.Name}} {
						j, err = s.Journey(ctx, ofA, storesrc.DatasetID(out), journey.Upstream, depth)
						if err != nil {
							t.Fatal(err)
						}
						var names []string
						for _, h := range j.Hops {
							if h.Role == journey.RoleCollapsed {
								continue
							}
							names = append(names, h.Name)
							want := read && tc.kind == journey.KindTable && h.Name != tc.d.Name
							if atRisk := h.AtRisk != nil; atRisk != want {
								t.Errorf("depth %d: %s is at risk: %v, want %v", depth, h.Name, atRisk, want)
							}
						}
						slices.Sort(names)
						slices.Sort(drawn)
						if !slices.Equal(names, drawn) {
							t.Errorf("depth %d: %v are drawn, want %v", depth, names, drawn)
						}
					}
				})
			})
		}
	}
}
