// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// Random adds, retries and ends keep each job's order and the queue's
// sums, and stay within its bounds.
func TestTheQueueKeepsEachJobsOrder(t *testing.T) {
	ctx := context.Background()
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: an order for a test
		q := newQueue(8)
		q.maxBytes = 60
		last := map[string]int{}
		var added, ended, dropped int
		step := func() {
			if q.waiting() == 0 {
				return
			}
			x, ok := q.next(ctx)
			if !ok {
				t.Fatalf("seed %d: nothing to send", seed)
			}
			var n int
			if _, err := fmt.Sscan(x.id, &n); err != nil {
				t.Fatal(err)
			}
			if n < last[x.job.name] {
				t.Fatalf("seed %d: %s's run %d comes after %d", seed, x.job.name, n, last[x.job.name])
			}
			last[x.job.name] = n
			// More may come while it is sent.
			for range r.IntN(3) {
				added++
				dropped += q.add(newRun(r, added))
			}
			x.started = x.started || r.IntN(2) == 0
			if r.IntN(2) == 0 {
				q.retry(x, time.Now().Add(time.Duration(r.IntN(3))*time.Microsecond))
				return
			}
			q.done(x)
			ended++
		}
		check := func() {
			bytes, n := 0, 0
			for _, l := range q.held {
				n += len(l.runs)
				for _, x := range l.runs {
					bytes += x.size()
				}
			}
			for _, x := range q.runs {
				bytes += x.size()
			}
			if n != q.inLanes || bytes != q.bytes || len(q.due) != len(q.held) || q.busy != nil {
				t.Fatalf("seed %d: %d runs in lanes, not %d; %d bytes, not %d; %d of %d lanes due", seed, n, q.inLanes, bytes, q.bytes, len(q.due), len(q.held))
			}
			if added != ended+dropped+q.waiting() {
				t.Fatalf("seed %d: of %d runs %d ended, %d were dropped, %d wait", seed, added, ended, dropped, q.waiting())
			}
			// The run being sent may be over the bounds once put back.
			if q.waiting() > 9 || q.bytes > 70 {
				t.Fatalf("seed %d: %d runs and %d bytes wait", seed, q.waiting(), q.bytes)
			}
		}
		for range 200 {
			if r.IntN(2) == 0 {
				added++
				dropped += q.add(newRun(r, added))
			} else {
				step()
			}
			check()
		}
		q.close()
		for q.waiting() > 0 {
			x, _ := q.next(ctx)
			q.done(x)
			ended++
			check()
		}
		if _, ok := q.next(ctx); ok || len(q.held) != 0 || q.bytes != 0 {
			t.Fatalf("seed %d: the empty queue holds %d lanes and %d bytes", seed, len(q.held), q.bytes)
		}
	}
}

func newRun(r *rand.Rand, n int) *run {
	return &run{job: job{name: string(rune('a' + r.IntN(3)))}, id: fmt.Sprint(n), start: make([]byte, r.IntN(5)), end: make([]byte, 1+r.IntN(5))}
}

// Dropping a run whose START was sent would leave it without an end.
func TestAStartedRunIsDroppedLast(t *testing.T) {
	q := newQueue(4)
	add := func(name, id string) { q.add(&run{job: job{name: name}, id: id}) }
	next := func() *run {
		x, ok := q.next(context.Background())
		if !ok {
			t.Fatal("nothing to send")
		}
		return x
	}
	add("a", "a1")
	x := next()
	x.started = true
	q.retry(x, time.Now().Add(time.Hour))
	add("a", "a2")
	add("b", "b1")
	q.done(next()) // a2 joins a1's lane
	for i := range 6 {
		add("c", fmt.Sprint("c", i))
	}
	var got []string
	for _, l := range q.held {
		for _, x := range l.runs {
			got = append(got, x.id)
		}
	}
	for _, x := range q.runs {
		got = append(got, x.id)
	}
	if want := []string{"a1", "c3", "c4", "c5"}; !slices.Equal(got, want) {
		t.Errorf("%q wait, want %q", got, want)
	}
}

// The runs behind one being sent again count, and give way like the others
// of its lane.
func TestAJobRetriedForEverStaysWithinTheBounds(t *testing.T) {
	q := newQueue(4)
	add := func(name string) { q.add(&run{job: job{name: name}}) }
	add("a")
	for range 50 {
		x, ok := q.next(context.Background())
		if !ok {
			t.Fatal("nothing to send")
		}
		add("a")
		if n := q.waiting(); n > 4 {
			t.Fatalf("%d runs wait", n)
		}
		q.retry(x, time.Now().Add(time.Millisecond))
	}
	x, _ := q.next(context.Background())
	for range 4 {
		add("b")
	}
	if len(q.runs) != 3 || q.waiting() != 4 {
		t.Errorf("%d runs of the other job wait, of %d", len(q.runs), q.waiting())
	}
	q.done(x)
}
