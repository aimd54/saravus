// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
)

var newDB = pgtest.NewDB

func open(t *testing.T, url string) *Store {
	t.Helper()
	s, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return open(t, newDB(t)) })
}

// Two stores on one database stand for intake and web: a change recorded
// through one reaches the other through LISTEN and NOTIFY.
func TestChangesReachAnotherConnection(t *testing.T) {
	url := newDB(t)
	a, b := open(t, url), open(t, url)
	defer a.Close()
	defer b.Close()
	ch, stop := b.Changes()
	defer stop()
	time.Sleep(200 * time.Millisecond) // let b's LISTEN start
	if _, err := a.Record(context.Background(), storetest.Sales()[0]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("the other store was not told of the change")
	}
}

// Under ICU's en-US, "alpha" sorts before "Zeta"; in byte order, after.
// The memory store sorts by bytes, so Postgres must too.
func TestGraphSortsByBytes(t *testing.T) {
	s := open(t, newDB(t))
	defer s.Close()
	at := storetest.At(1, 0, 0, 0)
	for i, name := range []string{"alpha", "Zeta"} {
		_, err := s.Record(context.Background(), store.Record{
			Key: name, ReceivedAt: at, Time: at, Sender: "s", Team: "team-sales", Raw: []byte("{}"),
			Datasets: []store.Dataset{{Ref: lineage.Ref{Namespace: "ns", Name: name}, Team: "team-sales"}},
		})
		if err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	g, err := s.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Datasets) != 2 || g.Datasets[0].Name != "Zeta" || g.Datasets[1].Name != "alpha" {
		t.Fatalf("order %+v, want Zeta then alpha", g.Datasets)
	}
}

func TestUnavailableWhenTheDatabaseGoes(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	ctx := context.Background()
	if _, err := s.Record(ctx, storetest.Sales()[0]); err != nil {
		t.Fatalf("before the database goes: %v", err)
	}
	a := pgtest.Admin(t)
	cfg, _ := pgx.ParseConfig(url)
	if _, err := a.Exec(ctx, "DROP DATABASE "+cfg.Database+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record(ctx, storetest.Sales()[1]); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("record: %v, want ErrUnavailable", err)
	}
	if _, err := s.Graph(ctx); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("graph: %v, want ErrUnavailable", err)
	}
	if err := s.Ping(ctx); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("ping: %v, want ErrUnavailable", err)
	}
}

func TestUnavailableWhenNothingListens(t *testing.T) {
	s, err := Open(context.Background(), "postgres://u:p@127.0.0.1:1/none?sslmode=disable&connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Ping(context.Background()); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("ping: %v, want ErrUnavailable", err)
	}
	if err := s.Migrate(context.Background()); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("migrate: %v, want ErrUnavailable", err)
	}
}

// The store's connections run without JIT unless the URL asks for it.
func TestJITIsOffUnlessAsked(t *testing.T) {
	url := newDB(t)
	for _, tc := range []struct{ url, want string }{{url, "off"}, {url + "&jit=on", "on"}} {
		s := open(t, tc.url)
		var got string
		if err := s.pool.QueryRow(context.Background(), "SHOW jit").Scan(&got); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if got != tc.want {
			t.Errorf("%s: jit is %q, want %q", tc.url, got, tc.want)
		}
	}
}

// jobs names a listed sender, and nobody else: a person's subject is not
// kept with their jobs.
func TestJobsKeepListedSendersOnly(t *testing.T) {
	url := newDB(t)
	s := open(t, url)
	defer s.Close()
	at := storetest.At(1, 0, 0, 0)
	for _, r := range []store.Record{
		{Key: "p", Sender: "https://sso.internal alice", Team: "team-sales", Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "ns", Name: "person"}}},
		{Key: "l", Sender: "https://k8s.internal relay", Listed: true, Team: "team-sales", Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "ns", Name: "listed"}}},
	} {
		r.ReceivedAt, r.Time, r.Raw = at, at, []byte("{}")
		if _, err := s.Record(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"person": "", "listed": "https://k8s.internal relay"} {
		var got string
		if err := s.pool.QueryRow(context.Background(), "SELECT sender FROM jobs WHERE name = $1", name).Scan(&got); err != nil || got != want {
			t.Errorf("%s: sender %q, %v; want %q", name, got, err, want)
		}
	}
}

// A plan that joins each run to what lies above it in the order of their
// IDs still leaves each job's runs newest first.
func TestJobRunsAreNewestFirstUnderAnyPlan(t *testing.T) {
	s := open(t, newDB(t)+"&enable_hashjoin=off&enable_nestloop=off")
	job := lineage.Ref{Namespace: "team-sales", Name: "daily"}
	var want []string
	for i := range 5 {
		id := storetest.RunID(i)
		r := store.Record{Key: id, Time: storetest.At(1, 2, i, 0), ReceivedAt: storetest.At(1, 2, i, 0), Sender: "s", Team: "team-sales",
			Raw: []byte("{}"), Job: &store.JobClaim{Ref: job, Kind: store.Batch}, Run: &store.RunUpdate{ID: id, Type: lineage.Start, Parent: storetest.RunID(99)}}
		if ok, err := s.Record(context.Background(), r); err != nil || !ok {
			t.Fatal(ok, err)
		}
		want = append([]string{id}, want...)
	}
	all, err := s.AllJobRuns(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range all[job] {
		got = append(got, r.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("runs %v, want %v", got, want)
	}
}
