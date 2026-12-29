// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// Two senders that act for many teams, by name.
const (
	relay = "https://issuer.internal system:serviceaccount:trino:relay"
	other = "https://issuer.internal system:serviceaccount:other:relay"
)

var query = store.JobClaim{Ref: lineage.Ref{Namespace: "trino", Name: "alice.gold.revenue"}, Kind: store.Batch, Integration: "TRINO"}

// from is run n of the query, sent by a listed sender for team at n minutes
// past eight.
func from(sender, team string, n int) store.Record {
	r := rec(fmt.Sprintf("q%d", n), At(5, 8, n, 0), team, query, run(n, lineage.Complete), in, gold)
	r.Sender, r.Listed = sender, true
	return r
}

// unlisted is r as its sender sends it once the configuration no longer
// lists it.
func unlisted(r store.Record) store.Record { r.Listed = false; return r }

// wantRefused records r and checks that it is refused as another team's
// and leaves no row.
func wantRefused(t *testing.T, s store.Store, what string, r store.Record) {
	t.Helper()
	before := snap(t, s)
	if ok, err := s.Record(ctx, r); ok || !errors.Is(err, store.ErrClaimed) {
		t.Fatalf("%s: %v, %v; want ErrClaimed", what, ok, err)
	}
	equal(t, "after "+what, snap(t, s), before)
}

func wantTeam(t *testing.T, s store.Store, what, want string) {
	t.Helper()
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Jobs) != 1 || g.Jobs[0].Team != want {
		t.Fatalf("%s: jobs %+v, want one of %s", what, g.Jobs, want)
	}
}

func anUnownedJobTakesATeamFromItsOwnSender(t *testing.T, s store.Store) {
	recordAll(t, s, []store.Record{from(relay, owner.Unowned, 1), from(relay, owner.Unowned, 9)})
	wantTeam(t, s, "before a team is named", owner.Unowned)
	wantRefused(t, s, "a team named by another sender", from(other, "team-sales", 3))
	wantRefused(t, s, "another sender naming no team", from(other, owner.Unowned, 3))
	// The team is taken from an event that changes nothing else of the job.
	recordAll(t, s, []store.Record{from(relay, "team-sales", 2)})
	wantTeam(t, s, "after a team is named", "team-sales")
	wantRefused(t, s, "a second team", from(relay, "team-ingest", 4))
	recordAll(t, s, []store.Record{from(relay, "team-sales", 10), from(relay, owner.Unowned, 11)})
	wantTeam(t, s, "after its sender names none", "team-sales")
	wantRefused(t, s, "another sender naming no team for an owned job", from(other, owner.Unowned, 7))
	evs, err := s.Events(ctx, 1)
	if err != nil || len(evs) != 1 || evs[0].Team != owner.Unowned {
		t.Fatalf("the newest event %+v, %v; want the team it was sent with", evs, err)
	}
}

func namingATeamBeforeOrAfterNoneGivesTheSameJob(t *testing.T, s store.Store) {
	job := func(name string, teams ...string) store.Job {
		for n, team := range teams {
			// Event times are the same in both orders: the one with a team
			// is the later.
			at := 1
			if team != owner.Unowned {
				at = 2
			}
			r := from(relay, team, at)
			r.Key, r.Job, r.Run = fmt.Sprint(name, n), &store.JobClaim{Ref: lineage.Ref{Namespace: "trino", Name: name}, Kind: store.Batch}, nil
			recordAll(t, s, []store.Record{r})
		}
		g, err := s.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range g.Jobs {
			if j.Name == name {
				j.Name = ""
				return j
			}
		}
		t.Fatalf("no job %s", name)
		return store.Job{}
	}
	after, before := job("after", owner.Unowned, "team-sales"), job("before", "team-sales", owner.Unowned)
	equal(t, "the job", before, after)
	if after.Team != "team-sales" {
		t.Fatalf("team %s", after.Team)
	}
}

func aRepeatNeverChangesAJobsTeam(t *testing.T, s store.Store) {
	repeat := func(what string, r store.Record) {
		t.Helper()
		before := snap(t, s)
		if ok, err := s.Record(ctx, r); ok || err != nil {
			t.Fatalf("%s: %v, %v; want a duplicate", what, ok, err)
		}
		equal(t, "after "+what, snap(t, s), before)
	}
	recordAll(t, s, []store.Record{from(relay, owner.Unowned, 1)})
	repeat("a repeat", from(relay, owner.Unowned, 1))
	repeat("a repeat naming a team", from(relay, "team-sales", 1))
	wantRefused(t, s, "a repeat from another sender", from(other, owner.Unowned, 1))
	recordAll(t, s, []store.Record{from(relay, "team-sales", 2)})
	repeat("a repeat of the event sent before the team", from(relay, owner.Unowned, 1))
	repeat("a repeat naming the job's team", from(relay, "team-sales", 1))
	wantRefused(t, s, "a repeat naming a second team", from(relay, "team-ingest", 1))
	wantRefused(t, s, "a repeat from another sender naming none", from(other, owner.Unowned, 2))
}

// An empty sender is nobody: it records no unowned job, and is not the
// sender of a job that has none.
func anEmptySenderMatchesNone(t *testing.T, s store.Store) {
	wantRefused(t, s, "an unowned job without a sender", from("", owner.Unowned, 1))
	recordAll(t, s, []store.Record{from("", "team-sales", 1)})
	wantRefused(t, s, "an empty sender naming none", from("", owner.Unowned, 2))
	wantRefused(t, s, "a sender naming none", from(relay, owner.Unowned, 2))
	recordAll(t, s, []store.Record{from(relay, "team-sales", 2)})
	wantTeam(t, s, "at the end", "team-sales")
}

// The configuration can stop listing a sender, whose team then follows from
// its token.
func aSenderNoLongerListedHasNoUnownedJob(t *testing.T, s store.Store) {
	wantRefused(t, s, "an unowned job from an unlisted sender", unlisted(from(relay, owner.Unowned, 1)))
	recordAll(t, s, []store.Record{from(relay, owner.Unowned, 1)})
	wantRefused(t, s, "its token's team", unlisted(from(relay, "team-platform", 2)))
	wantRefused(t, s, "a repeat with its token's team", unlisted(from(relay, "team-platform", 1)))
	wantRefused(t, s, "no team", unlisted(from(relay, owner.Unowned, 2)))
	recordAll(t, s, []store.Record{from(relay, "team-sales", 3)})
	wantRefused(t, s, "no team for an owned job", unlisted(from(relay, owner.Unowned, 4)))
	wantTeam(t, s, "at the end", "team-sales")
}

// The sender of a job is kept only when it is listed, so one listed later is
// not the job's own.
func anUnlistedSenderIsNotKept(t *testing.T, s store.Store) {
	recordAll(t, s, []store.Record{unlisted(from(relay, "team-sales", 1))})
	wantRefused(t, s, "naming no team once listed", from(relay, owner.Unowned, 2))
	recordAll(t, s, []store.Record{from(relay, "team-sales", 3)})
	wantRefused(t, s, "naming no team after an accepted event", from(relay, owner.Unowned, 4))
}

// A refused event does not make its sender the job's own.
func aRefusedSenderGainsNothing(t *testing.T, s store.Store) {
	recordAll(t, s, []store.Record{from(relay, "team-sales", 1)})
	wantRefused(t, s, "another team", from(other, "team-ingest", 2))
	wantRefused(t, s, "then none", from(other, owner.Unowned, 3))
	// Another sender of the job's own team is accepted, and stays another
	// sender.
	recordAll(t, s, []store.Record{from(other, "team-sales", 4)})
	wantRefused(t, s, "none after an accepted event", from(other, owner.Unowned, 5))
	recordAll(t, s, []store.Record{from(relay, owner.Unowned, 6)})
	wantTeam(t, s, "at the end", "team-sales")
}

func concurrentTeamsGiveAnUnownedJobOne(t *testing.T, s store.Store) {
	recordAll(t, s, []store.Record{from(relay, owner.Unowned, 0)})
	const n = 16
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			_, errs[i] = s.Record(ctx, from(relay, fmt.Sprintf("team-%d", i), i+1))
		})
	}
	close(start)
	wg.Wait()
	won := -1
	for i, err := range errs {
		switch {
		case err == nil && won < 0:
			won = i
		case err == nil:
			t.Fatalf("team-%d and team-%d were both accepted", won, i)
		case !errors.Is(err, store.ErrClaimed):
			t.Fatalf("team-%d: %v, want ErrClaimed", i, err)
		}
	}
	if won < 0 {
		t.Fatal("no team was accepted")
	}
	wantTeam(t, s, "after concurrent teams", fmt.Sprintf("team-%d", won))
	if sn := snap(t, s); len(sn.Events) != 2 {
		t.Fatalf("events %v, want the first and the accepted one", sn.Events)
	}
}
