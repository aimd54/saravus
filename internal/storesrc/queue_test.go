// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

func numbered(kind store.HopKind, from, n int) []store.HopRef {
	var out []store.HopRef
	for i := range n {
		out = append(out, store.HopRef{Kind: kind, Ref: lineage.Ref{Namespace: "n", Name: fmt.Sprintf("%05d", from+i)}})
	}
	return out
}

func sizes(portions [][]waiting) []int {
	out := []int{}
	for _, p := range portions {
		out = append(out, len(p))
	}
	return out
}

func waitingIn(q *queue) []store.HopRef {
	var out []store.HopRef
	for _, w := range slices.Concat(q.tried, q.fresh, q.stuck) {
		out = append(out, w.hop)
	}
	return out
}

func TestQueueKeepsTheOrderHopsWereNotedIn(t *testing.T) {
	at := func(n int) time.Time { return time.Unix(int64(n), 0) }
	q, js := newQueue(), numbered(store.JobHop, 0, 4)
	q.add(js[0], at(1))
	q.add(js[1], at(1))
	q.add(js[0], at(2))
	if !slices.Equal(waitingIn(q), js[:2]) || q.since(at(9)) != at(1) {
		t.Fatalf("noted again while waiting: %+v", q)
	}
	taken := q.take(at(2))
	q.done(taken, []bool{false}, at(2))
	if len(waitingIn(q)) != 0 || q.since(at(9)) != at(9) || q.holds(js[0]) || !q.idle() {
		t.Fatalf("after a read: %+v", q)
	}
	q.add(js[2], at(3))
	q.add(js[0], at(3))
	if !slices.Equal(waitingIn(q), []store.HopRef{js[2], js[0]}) {
		t.Fatalf("noted after it was read: %+v", q)
	}
}

func TestPortionsAreBounded(t *testing.T) {
	for _, tc := range []struct {
		hops []store.HopRef
		want []int
	}{
		{nil, []int{}},
		{numbered(store.JobHop, 0, 1), []int{1}},
		{numbered(store.JobHop, 0, 251), []int{250, 1}},
		{numbered(store.JobHop, 0, 1300), []int{250, 250, 250, 250}},
		{numbered(store.DatasetHop, 0, 12000), []int{2500, 2500, 2500, 2500}},
		{slices.Concat(numbered(store.DatasetHop, 0, 2400), numbered(store.JobHop, 0, 300)), []int{2500, 200}},
		{slices.Concat(numbered(store.JobHop, 0, 250), numbered(store.DatasetHop, 0, 10), numbered(store.JobHop, 900, 5)), []int{260, 5}},
	} {
		q := newQueue()
		for _, h := range tc.hops {
			q.add(h, time.Time{})
		}
		got := q.take(time.Time{})
		if !slices.Equal(sizes(got), tc.want) {
			t.Errorf("%d hops in portions of %v, want %v", len(tc.hops), sizes(got), tc.want)
		}
		var all []store.HopRef
		for _, p := range got {
			for _, w := range p {
				all = append(all, w.hop)
			}
		}
		if !slices.Equal(all, tc.hops[:len(all)]) {
			t.Errorf("%d hops are not taken from the front", len(tc.hops))
		}
	}
}

func TestAPortionThatFailsIsCutUp(t *testing.T) {
	now := time.Unix(9, 0)
	js := numbered(store.JobHop, 0, 600)
	q := newQueue()
	for _, h := range js {
		q.add(h, time.Time{})
	}
	q.done(q.take(now), []bool{true, false, true}, now)
	left := slices.Concat(js[:250], js[500:])
	if !slices.Equal(waitingIn(q), left) || q.holds(js[250]) {
		t.Fatalf("%d hops wait, want the 350 of the two portions that failed", len(waitingIn(q)))
	}
	q.same()
	if got := sizes(q.take(now)); len(q.smaller()) != 0 || !slices.Equal(got, []int{250, 100}) {
		t.Fatalf("the store was away: portions of %v", got)
	}
	q.done(q.take(now), []bool{true, true}, now)
	if stuck := q.smaller(); len(stuck) != 0 || !slices.Equal(waitingIn(q), left) {
		t.Fatalf("cutting them up moved the hops: %v stuck", stuck)
	}
	if got := sizes(q.take(now)); !slices.Equal(got, []int{63, 63, 63, 61, 25, 25, 25, 25}) {
		t.Fatalf("the store was there: portions of %v", got)
	}
	// Those not read yet get half of the reads.
	for _, h := range numbered(store.JobHop, 1000, 900) {
		q.add(h, now)
	}
	if got := q.take(now); !slices.Equal(sizes(got), []int{63, 63, 63, 61, 25, 25, 25, 25, 250, 250}) || got[8][0].hop.Name != "01000" {
		t.Fatalf("beside hops not read yet: portions of %v", sizes(got))
	}
	if !q.since(now).IsZero() {
		t.Errorf("the oldest change is of %v", q.since(now))
	}
}

func TestAHopThatFailsAloneIsStuck(t *testing.T) {
	now := time.Unix(9, 0)
	js := numbered(store.JobHop, 0, 5)
	q := newQueue()
	q.add(js[0], time.Unix(1, 0))
	q.add(js[1], time.Unix(1, 0))
	bad := map[store.HopRef]bool{js[0]: true, js[4]: true}
	// turn returns how many portions were read, and what is stuck since.
	turn := func() (int, []store.HopRef) {
		p := q.take(now)
		failed := make([]bool, len(p))
		for i := range p {
			for _, w := range p[i] {
				failed[i] = failed[i] || bad[w.hop]
			}
		}
		q.done(p, failed, now)
		return len(p), q.smaller()
	}
	for i := range triesAlone {
		if _, stuck := turn(); len(stuck) != 0 || !q.holds(js[0]) || q.idle() {
			t.Fatalf("stuck after %d failures", i+1)
		}
	}
	if _, stuck := turn(); !slices.Equal(stuck, js[:1]) || !q.idle() || q.since(now) != now {
		t.Fatalf("not stuck: %v, %+v", stuck, q)
	}
	q.add(js[0], now)
	if !q.idle() {
		t.Fatal("a change to a stuck hop waits beside it")
	}
	if n, stuck := turn(); n != 1 || len(stuck) != 0 || len(waitingIn(q)) != 1 {
		t.Fatalf("tried again: %d portions, %v stuck anew", n, stuck)
	}
	// It is tried again after a while, on its own.
	q.add(js[2], now)
	if n, _ := turn(); n != 1 || q.holds(js[2]) {
		t.Fatalf("%d portions at once afterwards", n)
	}
	q.add(js[4], now)
	for range triesAlone {
		turn()
	}
	now = now.Add(stuckEvery)
	q.add(js[3], now)
	if n, _ := turn(); n != 2 || q.holds(js[3]) {
		t.Fatalf("%d portions a minute later", n)
	}
	// One that is read lets the next be tried at once.
	bad = nil
	now = now.Add(stuckEvery)
	for want := 1; want >= 0; want-- {
		if n, _ := turn(); n != 1 || len(waitingIn(q)) != want {
			t.Fatalf("once they can be read: %d portions, %d wait, want %d", n, len(waitingIn(q)), want)
		}
	}
}

// How many hops wait follows what every team records, so it is not a figure
// that Kept gives.
func TestAHopThatWaitsIsNotCountedAsUnread(t *testing.T) {
	src := &Source{}
	k := &keeper{s: src, queue: newQueue()}
	for _, name := range []string{"fresh", "tried", "stuck"} {
		k.queue.add(store.HopRef{Kind: store.JobHop, Ref: lineage.Ref{Namespace: "ns", Name: name}}, time.Time{})
	}
	w := k.queue.fresh
	k.queue.fresh, k.queue.tried, k.queue.stuck = w[:1], w[1:2], w[2:]
	k.tell()
	if n := src.Kept().Unread; n != 1 {
		t.Errorf("%d hops unread, want the stuck one alone", n)
	}
}

// A hop drawn as not read yet does not make what is drawn old. It is counted
// as unread until it is read.
func TestAHopSetApartHoldsNothingBack(t *testing.T) {
	at := func(n int) time.Time { return time.Unix(int64(n), 0) }
	q, js := newQueue(), numbered(store.JobHop, 0, 3)
	q.add(js[0], at(1))
	q.done(q.take(at(1)), []bool{true}, at(1))
	q.add(js[1], at(1))
	q.setApart(map[store.HopRef]struct{}{js[0]: {}, js[1]: {}})
	if got := q.since(at(9)); got != at(9) || !slices.Equal(q.unread(), []store.HopRef{js[1], js[0]}) {
		t.Fatalf("level since %v with %v unread, want now and both", got, q.unread())
	}
	q.add(js[2], at(3))
	if got := q.since(at(9)); got != at(3) || q.idle() {
		t.Errorf("level since %v once another waits, want its time", got)
	}
	q.done(q.take(at(9)), []bool{false, false}, at(9))
	if len(q.unread()) != 0 || !q.idle() {
		t.Errorf("once read: %+v", q)
	}
}
