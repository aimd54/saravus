// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"container/heap"
	"context"
	"slices"
	"sync"
	"time"
)

// run is one query waiting to be sent.
type run struct {
	job        job
	id, query  string
	start, end []byte

	// started is set once intake has the START. The others are about the
	// event sent next: whether an earlier attempt may have been recorded
	// without its answer arriving, how many answers were errors of
	// intake's own, and how long to wait after the next failure.
	started bool
	maybe   bool
	errored int
	wait    time.Duration
}

func (r *run) size() int { return len(r.start) + len(r.end) }

// maxQueueBytes bounds the events in memory, whatever their number.
const maxQueueBytes = 64 << 20

// lane holds the runs of a job whose first one is to be tried again at a
// time, in order. The others wait behind it.
type lane struct {
	job  string
	runs []*run
	at   time.Time
}

// lanes orders the lanes by when each is due.
type lanes []*lane

func (l lanes) Len() int           { return len(l) }
func (l lanes) Less(i, j int) bool { return l[i].at.Before(l[j].at) }
func (l lanes) Swap(i, j int)      { l[i], l[j] = l[j], l[i] }
func (l *lanes) Push(x any)        { *l = append(*l, x.(*lane)) }
func (l *lanes) Pop() any {
	old := *l
	last := old[len(old)-1]
	old[len(old)-1] = nil
	*l = old[:len(old)-1]
	return last
}

// queue holds the runs to send. Those of a job being retried wait in its
// lane, and hold up no other job.
type queue struct {
	mu   sync.Mutex
	runs []*run // oldest first
	// held are the lanes by job, and due those of them whose first run is
	// not being sent.
	held     map[string]*lane
	due      lanes
	busy     *lane // the lane whose first run is being sent, if any
	inLanes  int
	bytes    int
	max      int
	maxBytes int
	closed   bool
	wake     chan struct{}
}

func newQueue(limit int) *queue {
	return &queue{max: limit, maxBytes: maxQueueBytes, held: map[string]*lane{}, wake: make(chan struct{}, 1)}
}

func (q *queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// add appends a run and gives how many it dropped to make room.
func (q *queue) add(r *run) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	dropped := 0
	for (len(q.runs)+q.inLanes >= q.max || q.bytes+r.size() > q.maxBytes) && q.drop() {
		dropped++
	}
	q.runs = append(q.runs, r)
	q.bytes += r.size()
	q.signal()
	return dropped
}

// drop removes a run to make room: one that is being retried or waits
// behind it, else the oldest. A run whose START intake has goes only when
// there is no other, and the one being sent never.
func (q *queue) drop() bool {
	for n, l := range q.due {
		if !l.runs[0].started {
			q.dropHeld(n, 0)
			return true
		}
		if len(l.runs) > 1 {
			q.dropHeld(n, 1)
			return true
		}
	}
	if q.busy != nil && len(q.busy.runs) > 1 {
		q.cut(q.busy, 1)
		return true
	}
	if len(q.runs) > 0 {
		q.bytes -= q.front().size()
		return true
	}
	if len(q.due) > 0 {
		q.dropHeld(0, 0)
		return true
	}
	return false
}

// dropHeld removes run i of the lane at n in due.
func (q *queue) dropHeld(n, i int) {
	l := q.due[n]
	q.cut(l, i)
	if len(l.runs) == 0 {
		heap.Remove(&q.due, n)
		delete(q.held, l.job)
	}
}

// cut removes run i of a lane.
func (q *queue) cut(l *lane, i int) {
	q.bytes -= l.runs[i].size()
	q.inLanes--
	l.runs = slices.Delete(l.runs, i, i+1)
}

// front takes the oldest run outside the lanes.
func (q *queue) front() *run {
	r := q.runs[0]
	q.runs[0] = nil
	q.runs = q.runs[1:]
	return r
}

// next takes the run to send: the first of a lane that is due, or the
// oldest whose job has no lane. It waits for one, and is not ok once ctx
// ends, or once the queue is closed and empty. Each run it gives goes back
// through retry or done.
func (q *queue) next(ctx context.Context) (*run, bool) {
	for {
		r, wait := q.take()
		if r != nil && ctx.Err() == nil {
			return r, true
		}
		if r != nil {
			q.retry(r, time.Time{})
		}
		if wait == 0 || ctx.Err() != nil {
			return nil, false
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// take gives a run, or how long to wait for one; no time when none will
// come.
func (q *queue) take() (*run, time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	if len(q.due) > 0 && !q.due[0].at.After(now) {
		q.busy = heap.Pop(&q.due).(*lane)
		return q.busy.runs[0], 0
	}
	for len(q.runs) > 0 {
		r := q.front()
		l, ok := q.held[r.job.name]
		if !ok {
			return r, 0
		}
		l.runs = append(l.runs, r)
		q.inLanes++
	}
	switch {
	case len(q.due) > 0:
		return nil, q.due[0].at.Sub(now)
	case q.closed:
		return nil, 0
	}
	return nil, time.Hour
}

// retry puts a run back, to be sent again at a time.
func (q *queue) retry(r *run, at time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.busy = nil
	l, ok := q.held[r.job.name]
	if !ok {
		l = &lane{job: r.job.name, runs: []*run{r}}
		q.held[l.job] = l
		q.inLanes++
	}
	l.at = at
	heap.Push(&q.due, l)
}

// done forgets a run, and lets the next of its job go.
func (q *queue) done(r *run) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.busy = nil
	q.bytes -= r.size()
	l, ok := q.held[r.job.name]
	if !ok {
		return
	}
	l.runs[0] = nil
	l.runs = l.runs[1:]
	q.inLanes--
	if len(l.runs) == 0 {
		delete(q.held, l.job)
		return
	}
	l.at = time.Time{}
	heap.Push(&q.due, l)
}

// close lets next end once the queue is empty.
func (q *queue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (q *queue) waiting() int { q.mu.Lock(); defer q.mu.Unlock(); return len(q.runs) + q.inLanes }

// recent remembers the last max keys it was given.
type recent struct {
	seen map[string]bool
	ring []string
	at   int
}

func newRecent(limit int) *recent {
	return &recent{seen: map[string]bool{}, ring: make([]string, limit)}
}

// has reports whether key is among the last ones.
func (r *recent) has(key string) bool { return r.seen[key] }

// add remembers a key it does not have, in place of the oldest.
func (r *recent) add(key string) {
	delete(r.seen, r.ring[r.at])
	r.ring[r.at], r.seen[key] = key, true
	r.at = (r.at + 1) % len(r.ring)
}
