// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// saver keeps the groups it is given, and saves each once it may.
type saver struct {
	mu     sync.Mutex
	groups [][]string
	// before is called with each group before it is saved.
	before func(keys []string)
}

func (s *saver) RecordAll(_ context.Context, rs []store.Record) []store.Recorded {
	var keys []string
	out := make([]store.Recorded, len(rs))
	for i, r := range rs {
		keys = append(keys, r.Key)
		if r.Team == "refused" {
			out[i].Err = store.ErrClaimed
		} else {
			out[i].Stored = true
		}
	}
	if s.before != nil {
		s.before(keys)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groups = append(s.groups, keys)
	return out
}

func (s *saver) all() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.groups)
}

func of(job string, n int) store.Record {
	return store.Record{Key: fmt.Sprint(job, n), Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "ns", Name: job}}}
}

type answer struct {
	stored bool
	err    error
}

// send records r in the background, and has it queued on return.
func send(r *Recorder, rec store.Record) <-chan answer {
	c := make(chan answer, 1)
	go func() {
		stored, err := r.Record(context.Background(), rec)
		c <- answer{stored, err}
	}()
	synctest.Wait()
	return c
}

// What came while a group was being saved makes the next groups, in order
// and each of 500 events at most, and a lone event does not wait.
func TestWhatWaitsIsSavedTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		s := &saver{before: func([]string) { <-gate }}
		r := New(s)
		start := time.Now()
		var answers []<-chan answer
		for i := range 1201 {
			answers = append(answers, send(r, of("a", i)))
		}
		close(gate)
		for i, c := range answers {
			if a := <-c; !a.stored || a.err != nil {
				t.Fatalf("event %d: %+v", i, a)
			}
		}
		r.Close()
		var sizes []int
		var order []string
		for _, g := range s.all() {
			sizes = append(sizes, len(g))
			order = append(order, g...)
		}
		if want := []int{1, 500, 500, 200}; !slices.Equal(sizes, want) {
			t.Errorf("groups of %v, want %v", sizes, want)
		}
		for i, key := range order {
			if want := fmt.Sprint("a", i); key != want {
				t.Fatalf("saved %s as event %d", key, i)
			}
		}
		if d := time.Since(start); d != 0 {
			t.Errorf("it took %v of waiting", d)
		}
	})
}

// While a job's group is being saved, its next events wait and those of jobs
// on other workers do not. An event without a job goes by its dataset.
func TestAJobHasOneWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		s := &saver{before: func(keys []string) {
			if keys[0] == "held0" {
				<-gate
			}
		}}
		r := New(s)
		held := send(r, of("held", 0))
		next := send(r, of("held", 1))
		saved := 0
		for i := range 40 {
			rec := of(fmt.Sprint("job", i, "-"), 0)
			if i%2 == 1 {
				rec.Job, rec.Datasets = nil, []store.Dataset{{Ref: lineage.Ref{Name: rec.Key}}}
			}
			select {
			case a := <-send(r, rec):
				if a.err != nil {
					t.Fatal(a.err)
				}
				saved++
			default:
			}
		}
		if saved < 10 || saved == 40 {
			t.Errorf("%d of 40 others were saved meanwhile, want those of three workers in four", saved)
		}
		select {
		case <-next:
			t.Error("a job's second event was saved before its first")
		default:
		}
		close(gate)
		if a, b := <-held, <-next; !a.stored || !b.stored {
			t.Errorf("%+v and %+v", a, b)
		}
		r.Close()
	})
}

func TestEachSenderHasItsOwnAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		r := New(&saver{before: func([]string) { <-gate }})
		first := send(r, of("a", 0))
		refused := of("a", 1)
		refused.Team = "refused"
		second, third := send(r, refused), send(r, of("a", 2))
		close(gate)
		if a, b, c := <-first, <-second, <-third; !a.stored || !errors.Is(b.err, store.ErrClaimed) || b.stored || !c.stored || c.err != nil {
			t.Errorf("%+v, %+v, %+v; want the second alone refused", a, b, c)
		}
		r.Close()
	})
}

// The events that wait and those being saved fill the room, and give it back
// once saved. One larger than the room is let in when nothing else is.
func TestTheQueueIsBoundedByBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		s := &saver{before: func([]string) { <-gate }}
		r := newRecorder(s, 10*overhead)
		sized := func(job string, n, bytes int) store.Record {
			rec := of(job, n)
			rec.Raw = make([]byte, bytes)
			return rec
		}
		var let []<-chan answer
		let = append(let, send(r, sized("a", 0, 4*overhead)), send(r, sized("b", 1, 4*overhead)))
		for _, bytes := range []int{1, 100 * overhead} {
			if a := <-send(r, sized("c", 2, bytes)); a.stored || !errors.Is(a.err, store.ErrFull) {
				t.Errorf("%d bytes past the room: %+v, want ErrFull", bytes, a)
			}
		}
		gate <- struct{}{}
		gate <- struct{}{}
		for _, c := range let {
			if a := <-c; !a.stored {
				t.Errorf("%+v", a)
			}
		}
		synctest.Wait()
		large := send(r, sized("c", 3, 100*overhead))
		if a := <-send(r, sized("c", 4, 0)); !errors.Is(a.err, store.ErrFull) {
			t.Errorf("beside a large one: %+v, want ErrFull", a)
		}
		close(gate)
		if a := <-large; !a.stored {
			t.Errorf("a large one alone: %+v", a)
		}
		r.Close()
		if r.held != 0 {
			t.Errorf("%d bytes held at the end", r.held)
		}
	})
}

// After 5 seconds an event is given up: the one still waiting is not saved
// later, and leaves its room at once.
func TestAnEventWaitsFiveSecondsAtMost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		s := &saver{before: func([]string) { <-gate }}
		r := New(s)
		start := time.Now()
		saving, queued := send(r, of("a", 0)), send(r, of("a", 1))
		for what, c := range map[string]<-chan answer{"being saved": saving, "waiting": queued} {
			if a := <-c; a.stored || !errors.Is(a.err, store.ErrUnavailable) {
				t.Errorf("the one %s: %+v, want ErrUnavailable", what, a)
			}
		}
		if d := time.Since(start); d != 5*time.Second {
			t.Errorf("given up after %v, want 5s", d)
		}
		if r.held != overhead {
			t.Errorf("%d bytes held, want those of the one being saved", r.held)
		}
		last := send(r, of("a", 2))
		close(gate)
		if a := <-last; !a.stored {
			t.Errorf("the next: %+v", a)
		}
		r.Close()
		if got := fmt.Sprint(s.all()); got != "[[a0] [a2]]" {
			t.Errorf("saved %s, want a0 and a2", got)
		}
	})
}

// Close saves what waits, answers whoever brought it, and refuses the rest.
func TestCloseSavesWhatWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &saver{before: func([]string) { time.Sleep(time.Second) }}
		r := New(s)
		var answers []<-chan answer
		for i := range 100 {
			answers = append(answers, send(r, of(fmt.Sprint("job", i, "-"), 0)))
		}
		r.Close()
		saved := 0
		for _, g := range s.all() {
			saved += len(g)
		}
		if saved != 100 {
			t.Errorf("%d events saved when Close returned, want 100", saved)
		}
		for i, c := range answers {
			if a := <-c; !a.stored || a.err != nil {
				t.Errorf("event %d: %+v", i, a)
			}
		}
		if stored, err := r.Record(context.Background(), of("late", 0)); stored || !errors.Is(err, store.ErrUnavailable) {
			t.Errorf("after Close: %v, %v", stored, err)
		}
	})
}

// An event is saved even if its sender has gone.
func TestAnEventOutlivesItsSender(t *testing.T) {
	r := New(&saver{})
	defer r.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if stored, err := r.Record(ctx, of("a", 0)); !stored || err != nil {
		t.Errorf("%v, %v", stored, err)
	}
}
