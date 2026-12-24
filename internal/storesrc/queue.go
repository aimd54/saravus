// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

import (
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/store"
)

const (
	// One read of the store names up to portionHops hops, of which up to
	// portionJobs are jobs. readers of them are made at once.
	portionJobs = 250
	portionHops = 2500
	readers     = 4
	// again is how many of these may be of hops whose last read failed, while
	// others wait.
	again = readers / 2
	// A hop that fails this often on its own is stuck. One of those is tried
	// every stuckEvery, until one is read.
	triesAlone = 3
	stuckEvery = time.Minute
)

// waiting is a hop to read.
type waiting struct {
	hop store.HopRef
	// since is a time when nothing was known to have changed it.
	since time.Time
	// most is how many hops may be read with it, itself included; 0 is any
	// number.
	most int
	// cut is the size of the portion it was last read in, which failed.
	cut int
	// alone counts the times it failed on its own.
	alone int
}

// queue is the hops to read, each once.
type queue struct {
	// fresh are those not read yet, in the order they were noted, tried those
	// whose last read failed, and stuck those that are stuck.
	fresh, tried, stuck []waiting
	in                  map[store.HopRef]struct{}
	// took is how many of each are in the portions of the last take, at the
	// front.
	took struct{ fresh, tried, stuck int }
	// probe is when to try a stuck hop next.
	probe time.Time
}

func newQueue() *queue { return &queue{in: map[store.HopRef]struct{}{}} }

// add puts hop at the back. One that waits already keeps its place.
func (q *queue) add(hop store.HopRef, since time.Time) {
	if !q.holds(hop) {
		q.in[hop] = struct{}{}
		q.fresh = append(q.fresh, waiting{hop: hop, since: since})
	}
}

func (q *queue) holds(hop store.HopRef) bool {
	_, ok := q.in[hop]
	return ok
}

// idle reports whether only stuck hops wait.
func (q *queue) idle() bool { return len(q.fresh)+len(q.tried) == 0 }

// unread are the stuck hops.
func (q *queue) unread() []store.HopRef {
	refs := make([]store.HopRef, len(q.stuck))
	for i, w := range q.stuck {
		refs[i] = w.hop
	}
	return refs
}

// since is when the oldest change that waits could have been made, or now
// when none does. Those of stuck hops do not count.
func (q *queue) since(now time.Time) time.Time {
	if len(q.fresh) > 0 {
		now = q.fresh[0].since
	}
	for _, w := range q.tried {
		if w.since.Before(now) {
			now = w.since
		}
	}
	return now
}

// take gives the hops to read next, in portions. They stay in the queue until
// done.
func (q *queue) take(now time.Time) [][]waiting {
	free := readers
	var stuck [][]waiting
	if len(q.stuck) > 0 && !now.Before(q.probe) {
		stuck = [][]waiting{q.stuck[:1]}
		free--
	}
	most := free
	if len(q.fresh) > 0 {
		most = again
	}
	tried, nt := cutUp(q.tried, most)
	fresh, nf := cutUp(q.fresh, free-len(tried))
	q.took.fresh, q.took.tried, q.took.stuck = nf, nt, len(stuck)
	return slices.Concat(tried, fresh, stuck)
}

// cutUp cuts the front of items into at most n portions, which hold taken
// hops.
func cutUp(items []waiting, n int) (portions [][]waiting, taken int) {
	for len(portions) < n && taken < len(items) {
		jobs, size, most := 0, 0, portionHops
		for _, w := range items[taken:] {
			if w.hop.Kind == store.JobHop {
				jobs++
			}
			if w.most > 0 {
				most = min(most, w.most)
			}
			if size > 0 && (size >= most || jobs > portionJobs) {
				break
			}
			size++
		}
		portions = append(portions, items[taken:taken+size])
		taken += size
	}
	return portions, taken
}

// done removes the portions of the last take that were read. The hops of the
// others go behind those tried before.
func (q *queue) done(portions [][]waiting, failed []bool, now time.Time) {
	var kept, stuck []waiting
	for i, p := range portions {
		isStuck := i >= len(portions)-q.took.stuck
		if isStuck {
			q.probe = time.Time{}
		}
		for _, w := range p {
			switch {
			case !failed[i]: //nolint:gosec // G602: failed has one entry for each portion
				delete(q.in, w.hop)
			case isStuck:
				stuck, q.probe = append(stuck, w), now.Add(stuckEvery)
			default:
				w.cut = len(p)
				kept = append(kept, w)
			}
		}
	}
	clear(q.fresh[:q.took.fresh])
	q.fresh = q.fresh[q.took.fresh:]
	q.tried = slices.Concat(q.tried[q.took.tried:], kept)
	q.stuck = slices.Concat(q.stuck[q.took.stuck:], stuck)
}

// smaller makes each portion that failed two, after the store has shown it
// is there. It returns the hops that are stuck from now on.
func (q *queue) smaller() (stuck []store.HopRef) {
	kept := q.tried[:0]
	for _, w := range q.tried {
		if w.cut > 0 {
			w.most = (w.cut + 1) / 2
			if w.cut == 1 {
				w.alone++
			}
			w.cut = 0
		}
		if w.alone >= triesAlone {
			q.stuck, stuck = append(q.stuck, w), append(stuck, w.hop)
		} else {
			kept = append(kept, w)
		}
	}
	clear(q.tried[len(kept):])
	q.tried = kept
	return stuck
}

// same forgets which portions failed: the store was not there.
func (q *queue) same() {
	for i := range q.tried {
		q.tried[i].cut = 0
	}
}
