// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// whole is a relay in front of the real intake and a store.
type whole struct {
	*rig
	store store.Store
}

func newWhole(t *testing.T, st store.Store, change func(*config.Relay)) whole {
	t.Helper()
	iss := sendertest.NewIssuer(t)
	senders := []config.Sender{{Issuer: iss.URL, Audience: "saravus", Kind: "workload", ActsFor: []config.ActsFor{
		{Namespace: "trino", Name: "sender", JobNamespaces: []string{"trino", "dashboards"}, Rate: config.Rate{PerSecond: 1000, Burst: 1000}}}}}
	v, err := sender.New(senders)
	if err != nil {
		t.Fatal(err)
	}
	log := &syncBuf{}
	srv := httptest.NewServer(intake.New(intake.Options{Verifier: v, Listed: owner.List(senders), Store: st,
		Log: slog.New(slog.NewJSONHandler(log, nil)), MaxBytes: 1 << 20, Rate: 1, Burst: 1}))
	t.Cleanup(srv.Close)
	r := newRigTo(t, srv.URL, change)
	writeToken(t, r.tokenFile, iss.Workload(t, "trino", "saravus"))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("intake: %s\nrelay: %s", log, r.log)
		}
	})
	return whole{r, st}
}

// settled waits until n queries are recorded.
func (w whole) settled(t *testing.T, n int) {
	t.Helper()
	eventually(t, "recorded queries", func() bool { return w.status(t).Counts["sent"] == n })
}

// hop is a hop of the table's upstream journey, as the interface gets it.
func (w whole) hop(t *testing.T, name string) journey.Hop {
	t.Helper()
	return w.upstream(t, storesrc.DatasetID(lineage.Ref{Namespace: "trino://trino.internal:8080", Name: "lake.sales.daily"}), name)
}

// hopFrom is a hop of a job's upstream journey.
func (w whole) hopFrom(t *testing.T, job lineage.Ref, name string) journey.Hop {
	t.Helper()
	return w.upstream(t, storesrc.JobID(job), name)
}

func (w whole) upstream(t *testing.T, id, name string) journey.Hop {
	t.Helper()
	now := time.Date(2026, 12, 23, 23, 30, 0, 0, time.UTC)
	links, err := config.CompileLinks([]config.Link{{Label: "Trino", Integration: "TRINO", URL: "https://trino.internal/ui/#/queries/{{run.engineID}}"}})
	if err != nil {
		t.Fatal(err)
	}
	src := storesrc.New(w.store, health.Defaults(), time.Hour, func() time.Time { return now }).Linking(links)
	loaded(t, src)
	j, err := src.Journey(context.Background(), view.Everything(), id, journey.Upstream, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range j.Hops {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("no hop %s in %+v", name, j.Hops)
	return journey.Hop{}
}

func TestATableIsNoLongerAtRiskOnceAFailedInsertSucceeds(t *testing.T) {
	failedThenSucceeded(t, memory.New())
}

func failedThenSucceeded(t *testing.T, st store.Store) {
	const job, table = "alice/lake.sales.daily", "lake.sales.daily"
	w := newWhole(t, st, nil)
	queries := bodies(t, "insert-fails-then-succeeds")
	w.post(t, queries[:2]...)
	w.settled(t, 1)
	writer := w.hop(t, job)
	if writer.State != journey.StateFailed || writer.Detail.Reason != "DIVISION_BY_ZERO (USER_ERROR)" || writer.Team != "team-sales" {
		t.Errorf("after the failure, the job is %s: %q, for %s", writer.State, writer.Detail.Reason, writer.Team)
	}
	if h := w.hop(t, table); h.AtRisk == nil || h.AtRisk.Cause != writer.ID {
		t.Errorf("after the failure, the table's risk is %+v", h.AtRisk)
	}
	w.post(t, queries[2:]...)
	w.settled(t, 2)
	if h := w.hop(t, job); h.ID != writer.ID || h.State == journey.StateFailed {
		t.Errorf("after the success, the job %s is %s", h.ID, h.State)
	}
	if h := w.hop(t, table); h.AtRisk != nil || h.State == journey.StateFailed {
		t.Errorf("after the success, the table is %s and its risk %+v", h.State, h.AtRisk)
	}
	g, err := st.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Jobs) != 1 || len(g.Datasets) != 2 || len(g.Edges) != 2 {
		t.Errorf("recorded %+v", g)
	}
}

func TestAWriteLeadsToItsQuery(t *testing.T) { writeLeadsToItsQuery(t, memory.New()) }

// writeLeadsToItsQuery checks that the link of a write's job holds the ID
// Trino gave the last query.
func writeLeadsToItsQuery(t *testing.T, st store.Store) {
	w := newWhole(t, st, nil)
	queries := bodies(t, "insert-fails-then-succeeds")
	for i, n := range []int{1, 3} {
		w.post(t, queries[n-1:n+1]...)
		w.settled(t, i+1)
		var e struct {
			Metadata struct{ QueryID string }
		}
		if err := json.Unmarshal(queries[n], &e); err != nil || e.Metadata.QueryID == "" {
			t.Fatalf("query ID %q: %v", e.Metadata.QueryID, err)
		}
		want := []journey.Link{{Label: "Trino", URL: "https://trino.internal/ui/#/queries/" + e.Metadata.QueryID}}
		if got := w.hop(t, "alice/lake.sales.daily").Detail.Links; !slices.Equal(got, want) {
			t.Errorf("the job links to %+v, want %+v", got, want)
		}
	}
}

// loaded makes src hold what its store holds now.
func loaded(t *testing.T, src *storesrc.Source) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		src.Keep(ctx, slog.New(slog.DiscardHandler))
	}()
	for src.Ready(ctx) != nil && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	<-done
	if err := src.Ready(ctx); err != nil {
		t.Fatal(err)
	}
}
