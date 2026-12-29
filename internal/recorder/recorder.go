// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package recorder saves events in groups. Whoever brings an event waits
// until it is saved, and each worker saves whatever is waiting for it
// together, so nobody waits for a group to fill.
package recorder

import (
	"context"
	"fmt"
	"hash/maphash"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/store"
)

// Groups saves several events at once.
type Groups interface {
	RecordAll(ctx context.Context, rs []store.Record) []store.Recorded
}

const (
	// workers is how many groups are saved at once.
	workers = 4
	// largest is how many events a group holds at most.
	largest = 500
	// room is how many bytes of events may wait or be under way.
	room = 64 << 20
	// overhead is what an event counts for beside its body.
	overhead = 512
	// patience is how long an event waits to be saved.
	patience = 5 * time.Second
)

// Recorder is safe for concurrent use.
type Recorder struct {
	st   Groups
	seed maphash.Seed
	room int64
	done sync.WaitGroup

	mu     sync.Mutex
	held   int64 // bytes of the events that wait or are under way
	closed bool
	lanes  [workers]lane
}

// lane is what one worker has to save, in the order it came.
type lane struct {
	more  *sync.Cond
	queue []*waiting
}

// waiting is an event that waits to be saved.
type waiting struct {
	r    store.Record
	size int64
	// left is set when nobody waits for it any more.
	left  bool
	saved chan store.Recorded
}

// New starts the workers, which run until Close.
func New(st Groups) *Recorder { return newRecorder(st, room) }

func newRecorder(st Groups, room int64) *Recorder {
	r := &Recorder{st: st, seed: maphash.MakeSeed(), room: room}
	for i := range r.lanes {
		l := &r.lanes[i]
		l.more = sync.NewCond(&r.mu)
		r.done.Go(func() { r.work(l) })
	}
	return r
}

// lane is the worker that saves r: always the same for one job, or for one
// dataset when r names no job.
func (r *Recorder) lane(rec store.Record) *lane {
	var of store.HopRef
	switch {
	case rec.Job != nil:
		of = store.HopRef{Kind: store.JobHop, Ref: rec.Job.Ref}
	case len(rec.Datasets) > 0:
		of = store.HopRef{Kind: store.DatasetHop, Ref: rec.Datasets[0].Ref}
	}
	return &r.lanes[maphash.Comparable(r.seed, of)%workers]
}

// Record saves one event and answers as store.Store.Record does. It gives
// ErrFull at once when too much is waiting, and ErrUnavailable when the event
// is not saved within 5 seconds. An event still waiting then is dropped; one
// being saved may be recorded all the same. A canceled ctx does not stop it:
// the event is saved even if its sender has gone.
func (r *Recorder) Record(_ context.Context, rec store.Record) (bool, error) {
	w := &waiting{r: rec, size: int64(len(rec.Raw)) + overhead, saved: make(chan store.Recorded, 1)}
	if err := r.add(w); err != nil {
		return false, err
	}
	late := time.NewTimer(patience)
	defer late.Stop()
	select {
	case s := <-w.saved:
		return s.Stored, s.Err
	case <-late.C:
	}
	r.leave(w)
	select {
	case s := <-w.saved:
		return s.Stored, s.Err
	default:
		return false, fmt.Errorf("%w: the event was not saved within %v", store.ErrUnavailable, patience)
	}
}

func (r *Recorder) add(w *waiting) error {
	l := r.lane(w.r)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("%w: the recorder is closed", store.ErrUnavailable)
	}
	// An event larger than the room is let in alone.
	if r.held > 0 && r.held+w.size > r.room {
		return store.ErrFull
	}
	r.held += w.size
	l.queue = append(l.queue, w)
	l.more.Signal()
	return nil
}

// leave drops w if it still waits.
func (r *Recorder) leave(w *waiting) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w.size == 0 {
		return
	}
	r.held -= w.size
	w.r, w.size, w.left = store.Record{}, 0, true
}

// take waits for events and removes up to largest of them from l. It
// returns none once the recorder is closed and l is empty. size is their
// bytes, which are held until the group is saved.
func (r *Recorder) take(l *lane) (group []*waiting, size int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		for len(l.queue) > 0 && len(group) < largest {
			w := l.queue[0]
			l.queue[0], l.queue = nil, l.queue[1:]
			if !w.left {
				group, size = append(group, w), size+w.size
				w.size = 0
			}
		}
		if len(l.queue) == 0 {
			l.queue = nil
		}
		if len(group) > 0 || r.closed {
			return group, size
		}
		l.more.Wait()
	}
}

func (r *Recorder) work(l *lane) {
	for {
		group, size := r.take(l)
		if len(group) == 0 {
			return
		}
		rs := make([]store.Record, len(group))
		for i, w := range group {
			rs[i] = w.r
		}
		// The store bounds how long it takes.
		for i, s := range r.st.RecordAll(context.Background(), rs) {
			group[i].saved <- s
		}
		r.mu.Lock()
		r.held -= size
		r.mu.Unlock()
	}
}

// Close refuses new events, and returns once those waiting are saved.
func (r *Recorder) Close() {
	r.mu.Lock()
	r.closed = true
	for i := range r.lanes {
		r.lanes[i].more.Broadcast()
	}
	r.mu.Unlock()
	r.done.Wait()
}
