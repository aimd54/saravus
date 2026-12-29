// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

var ofA, ofB = view.Viewer{Teams: []string{"team-a"}}, view.Viewer{Teams: []string{"team-b"}}

// record records a run that ended an hour before now, of a job of any team
// in one namespace, writing the tables named.
func record(t *testing.T, st store.Store, team, job string, kind store.JobKind, id int, now time.Time, reason string, tables ...string) {
	t.Helper()
	typ := lineage.Complete
	if reason != "" {
		typ = lineage.Fail
	}
	at := now.Add(-time.Hour)
	r := store.Record{Key: fmt.Sprint(team, job, id, now), ReceivedAt: at, Time: at, Team: team,
		Job: &store.JobClaim{Ref: jobRef("shared", job), Kind: kind},
		Run: &store.RunUpdate{ID: storetest.RunID(id), Type: typ, Error: reason}}
	for _, name := range tables {
		r.Datasets = append(r.Datasets, store.Dataset{Ref: tableRef(name), Team: "team-a"})
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: tableRef(name), Access: store.Writes})
	}
	if ok, err := st.Record(ctx, r); err != nil || !ok {
		t.Fatalf("recording %s: %v %v", job, ok, err)
	}
}

// numbered is a Live that gives every stream a number, and counts what it is
// asked.
type numbered struct {
	mu    sync.Mutex
	asked []string
}

func (n *numbered) ask(what string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.asked = append(n.asked, what)
}

func (n *numbered) Stream(_ context.Context, _ view.Credential, job, _ string) (health.StreamAnswers, []journey.Number) {
	n.ask("stream " + job)
	return health.StreamAnswers{}, []journey.Number{{Label: "live-label", Value: "live-value"}}
}

func (n *numbered) Lag(_ context.Context, _ view.Credential, job, _ string) health.Answer {
	n.ask("lag " + job)
	return health.Answer{Asked: true}
}

func (n *numbered) Table(_ context.Context, _ view.Credential, d lineage.Ref) health.Snapshots {
	n.ask("table " + d.Name)
	return health.Snapshots{Asked: true}
}

// A job goes to another team while the list of changes cannot be read: it was
// pruned, and its name recorded again. The graph still says who owned it.
func TestWhoReadsRunsIsDecidedWithThem(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	old := c.now().Add(-storetest.Keep.Hops)
	for _, job := range []string{"load", "tail"} {
		kind := store.Batch
		if job == "tail" {
			kind = store.Stream
		}
		record(t, st, "team-a", job, kind, 1, old, "reason-of-a", "lent")
	}
	// The table stays a's, and so does a job with a run of the same ID.
	record(t, st, "team-a", "stays", store.Batch, 1, c.now(), "", "lent")
	asked := &numbered{}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).Reading(asked, time.Second)
	s.Level(ctx)
	s.Level(ctx) // reads the owners, which are not due again
	id := func(job string) string { return storesrc.JobID(jobRef("shared", job)) }
	seen := func() string {
		j, err := s.Source.Journey(ctx, ofA, id("tail"), journey.Both, 1)
		return text(t, j, err)
	}
	if h, err := s.Source.History(ctx, ofA, id("load")); err != nil || len(h.Runs) != 1 || h.Runs[0].Reason != "reason-of-a" {
		t.Fatalf("the owner's history: %+v %v", h.Runs, err)
	}
	if body := seen(); !strings.Contains(body, "live-value") {
		t.Fatalf("the owner's stream is not read live: %s", body)
	}

	// Nobody can say who owns the stream while the store is away.
	st.away.Store(true)
	asked.asked = nil
	if body := seen(); strings.Contains(body, "live-value") || len(asked.asked) != 0 {
		t.Errorf("without the store, asked %q", asked.asked)
	}
	st.away.Store(false)

	st.behind.Store(true)
	if _, err := st.Prune(ctx, c.now(), storetest.Keep); err != nil {
		t.Fatal(err)
	}
	record(t, st, "team-b", "load", store.Batch, 1, c.now(), "reason-of-b", "lent")
	record(t, st, "team-b", "tail", store.Stream, 2, c.now(), "", "lent")
	s.Turn(ctx)
	asked.asked = nil

	if h, err := s.Source.History(ctx, ofA, id("load")); !errors.Is(err, journey.ErrNotFound) {
		t.Errorf("the history of b's job, asked by a: %+v %v", h, err)
	}
	h, err := s.Source.History(ctx, ofA, storesrc.DatasetID(tableRef("lent")))
	if err != nil {
		t.Fatal(err)
	}
	runs := map[string]int{}
	for _, r := range h.Runs {
		runs[r.ID]++
		if r.Reason != "" {
			t.Errorf("a is told why a job of b failed: %+v", r)
		}
	}
	if len(h.Runs) != 3 || runs[storetest.RunID(1)] != 1 || runs[storetest.RunID(2)] != 0 {
		t.Errorf("runs %v, want one of a's under its ID and two others", runs)
	}
	if body := seen(); strings.Contains(body, "live-value") {
		t.Errorf("a is shown the numbers of a stream of b's: %s", body)
	}
	for _, q := range asked.asked {
		if q == "stream tail" {
			t.Errorf("asked about it for a: %q", asked.asked)
		}
	}
	// Its new team waits for the graph.
	if _, err := s.Source.History(ctx, ofB, id("load")); !errors.Is(err, journey.ErrNotFound) {
		t.Errorf("asked by b: %v", err)
	}
}

// Another team's table is seen through an edge of the viewer's own job. While
// the store cannot be read, that edge goes when it would have.
func TestAccessFadesWhileTheStoreIsAway(t *testing.T) {
	st, c := &lab{Store: memory.New()}, &clock{}
	b := &board{t: t, st: st.Store.(*memory.Store), team: map[string]string{"b.table": "team-b", "a.table": "team-a"}}
	b.run("team-a", "reads", store.Batch, storetest.RunID(1), c.now().Add(-time.Hour), []string{"b.table"}, []string{"a.table"}, lineage.Complete, "", "")
	b.run("team-b", "writes", store.Batch, storetest.RunID(2), c.now().Add(-time.Hour), nil, []string{"b.table"}, lineage.Complete, "", "")
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now)
	s.Level(ctx)
	theirs, mine := storesrc.DatasetID(tableRef("b.table")), storesrc.JobID(jobRef("team-a", "reads"))
	shows := func(when string, want bool) {
		t.Helper()
		_, err := s.Source.Journey(ctx, ofA, theirs, journey.Both, 3)
		_, histErr := s.Source.History(ctx, ofA, theirs)
		if want != (err == nil) || !want && (!errors.Is(err, journey.ErrNotFound) || !errors.Is(histErr, journey.ErrNotFound)) {
			t.Errorf("%s: %v, %v", when, err, histErr)
		}
		j, err := s.Source.Journey(ctx, ofA, mine, journey.Both, 3)
		if body := text(t, j, err); strings.Contains(body, "b.table") != want {
			t.Errorf("%s, from their job: %s", when, body)
		}
		boxes := 0
		for _, h := range j.Hops {
			if h.Role == journey.RoleCollapsed {
				boxes++
			}
		}
		// The edge that led there has faded too, so nothing stands for it.
		if n := map[bool]int{true: 1, false: 0}[want]; boxes != n {
			t.Errorf("%s: %d boxes, want %d", when, boxes, n)
		}
		if !j.ObservedAt.Equal(boardNow) {
			t.Errorf("%s: observed at %v", when, j.ObservedAt)
		}
	}
	shows("level", true)
	st.away.Store(true)
	c.add(6 * 24 * time.Hour)
	s.Turn(ctx)
	shows("away for six days", true)
	c.add(294 * 24 * time.Hour)
	s.Turn(ctx)
	shows("away for 300 days", false)
}

// handed is a store that gives some hops other owners when asked for those
// alone.
type handed struct {
	store.Store
	to map[store.HopRef]string
}

func (h *handed) Teams(ctx context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	teams, err := h.Store.Teams(ctx, refs)
	for r, team := range h.to {
		if _, ok := teams[r]; ok {
			teams[r] = team
		}
	}
	return teams, err
}

// The lag of a topic is asked for with the names of the jobs that read it, so
// each of them must have the team it is held with, and not the topic alone.
func TestALagNeedsTheOwnerOfItsJob(t *testing.T) {
	st, c := &handed{Store: memory.New()}, &clock{}
	at := c.now().Add(-time.Hour)
	reads := store.Record{Key: "reads", ReceivedAt: at, Time: at, Team: "team-a", Job: &store.JobClaim{Ref: jobRef("shared", "tail"), Kind: store.Stream},
		Datasets: []store.Dataset{{Ref: tableRef("topic"), Team: "team-a", Topic: true}}, Edges: []store.EdgeClaim{{Dataset: tableRef("topic"), Access: store.Reads}}}
	if ok, err := st.Record(ctx, reads); err != nil || !ok {
		t.Fatal(ok, err)
	}
	asked := &numbered{}
	s := storesrc.NewLevel(st, health.Defaults(), time.Hour, c.now).Reading(asked, time.Second)
	for _, team := range []string{"team-a", "team-b"} {
		st.to, asked.asked = map[store.HopRef]string{{Kind: store.JobHop, Ref: jobRef("shared", "tail")}: team}, nil
		if _, err := s.Journey(ctx, ofA, storesrc.DatasetID(tableRef("topic")), journey.Both, 1); err != nil {
			t.Fatal(err)
		}
		if got, want := slices.Contains(asked.asked, "lag tail"), team == "team-a"; got != want {
			t.Errorf("the stream is %s's: asked %q", team, asked.asked)
		}
	}
}
